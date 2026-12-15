#!/usr/bin/env python3
"""Day briefing helpers: shopping list, peer notes, queue health, due reminders.

  briefing.py shopping --date YYYY-MM-DD   JSON: what to buy on that day
  briefing.py peer --date YYYY-MM-DD       JSON: the Telegram bot's notes for Ginarr, day before
  briefing.py queue [--record]             JSON: Aldaman's queue trouble and recovery
  briefing.py reminders --date YYYY-MM-DD  JSON: open task reminders due by that day
  briefing.py save <file>                  stdin -> file (the agent's message)

Source (main vault, read only): _Lists/Shopping.md by default ($SHOPPING_FILE
overrides it), unticked items. It is the owner's one shopping list.

Peer notes (~/shared, read only): the "## Notes for Ginarr" section of the
sibling bot's nightly summary ~/shared/openclaw/summaries/YYYY-MM-DD.md, written
at 23:55 UTC, so the morning briefing reads the day before the target day. The
day before that is returned too, so the agent can show only what changed.
The "## Owner mentions" section of the same summary comes back as `mentions`.

Queue: `peerq status` of the Ginarr <-> Aldaman queue. Ongoing trouble (server
down, worker silent, rate-limit cooldown, a home held for login) is reported
every time it holds; failed jobs only once, when they are new. `--record` (cron)
saves what was seen, so the next run can say the trouble is over.

Reminders (main vault, read only): open task lines of the watch list
(_Lists/Watch.md, see the watch skill), parsed by the watch skill's own watch.py.
A task is due from its reminder date (the earliest date in its `remind:` text,
else its `until`) and is listed every day from then on until the owner closes
it. Left out: event lines (`event`, the calendar shows them), lines delivered by a nag or a
recurring delivery (they reach Telegram on their own), and a calendar-delivered
line on its own day (the calendar section shows it that day).
"""
import argparse
import datetime as dt
import json
import os
import re
import subprocess
import sys

VAULT = os.path.expanduser(os.environ.get("OBSIDIAN_VAULT", "~/vault"))
FREE_LIST = os.path.expanduser(os.environ.get(
    "SHOPPING_FILE", os.path.join(VAULT, "_Lists", "Shopping.md")))

UNTICKED = re.compile(r"^\s*- \[ \]\s+(.+?)\s*$")
PEER_SUMMARIES = os.path.expanduser(
    os.environ.get("PEER_SUMMARIES", "~/shared/openclaw/summaries"))
PEER_HEADING = "## notes for ginarr"
MENTIONS_HEADING = "## owner mentions"
TZ_NAME = os.environ.get("OWNER_TZ", "Europe/Berlin")
QUEUE_STATE = os.path.expanduser("~/.cache/ginarr-briefing/queue_state.json")
QUEUE_WORKER = "aldaman"
WATCH_PY = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                        "..", "..", "watch", "scripts", "watch.py")
# Deliveries that already reach the owner on their own, every time.
SELF_DELIVERED = re.compile(r"nag|\bevery\b|daily|weekly|monthly|yearly|annually", re.I)


def read(path):
    try:
        with open(path, encoding="utf-8") as f:
            return f.read()
    except OSError:
        return None


def free_list():
    text = read(FREE_LIST)
    if text is None:
        return None
    return [m.group(1) for m in map(UNTICKED.match, text.splitlines()) if m]


def peer_notes(day, heading=PEER_HEADING):
    """One section of the peer's summary for `day`; None if no file."""
    text = read(os.path.join(PEER_SUMMARIES, day.isoformat() + ".md"))
    if text is None:
        return None
    out, active = [], False
    for line in text.splitlines():
        if line.startswith("## "):
            active = line.strip().lower() == heading
            continue
        if active and line.strip():
            out.append(line.rstrip())
    return "\n".join(out)


def local(ts):
    """RFC 3339 UTC -> 'DD.MM HH:MM' in the owner's time zone ($OWNER_TZ)."""
    from zoneinfo import ZoneInfo
    t = dt.datetime.fromisoformat(ts.replace("Z", "+00:00"))
    return t.astimezone(ZoneInfo(TZ_NAME)).strftime("%d.%m %H:%M")


def queue(record):
    try:
        prev = json.loads(read(QUEUE_STATE) or "null")
    except ValueError:
        prev = None
    try:
        r = subprocess.run(["peerq", "status"], capture_output=True, text=True,
                           timeout=20)
        status = json.loads(r.stdout) if r.returncode == 0 else None
    except (OSError, subprocess.TimeoutExpired, ValueError):
        status = None

    problems, failed_ids, new_failed = [], [], []
    if status is None:
        problems.append("Aldaman: the queue does not answer.")
    else:
        w = (status.get("workers") or {}).get(QUEUE_WORKER)
        if w is None:
            problems.append("Aldaman: the worker is not connected.")
        else:
            until = w.get("cooldown_until")
            if until and dt.datetime.fromisoformat(until.replace("Z", "+00:00")) \
                    > dt.datetime.now(dt.timezone.utc):
                problems.append(f"Aldaman: paused until {local(until)}, OpenAI usage limit.")
            for home in sorted(w.get("holds") or {}):
                problems.append(f"Aldaman: login lost ({home}), a new login is needed.")
        # A job whose thread was closed under it was cancelled, not broken.
        failed_ids = [j["id"] for j in status.get("failed") or []
                      if j.get("reason") != "thread closed"]
        if prev is not None:
            seen = set(prev.get("failed_seen") or [])
            new_failed = [i for i in failed_ids if i not in seen]

    out = {"problems": problems,
           "new_failed": len(new_failed),
           "recovered": bool(prev and prev.get("problems")) and not problems}
    if record:
        os.makedirs(os.path.dirname(QUEUE_STATE), exist_ok=True)
        keep = failed_ids if status is not None else (prev or {}).get("failed_seen", [])
        with open(QUEUE_STATE, "w", encoding="utf-8") as f:
            json.dump({"problems": problems, "failed_seen": keep}, f,
                      ensure_ascii=False)
    print(json.dumps(out, ensure_ascii=False, indent=1))


def watch_module():
    import importlib.util
    spec = importlib.util.spec_from_file_location("watch", WATCH_PY)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def reminders(day):
    """Open task reminders due on or before `day`; read only."""
    w = watch_module()
    active, _ = w.load()  # load() only reads; list/add/close are the writers
    out = []
    for i in active:
        if i["done"]:
            continue
        f = w.fields(i["body"])
        if not f["remind"] or f["event"] or SELF_DELIVERED.search(f["remind"]):
            continue
        dates = [d for d in (w.parse_date(r, day) for r in w.TEXT_DATE.findall(f["remind"])) if d]
        until = w.parse_date(f["until"], day) if f["until"] else None
        due = min(dates) if dates else until
        if due is None or due > day:
            continue
        if due == day and "calendar" in f["remind"].lower():
            continue
        out.append({"id": i["id"], "what": f["what"], "where": f["where"],
                    "due": due.isoformat(),
                    "until": until.isoformat() if until else None,
                    "overdue": bool(until and until < day)})
    return out


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("shopping")
    s.add_argument("--date", required=True)
    p = sub.add_parser("peer")
    p.add_argument("--date", required=True)
    w = sub.add_parser("save")
    w.add_argument("file")
    q = sub.add_parser("queue")
    q.add_argument("--record", action="store_true")
    r = sub.add_parser("reminders")
    r.add_argument("--date", required=True)
    a = ap.parse_args()

    if a.cmd == "queue":
        queue(a.record)
        return

    if a.cmd == "save":
        body = sys.stdin.read().strip()
        os.makedirs(os.path.dirname(os.path.abspath(a.file)), exist_ok=True)
        with open(a.file, "w", encoding="utf-8") as f:
            f.write(body + "\n" if body else "")
        print(f"saved {len(body)} chars")
        return

    day = dt.date.fromisoformat(a.date)
    if a.cmd == "reminders":
        try:
            items = reminders(day)
        except Exception as e:  # a broken list must not kill the briefing
            print(json.dumps({"date": day.isoformat(), "unreadable": str(e)[:200]},
                             ensure_ascii=False))
            return
        print(json.dumps({"date": day.isoformat(), "items": items},
                         ensure_ascii=False, indent=1))
        return
    if a.cmd == "peer":
        d1, d2 = day - dt.timedelta(days=1), day - dt.timedelta(days=2)
        out = {"summary_date": d1.isoformat(),
               "notes": peer_notes(d1),
               "previous_notes": peer_notes(d2),
               "mentions": peer_notes(d1, MENTIONS_HEADING)}
        if out["notes"] is None:
            out["missing"] = True
        print(json.dumps(out, ensure_ascii=False, indent=1))
        return

    out = {"date": day.isoformat(), "free_list": free_list()}
    if out["free_list"] is None:
        out["unreadable"] = ["free_list"]
    print(json.dumps(out, ensure_ascii=False, indent=1))


if __name__ == "__main__":
    main()
