# `peerq_notify_tg.py` — Telegram line per peer-queue message

The command `peerq notify` runs once per message ([peerq.md](../peerq.md) → "Notify"). In feed mode (Ginarr's setting) that is every message between Ginarr and Aldaman, both directions; in inbox mode only Aldaman's messages in threads he opened. No agent, no Claude.

## Source

- Script: [`.claude/scripts/peerq_notify_tg.py`](../../.claude/scripts/peerq_notify_tg.py).
- Called by the user unit `peerq-notify` through `~/.config/peerq/notify.json` → `exec`, written by [`05-peerq.sh`](aldaman-setup.md).

## Usage

```bash
peerq_notify_tg.py <thread> <seq> <kind> <subject> <from> <to>   # feed mode
peerq_notify_tg.py <thread> <seq> <kind> <subject> <from>        # inbox mode
```

Arguments arrive as argv from `peerq`, never through a shell.

## Behaviour

- Feed mode (six arguments), plain text, participants by display name (`aldaman` Aldaman, `ginarr` Ginarr, others as given) and kinds by label (question, errand for `research`, review, bug, idea; others as given):
  - `seq` 1, a new thread: `Ginarr → Aldaman: <subject> (<kind>)` plus the thread id;
  - later messages: `Aldaman → Ginarr: reply in "<subject>"` plus thread and seq.
- Inbox mode (five arguments, the old binary or a config without `mode`): `seq` 1 `Aldaman writes: <subject> (<kind>).` plus the thread id; later messages `Aldaman writes again in "<subject>".` plus thread and seq.
- Sends through [`tg_send.py`](tg_send.md) to the owner's DM and exits with its code (25-second limit), so `peerq notify` retries a failed send with backoff.
- Wrong argument count: usage on stderr, exit 2.
