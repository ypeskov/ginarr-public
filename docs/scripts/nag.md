# `nag.sh` — hourly reminder until done

Reminds the owner on Telegram every hour on weekdays, 09:00-18:00 local time by default, about each open task until he says it is done. A nag can carry its own window and a half-hourly rate (say, from 07:00 before an early appointment), its own days, and a weekly or monthly repeat (a weekly routine, a monthly export on the 1st).

Calendar events are not used for this: several popups were set on one event, but the phone showed only a couple of them, so "every hour" turned into twice a day.

## Source

- Script: [`.claude/scripts/nag.sh`](../../.claude/scripts/nag.sh).
- Cron line: `0,30 * * * * <repo>/.claude/scripts/nag.sh`.

## What it does

1. Gates on local time (`OWNER_TZ` from the environment or `.claude/.env`), so DST needs no crontab edit. `nag.sh now` skips all time checks. The chat id is `OWNER_CHAT_ID`, read the same way.
2. Reads every `$GINARR_VAULT_ROOT/proactive/nag/<id>.txt`; the file body is the reminder text. No files: exit, nothing sent.
3. An optional first line sets the nag's window: `hours: 7-18` (sends from 07:00, last at 18:00) or `hours: 7-18 every 30` (also on the half hour), or `hours: 8,18` / `hours: 18` (only at the listed full hours, e.g. twice or once a day). The line itself is not sent. Without it the window is 9-18. A nag without `every 30` is skipped on the :30 run. `days: 7` (ISO weekdays: `1-5`, `6,7`) sets the days; without it a nag runs Monday-Friday. `repeat: weekly` makes it recurring (see Closing); `repeat: monthly` is the same by month: it nags from the 1st on every matching day until done. `months: 4` or `months: 4,11` (month numbers) limits a nag to those months, so `repeat: monthly` plus `months: 4` is a yearly nag that starts on 1 April and, once done, waits for next April. Header lines come first, in any order.
4. Skips a recurring nag already marked done today (`~/.cache/ginarr-nag/<id>.done` holds the local date), and a snoozed nag until its time (`<id>.snooze` holds the epoch). The first run at or after the snooze time sends the nag even outside its hours (so "until 12:30" fires on the half-hour run) and removes the file.
5. For each nag in its window and on its days, deletes its previous message (id in `~/.cache/ginarr-nag/<id>.last`) and sends a new one through the Bot API, with `Reply "done" and I will stop.` appended, so the chat holds one message per nag while each send still pings the phone.

No agent runs, so an hourly send costs nothing.

Nag files live in the vault, not in `~/.config`, so the nightly [vault backup](vault-backup.md) carries them and they survive a dead server. `_parked/` holds nags set aside by hand; the script ignores it. Only the per-day state stays in `~/.cache/ginarr-nag/` (last message id, done-today stamp, snooze time): losing it costs at most one extra message.

## Adding and closing

The [`watch`](../skills/watch.md) skill carries the session-side rule.

- **Add:** the bot session writes `$GINARR_VAULT_ROOT/proactive/nag/<snake_case_id>.txt` with the reminder text in the owner's language and adds a `--remind` line to the watch list, the owner's overview. Optionally run `nag.sh now` to send the first one immediately.
- **Snooze:** "snooze until 12:30" in reply to a nag: the bot session runs `nag.sh snooze <id> 12:30` (local time, today).
- **Close:** when the owner replies "done" (or otherwise says the task is done), the bot session runs `nag.sh done <id>`. A one-shot nag's file is deleted and its watch-list line closed; the next run drops the stale message id and sends nothing. A `repeat: weekly` nag keeps its file and line: the command writes today's date to `<id>.done`, which silences it until the next matching day. A `repeat: monthly` nag gets the month (`YYYY-MM`) there instead and stays silent until the 1st of the next month; to start a new monthly nag mid-month without nagging today, write the current month to `<id>.done` by hand. A recurring nag ends only when the owner asks to stop it altogether: delete the file and close the line.

Log: `.claude/scripts/logs/nag.log` (one line per send or failure).
