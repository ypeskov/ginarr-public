# recent-context.py

Prints the last N owner and assistant turns of one session kind from the vault day logs. It exists because the bot starts a fresh conversation on every restart ([ginarr-bot.md](ginarr-bot.md)) and the owner runs `/clear` often: the way back into an earlier conversation is the log, not the transcript. The `recall` skill runs it on "pick up where we left off" / "what were we talking about".

## Usage

```bash
python3 .claude/scripts/recent-context.py [-n 20] [--kind main] [--days 3] [--width 1500]
```

- `-n` — turns to print, newest last (default 20; `0` prints all found).
- `--kind` — the `meta.session` value to keep: `main` (default), `headless`, `spare`, `other`, `unknown` ([log_event.md](log_event.md) §"Session tag").
- `--days` — UTC days scanned back, today included (default 3).
- `--width` — cut each turn to that many characters (default 1500, `0` = no cut).

Reads `$GINARR_VAULT_ROOT/logs/YYYY/MM/YYYY-MM-DD.jsonl`, falling back to `~/vault/Auto-Wiki`. Keeps `user` and `assistant` events whose `meta.session` matches, drops empty turns and `<task-notification>` prompts, prints `[YYYY-MM-DD HH:MMZ] role: text`. With nothing found it says so on stderr and exits 0.

## Limits

- Events written before 2026-11-25 carry no `meta.session` and are skipped; for older context use the day summaries and the raw log, as the `recall` scope order says.
- The log holds what the turn said, not what it did: no tool calls, no reasoning, and only the text part of each assistant turn.
- `/nolog` windows are absent by design.
