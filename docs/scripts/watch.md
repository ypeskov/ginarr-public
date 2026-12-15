# `watch.sh` — cron launcher for the `watch` skill

Runs the [`watch`](../skills/watch.md) check headless and sends its message to the owner on Telegram, only when an item fired.

## Source

- Script: [`.claude/scripts/watch.sh`](../../.claude/scripts/watch.sh).
- Cron lines: `15 4,5 * * * <repo>/.claude/scripts/watch.sh`, `45 17,18 * * * <repo>/.claude/scripts/watch.sh` and `13,43 * * * * <repo>/.claude/scripts/watch.sh often`.

## Schedule

The cron fires at 04:15, 05:15, 17:45 and 18:45 UTC; the script proceeds only at 07:15 and 20:45 local time (`OWNER_TZ`), so DST needs no crontab edit (the UTC hours are written for a UTC+2/+3 zone; shift them for yours). Both slots follow the briefings (07:00 / 20:30), so a watch alert never lands on top of one.

Manual run: `watch.sh now` skips the time check.

Half-hourly: `watch.sh often` runs at :13 and :43 every hour with no time check, over the items marked `often` only. With no such item it exits before starting the agent, so the line costs nothing while the list has none. A `flock` on `~/.cache/ginarr-watch/lock` makes a run that finds another one in progress skip itself, so the half-hourly and the morning/evening checks never report the same item twice.

## What it does

1. Sets `HOME`, `PATH`, loads the repo env file, and unsets `TELEGRAM_STATE_DIR` (same reason as [`briefing.sh`](briefing.md): an inherited state dir starts a second Telegram poller).
2. Takes the lock (busy: logs and exits). Counts active items with `watch.py list` (`list --often` in `often` mode). Zero: logs `no active items` and skips the watch agent (in `often` mode nothing else runs).
3. Otherwise deletes the old message and runs `claude -p "/watch check --cron"` (`--often` appended in `often` mode) under `timeout 900`, with only `Bash`, `Read`, `WebFetch`, `WebSearch`, three read-only Gmail tools, Calendar `list_events` and four read-only `chrome` tools (fallback for bot-blocking sites, effective only while the laptop bridge is up) allowed. The agent writes status lines into the list and, if anything fired, the message to `~/.cache/ginarr-watch/last_message.txt` (`$WATCH_MSG`).
4. Morning and evening (not `often`): runs [`think.sh collect`](think.md), the thinker of proactivity layers 2 and 3, which may leave one item in `~/.cache/ginarr-think/last_message.txt`. This runs even when the watch list is empty.
5. Joins the watch report and the thinker's item (in that order, blank line between) into one message. Empty: logs `nothing fired, nothing sent`. Otherwise sends it as plain text through the Bot API (token from the Telegram state dir, `OWNER_CHAT_ID` from the environment or `.claude/.env`), then marks the thinker's send `delivered` with the `message_id` (or `undelivered` on failure) in its journal.

Log: `.claude/scripts/logs/watch.log`, with item counts, the agent's output and the Telegram `message_id` of every send.
