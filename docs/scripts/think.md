# `think.sh` — launcher for the `think` skill

Harvests loose ends and runs the [thinker](../skills/think.md) headless. It has no cron line of its own: [`watch.sh`](watch.md) calls `think.sh collect` in its 07:15 and 20:45 local runs and sends the result in the same Telegram message as the watch report.

## Source

- Script: [`.claude/scripts/think.sh`](../../.claude/scripts/think.sh).

## Modes

- `think.sh collect` — what `watch.sh` uses. Runs `proactive.py harvest`, then `claude -p "/think --cron"` under `timeout 900`, with only `Bash`, `Read`, `Glob`, `Grep`, `WebFetch`, `WebSearch`, Gmail `search_threads` / `get_thread` and Calendar `list_events` allowed. Leaves the message, if any, in `~/.cache/ginarr-think/last_message.txt` (`$THINK_MSG`) and sends nothing. The send is recorded as `pending`; `watch.sh` marks it `delivered` with the Telegram `message_id`, or `undelivered` on failure.
- `think.sh now` — the same, then sends the message on its own through [`tg_send.py`](tg_send.md) and records delivery. For manual tests.

Like the other connector-using wrappers it stays on the shared `/login` credentials (a `setup-token` token carries no Gmail or Calendar) and unsets `TELEGRAM_STATE_DIR`.

Log: `.claude/scripts/logs/think.log` — harvest result, the agent's output, `silent` or `message ready`.
