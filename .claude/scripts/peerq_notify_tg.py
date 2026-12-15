#!/usr/bin/env python3
"""Telegram line for `peerq notify`: one message on the peer queue.

    peerq_notify_tg.py <thread> <seq> <kind> <subject> <from> <to>   (feed mode)
    peerq_notify_tg.py <thread> <seq> <kind> <subject> <from>        (inbox mode)

Feed mode sends a line for every message in both directions; inbox mode only
for Aldaman's messages in threads he opened. Arguments come from peerq as
argv, never through a shell. Sends one plain-text line to the owner through
tg_send.py and exits with its code, so peerq retries a failed send.
"""
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))

NAMES = {"aldaman": "Aldaman", "ginarr": "Ginarr"}
KINDS = {"question": "question", "research": "errand", "review": "review",
         "bug": "bug", "idea": "idea"}


def text_for(thread: str, seq: str, kind: str, subject: str, sender: str, to: str | None) -> str:
    if to is None:  # inbox mode: Aldaman in a thread he opened
        if seq == "1":
            return f"Aldaman writes: {subject} ({kind}).\nThread {thread}"
        return f"Aldaman writes again in \"{subject}\".\nThread {thread}, message {seq}"
    who = f"{NAMES.get(sender, sender)} → {NAMES.get(to, to)}"
    if seq == "1":
        return f"{who}: {subject} ({KINDS.get(kind, kind)})\nThread {thread}"
    return f"{who}: reply in \"{subject}\"\nThread {thread}, message {seq}"


def main() -> int:
    if len(sys.argv) not in (6, 7):
        print(__doc__, file=sys.stderr)
        return 2
    args = sys.argv[1:]
    to = args[5] if len(args) == 6 else None
    text = text_for(*args[:5], to)
    with tempfile.NamedTemporaryFile("w", suffix=".txt", delete=False, encoding="utf-8") as f:
        f.write(text + "\n")
        path = f.name
    try:
        return subprocess.run([sys.executable, os.path.join(HERE, "tg_send.py"), path],
                              timeout=25).returncode
    except subprocess.TimeoutExpired:
        return 1
    finally:
        os.unlink(path)


if __name__ == "__main__":
    sys.exit(main())
