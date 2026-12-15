# `pantry.sh` — cron launcher for the `pantry` skill

Runs the [`pantry`](../skills/pantry.md) skill headless and sends its message to the owner on Telegram; the weekly shopping list and the evening menu also go to his mailbox.

## Source

- Script: [`.claude/scripts/pantry.sh`](../../.claude/scripts/pantry.sh).
- Cron line: `0 * * * * <repo>/.claude/scripts/pantry.sh`.

## Schedule

The cron fires every hour; the script checks local time (`OWNER_TZ`, default `Europe/Berlin`) and proceeds only at 09:00 and 20:00 local, so DST changes and the server's own timezone need no crontab edit. Every other hour exits at once without a log line.

| Local time | Day | Mode |
|---|---|---|
| 09:00 | Sunday | `sunday` — skipped if Saturday's grocery spend (`pantry.py grocery-total`) is at least `PANTRY_SUNDAY_MIN` (default 25, in the tracker's currency); otherwise a short "shopping today?" nudge |
| 20:00 | Saturday to Thursday | `tomorrow` — sync and tomorrow's menu |
| 20:00 | Friday | `weekly` — sends Saturday's menu first (the agent writes it to `day_message.md`; the script resends it through itself as `tomorrow --send-only` with `PANTRY_MSG_FILE`), then sync, close and archive the old week, stock as estimated, open questions, week plan Saturday to Friday with Saturday written as tomorrow's menu too, shopping list |

Pause: while a `paused` file exists in the pantry data folder (`$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/`), cron runs log `paused, nothing run` and stop before the agent; [`thaw-reminder.sh`](thaw-reminder.md) honours the same file. The owner asks for it in chat; deleting the file resumes.

Manual run with an explicit mode skips the time check and the pause: `pantry.sh weekly`. `pantry.sh <mode> --send-only` resends the existing `last_message.md` as that mode would (email included for `weekly` and `tomorrow`) without running the agent; `PANTRY_NO_EMAIL=1` suppresses the email.

## What it does

1. Sets `HOME`, `PATH`, loads `.claude/.env`, exports `CLAUDE_CODE_OAUTH_TOKEN` from `~/.claude-oauth-token` when readable (this run uses no claude.ai connectors, so the connector-less long-lived token is fine), sets `GINARR_VAULT_ROOT` and `OBSIDIAN_VAULT`, reads `OWNER_CHAT_ID` and `OWNER_TZ` from the environment or `.claude/.env`. Unsets `TELEGRAM_STATE_DIR` (same reason as [`briefing.sh`](briefing.md): an inherited state dir starts a second Telegram poller and knocks the main session's plugin offline).
2. Picks the mode (or takes it from `$1`). A cron run (no `$1`) exits here if the `paused` file exists.
3. A cron run first waits while a session is editing the plan: until `pins.json` and `_Dashboard/Week menu.md` have been untouched for 3 minutes, checking once a minute, at most 15 minutes. Each wait minute is logged.
4. Deletes `last_message.md` (in the pantry data folder), runs `claude -p "/pantry <mode> --cron"` with `Bash`, `Read`, `Write` and `Glob` allowed; the agent writes the message to `last_message.md`.
5. In `weekly` and `tomorrow` modes, sends the same file by email first with `pantry.py email` (SMTP, owner to himself, subject is the first line, `table` fences as styled HTML tables, other fences as monospace `<pre>`, password from `pass show email/$GINARR_MAIL_ADDRESS`). An email failure is logged and does not block the Telegram send, and vice versa.
6. Telegram: if the message has fences printed by `pantry.py table` or `pantry.py menu-table`, renders each as a PNG of the email HTML with `pantry.py tg-images` (headless Chromium, 420 CSS px wide at 2x, into `~/.cache/ginarr-pantry/`) and sends them with `sendMediaGroup`, the plain text as the caption of the first image (the media JSON goes as `--form-string`: with plain `-F` curl cuts it at the first `;` of the caption and Telegram cannot parse it). No cached tables, a render failure or a rejected upload fall through to the text send; `PANTRY_TG_TEXT=1` forces text. Text send: converts the file with `pantry.py tg-html` (HTML-escaped, ``` fences become `<pre>` so the menu table stays monospace) and sends it with `parse_mode=HTML` through the Bot API; if Telegram rejects the HTML, resends the raw file as plain text. Uses the bot token from the Telegram state dir and `OWNER_CHAT_ID`. Sending is done by the shell, not by `claude -p`, because a headless session cannot reliably resolve the chat id.
7. An empty or missing `last_message.md` sends nothing.

Log: `.claude/scripts/logs/pantry.log`. Every successful send records its Telegram `message_id`s there, so a superseded message can be removed with `pantry.sh delete <message_id>...` (Bot API `deleteMessage`; the bot can delete its own messages for 48 hours).

## Replies

The owner's reply lands in the main bot session, not in the cron run. The `pantry` skill there reads `last_message.md` for context and applies the correction.
