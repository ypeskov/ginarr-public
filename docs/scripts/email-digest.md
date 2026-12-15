# `email-digest.sh` — cron launcher for the `email-digest` skill

Runs the [`email-digest`](../skills/email-digest.md) skill headless every morning and sends its message to the owner on Telegram.

## Source

- Script: [`.claude/scripts/email-digest.sh`](../../.claude/scripts/email-digest.sh).
- Cron line: `0 3,4 * * * <repo>/.claude/scripts/email-digest.sh`.

## Schedule

The cron fires at 03:00 and 04:00 UTC; the script proceeds only when the local hour (`OWNER_TZ`) is `06`, so it runs once at 06:00 local whatever the DST offset (the UTC hours are written for a UTC+2/+3 zone; shift them for yours).

Manual run: `email-digest.sh now` skips the time check. `email-digest.sh now --send-only` resends the existing message without running the agent.

## What it does

1. Sets `HOME`, `PATH`, loads the repo env file, exports `CLAUDE_CODE_OAUTH_TOKEN` from `~/.claude-oauth-token` (no claude.ai connector is needed: mail is read over IMAP), and unsets `TELEGRAM_STATE_DIR` so the headless run cannot start a second Telegram poller.
2. Deletes the old message and runs `claude -p "/email-digest --cron, write the message to $EMAIL_DIGEST_MSG"` on `--model claude-sonnet-5-5` with only `Bash(python3 *)`, `Read` and `Write` allowed. The skill's fetcher reads the mailbox passwords from `pass` itself; the agent writes the plain-text digest to `~/.cache/ginarr-email-digest/last_message.txt`.
3. Sends the file as plain text through the Bot API with the bot token from the Telegram state dir and `OWNER_CHAT_ID`. An empty or missing file sends nothing.

The digest covers unread (`UNSEEN`) mail and opens the mailboxes read-only, so nothing is marked as read.

Log: `.claude/scripts/logs/email-digest.log`, with the Telegram `message_id` of every send.
