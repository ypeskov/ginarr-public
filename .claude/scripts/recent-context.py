#!/usr/bin/env python3
"""Print the last N owner/assistant turns of one session kind from the day logs.

The bot starts fresh on every restart (no --resume), so the way back into an
earlier conversation is the vault log, not the transcript. The day log mixes
the main session, cron `claude -p` runs, spares and task notifications;
log_event.py tags every event with meta.session (main / headless / spare /
other / unknown), and this script keeps only the asked kind.

Usage:
    recent-context.py [-n 20] [--kind main] [--days 3] [--width 1500]

Events written before the tag existed (2026-11-25) carry no meta.session and
are skipped: they cannot be attributed.
"""
from __future__ import annotations

import argparse
import json
import os
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path


def day_files(vault: Path, days: int) -> list[Path]:
    today = datetime.now(timezone.utc).date()
    out = []
    for back in range(days - 1, -1, -1):
        d = today - timedelta(days=back)
        p = vault / "logs" / f"{d:%Y}" / f"{d:%m}" / f"{d:%Y-%m-%d}.jsonl"
        if p.is_file():
            out.append(p)
    return out


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("-n", type=int, default=20, help="turns to print (default 20)")
    ap.add_argument("--kind", default="main", help="meta.session to keep (default main)")
    ap.add_argument("--days", type=int, default=3, help="UTC days to scan back, today included")
    ap.add_argument("--width", type=int, default=1500, help="cut each turn to N chars, 0 = no cut")
    args = ap.parse_args()

    vault = Path(os.environ.get("GINARR_VAULT_ROOT")
                 or Path.home() / "vault" / "Auto-Wiki")
    turns = []
    for f in day_files(vault, max(args.days, 1)):
        for line in f.open(encoding="utf-8", errors="replace"):
            try:
                e = json.loads(line)
            except ValueError:
                continue
            if e.get("role") not in ("user", "assistant"):
                continue
            if (e.get("meta") or {}).get("session") != args.kind:
                continue
            text = (e.get("content") or "").strip()
            if not text or text.startswith("<task-notification>"):
                continue
            turns.append((e.get("ts", ""), e["role"], text))

    for ts, role, text in turns[-args.n:] if args.n > 0 else turns:
        if args.width and len(text) > args.width:
            text = text[:args.width] + " […]"
        print(f"[{ts[:16].replace('T', ' ')}Z] {role}: {text}\n")
    if not turns:
        print(f"no tagged '{args.kind}' turns in the last {args.days} day(s)", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
