# `tg_send.py` — send a text file to the owner on Telegram

Shared Bot API sender for cron wrappers whose agent writes a plain-text message file. No agent, no Telegram plugin.

## Source

- Script: [`.claude/scripts/tg_send.py`](../../.claude/scripts/tg_send.py).
- Used by: [`lint-wiki-reminder.sh`](lint-wiki-reminder.md), [`vault-gdrive-sync.sh`](vault-gdrive-sync.md), [`peerq_notify_tg.py`](peerq_notify_tg.md), and [`think.sh now`](think.md) for its standalone send.

## Usage

```bash
python3 .claude/scripts/tg_send.py <file> [chat_id]
```

Default `chat_id` is the owner's DM: `OWNER_CHAT_ID` from the environment or `.claude/.env` (the same setting the shell wrappers read). The bot token comes from `.claude/channels/telegram/.env` (`TELEGRAM_BOT_TOKEN`).

## Behaviour

- Text is HTML-escaped and sent with `parse_mode=HTML`; blocks between ```` ``` ```` lines become `<pre>`, so tables keep their columns.
- Messages longer than 4000 characters are split. Splits fall at section separators (a line starting with `━━━` or `---`) when a section fits whole, otherwise at blank lines; never inside a fenced block.
- If Telegram rejects a part as HTML, that part is resent as plain text.
- Link previews are off.
- Prints `sent message_id=N` per part. Exit 0 all parts sent, 1 a part failed, 2 empty file or no token.
