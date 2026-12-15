# `weekly_budget_roll.py` — move the weekly-budget planned rows to the new week

The owner's orgfin.run forecast carries two planned rows for the weekly budget (`BUDGET_WEEKLY_NAME`, default
`Weekly`): a one-off `weekly remainder` (what is left of the current week, dated on the budget's Sunday) and a
weekly recurring `weekly allowance` (the full amount for every later week). After the Monday rollover the
one-off still sits on last Sunday and the recurring row starts on the new Sunday, so the new week would be
counted twice. This script moves both forward. The convention is described in the house rules note (see the
[example](../skills/orgfin-rules-example.md), "Planned transactions").

## Source

- Script: [`.claude/scripts/weekly_budget_roll.py`](../../.claude/scripts/weekly_budget_roll.py). Reuses
  `orgfin()`, `notify()` and the shared settings from [`budget_rename.py`](budget-rename.md).
- Cron line: `30 0,6 * * 1 /usr/bin/python3 <repo>/.claude/scripts/weekly_budget_roll.py >> <repo>/.claude/scripts/logs/weekly-budget-roll.log 2>&1`.

## What it does

1. Finds the one active weekly budget named `BUDGET_WEEKLY_NAME` (a ` (copy)` suffix is ignored, so a failed or
   late [`budget_rename.py`](budget-rename.md) run, which the cron already follows by ten minutes, does not block
   the move), the one non-recurring planned row `BUDGET_WEEKLY_REMAINDER_LABEL` and the one recurring planned row
   `BUDGET_WEEKLY_RECURRING_LABEL` (default `weekly allowance`); anything other than exactly one of each is an
   error.
2. If the one-off is not yet dated on the budget's `endDate`: moves it there and sets its amount to
   `targetAmount − collectedAmount` (the full amount on a Monday morning, whatever last week ended at) minus the
   one-off planned rows whose notes carry the weekly tag (`BUDGET_WEEKLY_TAG`, default `#weekly`) and whose date
   falls inside the new budget week (at least 0.01, since a planned amount must be positive). Tagged rows are
   spends from the budget's categories known in advance; planned rows carry no category, so the tag is the only
   way to tell them apart. Without the subtraction a row planned ahead across the week boundary would be counted
   twice, in its own row and in the remainder. The target is read from the budget, never assumed.
3. If the recurring row is not dated on `endDate + 7`: moves it there.

Both checks make reruns no-ops and keep a later run from overwriting a remainder Ginarr set during the week.
Before orgfin's 00:01 UTC rollover the active budget is still last week's and nothing changes; the 06:30 run
catches a late rollover. `--dry-run` prints the planned moves without writing; `--help` prints the configuration.

No agent runs. Moves are only logged; any failure sends the owner a Telegram message.

Log: `.claude/scripts/logs/weekly-budget-roll.log`.
