# `thaw-reminder.sh` — freezer reminder until confirmed

On days whose week plan has a `Thaw:` step, reminds the owner on Telegram to take food out of the freezer, from 17:00 local every half hour, until he confirms.

## Source

- Script: [`.claude/scripts/thaw-reminder.sh`](../../.claude/scripts/thaw-reminder.sh).
- Cron line: `0,30 * * * * <repo>/.claude/scripts/thaw-reminder.sh`.

## What it does

1. Exits unless local time (`OWNER_TZ`, default `Europe/Berlin`) is 17:00-23:59 (last send 23:30), so DST needs no crontab edit. `thaw-reminder.sh now` skips the time check and the pause.
2. Exits while the `paused` file of [`pantry.sh`](pantry.md) exists in the pantry data folder.
3. Runs `pantry.py thaw` (see the [`pantry`](../skills/pantry.md) skill): the `- **Thaw:** ...` line of today's day in `$OBSIDIAN_VAULT/_Dashboard/Week menu.md`, or the remainder the owner named; empty when there is no step or it is done. Empty output: exit, nothing sent.
4. Deletes the previous reminder of the same day (id in `~/.cache/ginarr-thaw/last_<date>`) and sends a new one through the Bot API to `OWNER_CHAT_ID`, so the chat holds one reminder while each send still pings the phone.

No agent runs: the check is a file read, so a send every half hour costs nothing.

## Confirmation

The owner replies "taken out" (or names what is left) in the main bot session. The `pantry` skill there runs `pantry.py thaw-done [--left TEXT]`, which writes `thaw.json` in the pantry data folder, and moves the items from freezer to fridge in the stock. The next run then finds nothing to send.

Log: `.claude/scripts/logs/thaw-reminder.log` (one line per send or failure).
