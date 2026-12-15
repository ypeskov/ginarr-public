#!/usr/bin/env python3
"""The owner's watch list: things Ginarr checks on its own and reports when they fire.

  watch.py list [--often] [--all]       JSON: active watch items (assigns ids to hand-written
                                        ones); --often keeps only the half-hourly ones,
                                        --all adds the reminders
  watch.py add TEXT [--where W] [--until DATE] [--repeat] [--often] [--pulse] [--remind HOW] [--event]
  watch.py status ID TEXT [--remind HOW] [--pulse]
                                        replace the item's last-check line; --remind
                                        also rewrites how a reminder is delivered,
                                        --pulse marks the item `pulse`
  watch.py close ID REASON              tick the item and move it to the archive
  watch.py save FILE                    stdin -> file (the agent's message for the wrapper)

The list is a note in the main vault, _Lists/Watch.md by default ($WATCH_FILE
overrides it), so the owner sees everything Ginarr watches or reminds him about
in one place, and can add items by hand. Item line:

  - [ ] what to wait for | where: where to look | until: 17.10 | repeat | often ^w3
      - 11.10 07:15: last check result

Only the first part is required. `until` is a deadline (DD.MM, DD.MM.YYYY or
YYYY-MM-DD); `repeat` keeps the item open after it fires; `often` adds the item
to the half-hourly check on top of morning and evening; `pulse` makes a check
with nothing new report one short line instead of staying silent. `remind: how` marks
a reminder the owner asked for (hourly nag, calendar event): it is listed for
the overview but never checked, so plain `list` leaves it out. `event` marks
a reminder about something that happens at its time whether or not the owner
acts (an appointment, a visit): `list` closes such a line on its own once the
date has passed (see `reminder_expired`). A reminder about a task is never
closed by date, only explicitly. An item ticked by
the owner is treated as closed. Closed items live in Auto-Wiki/proactive/watch_archive.md,
newest first, so the list itself holds only what is open.
"""
import argparse
import datetime as dt
import json
import os
import re
import sys
from zoneinfo import ZoneInfo

VAULT = os.path.expanduser(os.environ.get("OBSIDIAN_VAULT", "~/vault"))
WATCH = os.path.expanduser(os.environ.get("WATCH_FILE", os.path.join(VAULT, "_Lists", "Watch.md")))
ARCHIVE = os.path.join(VAULT, "Auto-Wiki", "proactive", "watch_archive.md")
TZ = ZoneInfo(os.environ.get("OWNER_TZ", "Europe/Berlin"))

WATCH_H = "## Watching"
REMIND_H = "## Reminders"
HEADER = """---
title: Watch
---

# Watch

Everything Ginarr watches or reminds you about. Items under "Watching" are checked morning and evening (those marked `often` also every half hour), and Telegram hears about them only when something fires. "Reminders" arrive on Telegram or from the calendar, as the item says; a task with a date also shows in the morning and evening briefing from that date until it is closed.
Items can be added by hand: `- [ ] what to wait for | where: where to look | until: 20.10`. A tick means closed; the item moves to the archive (in Auto-Wiki, not on the dashboard). A reminder marked `event` (an appointment, a visit, a meeting) closes itself the day after its date. Tasks never close on their own: only by a tick or by the word "done".
"""
ARCHIVE_HEADER = """---
title: Watch archive
---

# Watch archive

Closed items from [[Watch]], newest first.
"""

ITEM = re.compile(r"^- \[( |x|X)\]\s+(.*?)\s*(?:\^(w\d+))?\s*$")
STATUS = re.compile(r"^\s+- (.*)$")
DATE_RE = re.compile(r"^(\d{1,2})\.(\d{1,2})(?:\.(\d{4}))?$")
# Dates inside free text: 19.10, 19.10.2026, 2026-10-19 (not times such as 09:00).
TEXT_DATE = re.compile(r"(?<![\d.:-])(\d{4}-\d{2}-\d{2}|\d{1,2}\.\d{1,2}(?:\.\d{4})?)(?![\d:-]|\.\d)")
# A reminder that comes back or keeps coming until answered never expires by date.
RECURRING = re.compile(r"nag|\bevery\b|daily|weekly|monthly|yearly|annually|until (?:done|answered|confirmed)", re.I)
# A date written without a year is trusted as "past" only this many days back:
# further than that it is as likely a date in the coming year.
YEARLESS_WINDOW = 60


def now():
    return dt.datetime.now(TZ)


def parse_date(s, ref):
    s = s.strip()
    try:
        return dt.date.fromisoformat(s)
    except ValueError:
        pass
    m = DATE_RE.match(s)
    if not m:
        return None
    d, mo = int(m.group(1)), int(m.group(2))
    years = [int(m.group(3))] if m.group(3) else [ref.year - 1, ref.year, ref.year + 1]
    best = None
    for y in years:
        try:
            c = dt.date(y, mo, d)
        except ValueError:
            continue
        if best is None or abs((c - ref).days) < abs((best - ref).days):
            best = c
    return best


def parse(path):
    """-> (active, closed); items are dicts with done, body, id, status."""
    try:
        with open(path, encoding="utf-8") as f:
            lines = f.read().splitlines()
    except FileNotFoundError:
        return [], []
    # The tick decides, not the section: the owner may append anywhere.
    active, closed, last = [], [], None
    for line in lines:
        if line.startswith("#"):
            last = None
            continue
        m = ITEM.match(line)
        if m:
            last = {"done": m.group(1) != " ", "body": m.group(2), "id": m.group(3), "status": None}
            (closed if last["done"] else active).append(last)
            continue
        s = STATUS.match(line)
        if s and last is not None and last["status"] is None:
            last["status"] = s.group(1)
    return active, closed


def load():
    """-> (active, closed): open items from the list, closed ones from both files.

    An item unticked by hand in the archive comes back to the list."""
    a1, c1 = parse(WATCH)
    a2, c2 = parse(ARCHIVE)
    return a1 + a2, c1 + c2


def save_text(path, text):
    try:
        with open(path, encoding="utf-8") as f:
            if f.read() == text:
                return
    except FileNotFoundError:
        pass
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write(text)
    os.replace(tmp, path)


def write(active, closed):
    # Ticked items go to the top of the archive; hand-written items get ids.
    still = [i for i in active if not i["done"]]
    closed = [i for i in active if i["done"]] + [i for i in closed if i["done"]]
    used = [int(i["id"][1:]) for i in still + closed if i["id"]]
    nxt = max(used, default=0) + 1
    for i in still + closed:
        if not i["id"]:
            i["id"] = f"w{nxt}"
            nxt += 1
        if i["done"] and not (i["status"] or "").startswith("closed"):
            i["status"] = f"closed {now():%d.%m}: ticked"

    def render(i):
        out = f"- [{'x' if i['done'] else ' '}] {i['body']} ^{i['id']}"
        if i["status"]:
            out += f"\n    - {i['status']}"
        return out

    def section(title, items):
        return f"\n{title}\n\n" + ("\n".join(render(i) for i in items) or "Empty.") + "\n"

    watched = [i for i in still if not fields(i["body"])["remind"]]
    reminders = [i for i in still if fields(i["body"])["remind"]]
    save_text(WATCH, HEADER + section(WATCH_H, watched) + section(REMIND_H, reminders))
    save_text(ARCHIVE, ARCHIVE_HEADER + "\n" + "\n".join(render(i) for i in closed) + ("\n" if closed else ""))
    return still, closed


def fields(body):
    parts = [p.strip() for p in body.split(" | ")]
    out = {"what": parts[0], "where": None, "until": None, "repeat": False, "often": False,
           "pulse": False, "remind": None, "event": False}
    for p in parts[1:]:
        k, _, v = p.partition(":")
        k = k.strip().lower()
        if k == "where":
            out["where"] = v.strip()
        elif k == "until":
            out["until"] = v.strip()
        elif k == "repeat":
            out["repeat"] = True
        elif k == "often":
            out["often"] = True
        elif k == "pulse":
            out["pulse"] = True
        elif k == "event":
            out["event"] = True
        elif k == "remind":
            out["remind"] = v.strip() or "yes"
    return out


def reminder_expired(f, today):
    """True for an event reminder (`event`) whose date has passed.

    Only lines marked as an event qualify: a task stays open until the owner
    closes it, whatever its date. The date is the latest
    of `until` and every date in the delivery text. No date, a recurring delivery
    (nag, "every ...", "until done") or a date that cannot be placed in a
    year with confidence: not expired."""
    if not f["event"] or not f["remind"] or RECURRING.search(f["remind"]):
        return False
    raw = ([f["until"]] if f["until"] else []) + TEXT_DATE.findall(f["remind"])
    dates = []
    for r in raw:
        d = parse_date(r, today)
        if d is None:
            continue
        yearless = bool(DATE_RE.match(r.strip()) and not DATE_RE.match(r.strip()).group(3))
        if yearless and d < today and (today - d).days > YEARLESS_WINDOW:
            return False  # could be next year's date; leave it to the owner
        dates.append(d)
    return bool(dates) and max(dates) < today


def find(items, wid):
    for i in items:
        if i["id"] == wid:
            return i
    sys.exit(f"no active item {wid}")


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    l = sub.add_parser("list")
    l.add_argument("--often", action="store_true")
    l.add_argument("--all", action="store_true")
    a = sub.add_parser("add")
    a.add_argument("text")
    a.add_argument("--where")
    a.add_argument("--until")
    a.add_argument("--repeat", action="store_true")
    a.add_argument("--often", action="store_true")
    a.add_argument("--pulse", action="store_true")
    a.add_argument("--remind")
    a.add_argument("--event", action="store_true")
    s = sub.add_parser("status")
    s.add_argument("id")
    s.add_argument("text")
    s.add_argument("--remind")
    s.add_argument("--pulse", action="store_true")
    c = sub.add_parser("close")
    c.add_argument("id")
    c.add_argument("reason")
    w = sub.add_parser("save")
    w.add_argument("file")
    args = ap.parse_args()

    if args.cmd == "save":
        body = sys.stdin.read().strip()
        os.makedirs(os.path.dirname(os.path.abspath(args.file)), exist_ok=True)
        with open(args.file, "w", encoding="utf-8") as f:
            f.write(body + "\n" if body else "")
        print(f"saved {len(body)} chars")
        return

    t = now()
    active, closed = load()

    if args.cmd == "list":
        today = t.date()
        for i in active:
            if not i["done"] and reminder_expired(fields(i["body"]), today):
                i["done"] = True
                i["status"] = f"closed {t:%d.%m}: event passed"
        if active or closed:
            active, closed = write(active, closed)  # no-op unless the file drifted
        items = []
        for i in active:
            f = fields(i["body"])
            if args.often and not f["often"]:
                continue
            if f["remind"] and not args.all:
                continue
            until = parse_date(f["until"], today) if f["until"] else None
            items.append({"id": i["id"], **f,
                          "until_date": until.isoformat() if until else None,
                          "overdue": bool(until and until < today),
                          "last_check": i["status"]})
        print(json.dumps({"now": t.strftime("%Y-%m-%d %H:%M"), "items": items},
                         ensure_ascii=False, indent=1))
        return

    if args.cmd == "add":
        body = " ".join(args.text.split()).replace("|", "/")
        if args.where:
            body += f" | where: {args.where.replace('|', '/')}"
        if args.until:
            if parse_date(args.until, t.date()) is None:
                sys.exit(f"bad date: {args.until}")
            body += f" | until: {args.until}"
        if args.repeat:
            body += " | repeat"
        if args.often:
            body += " | often"
        if args.pulse:
            body += " | pulse"
        if args.event:
            if not args.remind:
                sys.exit("--event needs --remind: only a reminder line can be an event")
            body += " | event"
        if args.remind:
            body += f" | remind: {args.remind.replace('|', '/')}"
        item = {"done": False, "body": body, "id": None, "status": f"{t:%d.%m} added"}
        active.append(item)
        write(active, closed)
        print(item["id"])
        return

    i = find([x for x in active if not x["done"]], args.id)
    line = " ".join(args.text.split()) if args.cmd == "status" else " ".join(args.reason.split())
    if args.cmd == "status":
        i["status"] = f"{t:%d.%m %H:%M}: {line}"
        if args.remind:
            parts = [p for p in i["body"].split(" | ")
                     if p.partition(":")[0].strip().lower() != "remind"]
            i["body"] = " | ".join(parts + [f"remind: {args.remind.replace('|', '/')}"])
        if args.pulse and not fields(i["body"])["pulse"]:
            parts = i["body"].split(" | ")
            rem = [p for p in parts if p.partition(":")[0].strip().lower() == "remind"]
            i["body"] = " | ".join([p for p in parts if p not in rem] + ["pulse"] + rem)
    else:
        i["done"] = True
        i["status"] = f"closed {t:%d.%m}: {line}"
    write(active, closed)
    print("ok")


if __name__ == "__main__":
    main()
