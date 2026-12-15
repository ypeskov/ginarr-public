# `lint-wiki-reminder.sh` — weekly nudge to run `/lint-wiki`

Sends one Telegram reminder per week. Does NOT run the `lint-wiki` skill itself.

## Source

- Script: [`.claude/scripts/lint-wiki-reminder.sh`](../../.claude/scripts/lint-wiki-reminder.sh).
- Skill it nudges (run separately, by hand): [`/lint-wiki`](../skills/lint-wiki.md).
- Cron line: `0 9 * * 0 <repo>/.claude/scripts/lint-wiki-reminder.sh`.

## Why a reminder, not an auto-run

The `lint-wiki` skill produces an action list — orphans, contradictions, missing cross-references — for the owner to resolve. Auto-running would either:

- Flood `wiki/_health/` with redundant reports, or
- Require auto-resolution (write back to entity pages), which defeats the audit purpose.

So the cron only nudges; the owner runs the skill when convenient.

## Installing the cron entry

The cron line lives in the **owner's user crontab** (not `/etc/cron.d/`). Install once per machine:

```bash
chmod +x <repo>/.claude/scripts/lint-wiki-reminder.sh

# Append the line if it isn't already there
( crontab -l 2>/dev/null | grep -F lint-wiki-reminder.sh ) || \
  ( crontab -l 2>/dev/null; echo '0 9 * * 0 <repo>/.claude/scripts/lint-wiki-reminder.sh' ) | crontab -

# Verify
crontab -l | grep lint-wiki-reminder
```

To remove: `crontab -e` and delete the line.

## What it does

1. Writes the static text "Time to run /lint-wiki - the weekly wiki check" to `~/.cache/ginarr-lint-wiki-reminder/message.txt`.
2. Sends it with [`tg_send.py`](../../.claude/scripts/tg_send.py) through the Bot API to the owner's DM (bot token from the Telegram state dir `.claude/channels/telegram/`, owner chat id built into `tg_send.py`).
3. Appends a `=== <date> ===` header, `tg_send.py`'s `sent message_id=N` line or error, and `send exit: <rc>` to `.claude/scripts/logs/lint-wiki-reminder.log`. On a failed send it also logs `send failed: reminder not delivered` and exits 1.

No `claude` run: the message never changes, so a headless session would only add a way to fail. Until 2026-10-22 the script ran `claude -p` with the Telegram plugin's reply tool and no chat id, and logged only Claude's exit code; on 2026-09-27 and 2026-10-04 it exited 0 without sending anything.

## Failure modes

| Symptom in `lint-wiki-reminder.log`  | Likely cause                                                                                  |
|--------------------------------------|-----------------------------------------------------------------------------------------------|
| `send exit: 2`                       | No bot token in the Telegram state dir (Telegram not configured on this host), or the message file could not be written. |
| `send exit: 1` with a Telegram error | The Bot API rejected the call (revoked token, the owner blocked the bot, network down). The error text is in the log. |
| No `===` header for a Sunday         | Cron did not fire: check `crontab -l` and the cron daemon.                                    |

## Manual run

```
bash <repo>/.claude/scripts/lint-wiki-reminder.sh
tail -50 <repo>/.claude/scripts/logs/lint-wiki-reminder.log
```

The script is safe to re-run — it just sends one more reminder.
