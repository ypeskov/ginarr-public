# `self-review.sh` — cron launcher for the `self-review` skill

Runs the nightly [self-review](../skills/self-review.md) headless at 01:10 local time and reviews the local day that just ended.

## Source

- Script: [`.claude/scripts/self-review.sh`](../../.claude/scripts/self-review.sh).
- Skill it invokes: [`/self-review --cron`](../skills/self-review.md).

## Cron: not installed

Shipped disabled; the owner turns it on. The line to add to the owner's user crontab (`crontab -e`):

```cron
10 22,23 * * * <repo>/.claude/scripts/self-review.sh
```

Like `watch.sh` and `briefing.sh`, two UTC hours cover both DST offsets (written for a UTC+2/+3 zone; shift them for yours) and the script gates on local time in `OWNER_TZ` (`01:1?`), so it runs exactly once a night. It does not depend on `summarize-day` (00:15 UTC): it reads the raw logs, not the summaries. The review is propose-only unless `SELF_REVIEW_APPLY=1` is set in `.claude/.env`.

## Usage

```bash
self-review.sh               # cron run, time-gated
self-review.sh now           # manual: review yesterday (local time) now
self-review.sh now 2026-12-06
```

## What it does

1. Sets `HOME`, `PATH`, loads `.claude/.env`, exports `CLAUDE_CODE_OAUTH_TOKEN` from `~/.claude-oauth-token` when readable (no connectors are needed), sets `GINARR_VAULT_ROOT`, unsets `TELEGRAM_STATE_DIR` (same reason as [`briefing.sh`](briefing.md)).
2. Takes a lock (`~/.cache/ginarr-self-review/lock`, `flock -n`).
3. Skips when the report for the day already exists, or when `review_day.py count` finds no owner turn that day (no agent run, nothing written).
4. Writes the day's transcript to `~/.cache/ginarr-self-review/transcript.txt` with `review_day.py extract`.
5. With `SELF_REVIEW_APPLY=1`: requires a clean working tree and a successful `git pull --ff-only`, else falls back to propose mode.
6. Runs `claude -p "/self-review --cron date=… mode=… transcript=… report=… msg=… change=… commit_msg=…"` under `timeout 900`, with `--model claude-opus-5-5` (override with `SELF_REVIEW_MODEL`), only `Read`, `Write`, `Glob`, `Grep` allowed (plus `Edit` in apply mode), `--permission-mode acceptEdits`.
7. Propose mode: if the agent left a line in `message.txt`, sends it with a link to the report (`GINARR_VAULT_VIEWER_URL` + vault path, for a web vault viewer). A repo change during a propose run (a live session working in parallel) is only logged, never touched.
8. Apply mode with a change: `review_day.py guard`, a commit message without attribution, `HEAD` unchanged since the start; then `git -c user.name=… -c user.email=… commit` (`GIT_AUTHOR_NAME` / `GIT_AUTHOR_EMAIL`), `git push`, and one line: what changed, hash, `git revert <hash>`, report link. If any check fails, it reverts only `CLAUDE.md` and `SKILL.md` files, leaves anything else alone, and tells the owner the edit stayed a proposal.

Telegram goes straight through the Bot API with `curl` (token from `.claude/channels/telegram/.env`), `disable_notification=true` because the run is at night; em-dashes in the line are replaced by hyphens before sending.

Log: `.claude/scripts/logs/self-review.log` — owner turn count, mode, agent output, guard verdict, commit hash, send result.

## Failure modes

| Symptom in the log | Likely cause |
|---|---|
| `no owner conversation, nothing written` | A quiet day; normal. |
| `apply: working tree not clean, proposals only` | Uncommitted work in the repo at 01:10; the run stayed safe. |
| `guard: REJECT …` | The agent's edit broke a limit; reverted, kept as a proposal. |
| `push failed` | Network or remote ahead; the commit stays local, the owner was told. |
| `apply: HEAD moved during the run` | A live session committed meanwhile; nothing committed. |
