# `briefing.sh` — cron launcher for the `briefing` skill

Runs the [`briefing`](../skills/briefing.md) skill headless and sends its message to the owner on Telegram.

## Source

- Script: [`.claude/scripts/briefing.sh`](../../.claude/scripts/briefing.sh).
- Cron lines: `0 4,5 * * * <repo>/.claude/scripts/briefing.sh` and `30 17,18 * * * <repo>/.claude/scripts/briefing.sh`.

## Schedule

The cron fires at 04:00, 05:00, 17:30 and 18:30 UTC; the script checks local time (`OWNER_TZ`) and proceeds only at 07:00 (`morning`, today) and 20:30 (`evening`, tomorrow), so DST changes need no crontab edit (the UTC hours are written for a UTC+2/+3 zone; shift them for yours).

Manual run with an explicit mode skips the time check: `briefing.sh evening`. `briefing.sh <mode> --send-only` resends the existing message without running the agent.

## What it does

1. Sets `HOME`, `PATH`, loads the repo env file, and **unsets `TELEGRAM_STATE_DIR`**: a `claude -p` that inherits the bot's state dir (for example when the script is started from inside the main session) loads the Telegram plugin with the bot's token, starts a second `getUpdates` poller and knocks the main session's plugin offline.
2. Picks the mode (or takes it from `$1`).
3. Deletes the old message, runs `claude -p "/briefing <mode> --cron"` with only `Bash`, `Read` and the two Calendar MCP tools allowed; the agent (which in the morning also reads the sibling bot's overnight notes through `briefing.py peer`) saves the message to `~/.cache/ginarr-briefing/last_message.txt` (`$BRIEFING_MSG`) through `briefing.py save`.
4. Sends the file as plain text through the Bot API with the bot token from the Telegram state dir and `OWNER_CHAT_ID` (from the environment or `.claude/.env`). An empty or missing file sends nothing.

Log: `.claude/scripts/logs/briefing.log`, with the Telegram `message_id` of every send.
