#!/usr/bin/env python3
"""Roll the weekly-budget planned rows forward after orgfin's Monday rollover.

The owner's orgfin.run forecast carries two planned rows for the weekly budget
(BUDGET_WEEKLY_NAME, default "Weekly"):

- a one-off remainder row (BUDGET_WEEKLY_REMAINDER_LABEL, default
  "weekly remainder"): what is left of the current week, dated on the
  budget's last day (Sunday);
- a weekly recurring row (BUDGET_WEEKLY_RECURRING_LABEL, default
  "weekly allowance"): the full amount for every later week.

After the budget rolls over to a new week, the one-off still sits on last
Sunday with last week's remainder (zero, overspent, whatever) and the
recurring row starts on the new Sunday, so the new week would be counted
twice. This script moves the one-off to the new budget's endDate with
targetAmount - collectedAmount (the full amount on a Monday morning) minus
the one-off planned rows tagged BUDGET_WEEKLY_TAG (default "#weekly") in their
notes and dated inside the new week, and moves the recurring row to the
Sunday after that. The tagged rows are spends from the budget's categories
known in advance (planned rows carry no category, hence the tag); without the
subtraction a row planned ahead across the week boundary is counted twice,
in its own row and in the remainder.

Idempotent and non-clobbering: the one-off is touched only while its date is
not yet the budget's endDate, so a later run never overwrites a remainder that
Ginarr set during the week; the recurring row is touched only while its date
differs from endDate + 7. Before the rollover (the active budget is still last
week's) both checks already hold, so nothing changes until the copy appears.

The budget is matched with any " (copy)" suffix ignored: the cron runs ten
minutes after budget_rename.py, but a failed or late rename must not stop the
move.

Configuration: the BUDGET_* variables above, plus ORGFIN_CLIENT, OWNER_CHAT_ID
and OWNER_TZ as in budget_rename.py (environment or .claude/.env).

Cron: 30 0,6 * * 1 (UTC), after the 00:01 UTC rollover and budget_rename.py's
00:20 / 06:20 runs; 06:30 catches a late rollover.
Usage: weekly_budget_roll.py [--dry-run]
On any failure the owner gets a Telegram message; moves are only logged.
"""

import datetime
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from budget_rename import (COPY_RE, WEEKLY_REMAINDER_LABEL, WEEKLY_TAG,  # noqa: E402
                           notify, orgfin, setting)

BUDGET_NAME = setting("BUDGET_WEEKLY_NAME", "Weekly")
REMAINDER_LABEL = WEEKLY_REMAINDER_LABEL
RECURRING_LABEL = setting("BUDGET_WEEKLY_RECURRING_LABEL", "weekly allowance")


def one(items, what):
    if len(items) != 1:
        raise RuntimeError(f"{what}: expected 1, found {len(items)}")
    return items[0]


def planned_rows():
    rows, page = [], 1
    while True:
        batch = orgfin("planned-list", "--page", str(page), "--per-page", "100")
        rows += batch
        if len(batch) < 100:
            return rows
        page += 1


def update(row, fields, dry):
    print(f"#{row['id']} {row['label']!r}: {row['plannedDate'][:10]} {row['amount']} -> "
          f"{fields.get('plannedDate', row['plannedDate'][:10])} {fields.get('amount', row['amount'])}")
    if not dry:
        orgfin("planned-update", "--id", str(row["id"]), "--set", "-",
               stdin=json.dumps(fields, ensure_ascii=False))


def main():
    if "-h" in sys.argv[1:] or "--help" in sys.argv[1:]:
        print(__doc__)
        return
    dry = "--dry-run" in sys.argv[1:]
    try:
        budget = one([b for b in orgfin("budgets", "--include", "active")
                      if b["period"] == "weekly" and COPY_RE.sub("", b["name"]).strip() == BUDGET_NAME],
                     f"active weekly budget {BUDGET_NAME!r}")
        end = datetime.date.fromisoformat(budget["endDate"][:10])
        rows = [r for r in planned_rows() if r.get("isActive", True)]
        remainder = one([r for r in rows if r["label"].strip() == REMAINDER_LABEL
                         and not r["isRecurring"]], f"planned {REMAINDER_LABEL!r}")
        recurring = one([r for r in rows if r["label"].strip() == RECURRING_LABEL
                         and r["isRecurring"]], f"planned {RECURRING_LABEL!r}")

        if remainder["plannedDate"][:10] != end.isoformat():
            start = budget["startDate"][:10]
            ahead = sum(r["amount"] for r in rows
                        if WEEKLY_TAG in (r.get("notes") or "") and not r["isRecurring"]
                        and not r.get("isExecuted") and not r.get("isIncome")
                        and not r.get("isTransfer") and r["id"] != remainder["id"]
                        and start <= r["plannedDate"][:10] <= end.isoformat())
            left = round(budget["targetAmount"] - budget["collectedAmount"] - ahead, 2)
            update(remainder, {"plannedDate": end.isoformat(), "amount": max(left, 0.01)}, dry)
        next_end = (end + datetime.timedelta(days=7)).isoformat()
        if recurring["plannedDate"][:10] != next_end:
            update(recurring, {"plannedDate": next_end}, dry)
    except Exception as e:  # noqa: BLE001 - any failure is reported the same way
        print(f"error: {e}", file=sys.stderr)
        if not dry:
            notify(f"Could not roll the orgfin weekly-budget planned rows forward: {e}")
        sys.exit(1)


if __name__ == "__main__":
    main()
