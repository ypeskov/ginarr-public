#!/usr/bin/env python3
"""State of Ginarr's proactive layers 2 and 3: loose ends and the thinker's journal.

  proactive.py harvest [--days N]       pull `## Loose ends` bullets from the last N days of
                                        summaries into open tails (idempotent); tails past
                                        their life move to `asking`; stale pending sends fail
  proactive.py tails [--all]            JSON: open tails (--all: every tail)
  proactive.py asks                     JSON: tails waiting for "drop it or keep it?",
                                        `due` when not asked in the last ASK_EVERY days
  proactive.py tail-add TEXT [--born YYYY-MM-DD] [--source S]
  proactive.py tail-keep ID [NOTE]      the owner said keep: open again, a fresh life
  proactive.py tail-close ID STATE NOTE close a tail: done | dropped
  proactive.py journal [--days N]       JSON: recent sends and runs (default 14 days)
  proactive.py pending                  JSON: delivered sends that have no reaction yet
  proactive.py save --kind tail|insight|ask [--ref tN] [--sources S] [--window W]
                                        stdin -> appended to $THINK_MSG, records a send as
                                        `pending`; prints the send id
  proactive.py delivered MESSAGE_ID     mark the pending sends delivered (the wrapper calls this)
  proactive.py undelivered REASON       mark the pending sends failed
  proactive.py react ID REACTION [NOTE] replied | acted | ignored | stop | useless
  proactive.py run WINDOW RESULT NOTE   record one thinker run: RESULT sent | silent | failed
  proactive.py stats [--days N]         plain-text summary for the owner
  proactive.py render                   rewrite the human-readable journal note

State lives in the Auto-Wiki vault under `proactive/state.json`; every write
also re-renders `proactive/journal.md`, which the owner reads in his vault viewer.
A tail lives TAIL_TTL days from the day it was said. It never disappears on
its own: past its life, or after two ignored nudges, it moves to `asking`, and
the thinker asks the owner outright whether to drop it, again every ASK_EVERY
days until he answers (the owner prefers an explicit question to silent drops).
"""
import argparse
import datetime as dt
import json
import os
import re
import sys
import tempfile
from zoneinfo import ZoneInfo

VAULT = os.path.expanduser(os.environ.get("GINARR_VAULT_ROOT", "~/vault/Auto-Wiki"))
DIR = os.path.join(VAULT, "proactive")
STATE = os.path.join(DIR, "state.json")
JOURNAL_MD = os.path.join(DIR, "journal.md")
SUMMARIES = os.path.join(VAULT, "logs", "summaries")
MSG = os.path.expanduser(os.environ.get("THINK_MSG", "~/.cache/ginarr-think/last_message.txt"))
TZ = ZoneInfo(os.environ.get("OWNER_TZ", "Europe/Berlin"))

TAIL_TTL = 14
MAX_NUDGES = 2
ASK_EVERY = 3
REACTIONS = ("replied", "acted", "ignored", "stop", "useless")
REACTION_LABEL = {
    "replied": "replied",
    "acted": "did it",
    "ignored": "no reply",
    "stop": "asked not to get this kind",
    "useless": "said it was useless",
    None: "awaiting reaction",
}
TAIL_STATE_LABEL = {"open": "open", "asking": "asking whether to drop", "done": "done",
                    "dropped": "dropped", "expired": "expired"}


def now():
    return dt.datetime.now(TZ)


def load():
    try:
        with open(STATE, encoding="utf-8") as fh:
            st = json.load(fh)
    except FileNotFoundError:
        st = {}
    st.setdefault("tails", [])
    st.setdefault("sends", [])
    st.setdefault("runs", [])
    st.setdefault("seq", {"t": 0, "p": 0})
    return st


def store(st):
    os.makedirs(DIR, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=DIR, prefix=".state.")
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(st, fh, ensure_ascii=False, indent=1)
    os.replace(tmp, STATE)
    render(st)


def next_id(st, kind):
    st["seq"][kind] += 1
    return f"{kind}{st['seq'][kind]}"


def find(items, ident):
    for it in items:
        if it["id"] == ident:
            return it
    sys.exit(f"no such id: {ident}")


def norm(text):
    return re.sub(r"\W+", " ", text.lower()).strip()


# ---------- tails ----------

def to_asking(t, why):
    t.update(state="asking", note=why)
    t.setdefault("last_asked", None)


def expire(st, today):
    for t in st["tails"]:
        if t["state"] != "open":
            continue
        born = dt.date.fromisoformat(t["born"])
        if (today - born).days > TAIL_TTL:
            to_asking(t, f"open for more than {TAIL_TTL} days")


def add_tail(st, text, born, source):
    key = norm(text)
    for t in st["tails"]:
        if norm(t["text"]) == key:
            return None
    t = {"id": next_id(st, "t"), "text": text.strip(), "born": born, "source": source,
         "nudges": 0, "last_nudged": None, "last_asked": None, "state": "open", "closed": None,
         "note": None}
    st["tails"].append(t)
    return t


def summary_tails(path):
    out, inside = [], False
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            if line.startswith("## "):
                inside = line.strip().lower() == "## loose ends"
                continue
            if inside and line.startswith("- "):
                text = line[2:].strip()
                if text and text.lower() not in ("(none)", "none"):
                    out.append(text)
    return out


def cmd_harvest(a):
    st = load()
    today = now().date()
    added = []
    for back in range(a.days, 0, -1):
        d = today - dt.timedelta(days=back)
        path = os.path.join(SUMMARIES, f"{d:%Y}", f"{d:%m}", f"{d.isoformat()}.md")
        if not os.path.exists(path):
            continue
        rel = os.path.relpath(path, VAULT)
        for text in summary_tails(path):
            if (today - d).days > TAIL_TTL:
                continue
            t = add_tail(st, text, d.isoformat(), rel)
            if t:
                added.append(t["id"])
    expire(st, today)
    # A send the wrapper never confirmed belongs to an earlier, broken run.
    for s in st["sends"]:
        if s["status"] == "pending":
            s["status"] = "failed"
            s["reaction_note"] = "delivery never confirmed"
    store(st)
    print(json.dumps({"added": added, "open": sum(t["state"] == "open" for t in st["tails"])}))


def cmd_tails(a):
    st = load()
    rows = st["tails"] if a.all else [t for t in st["tails"] if t["state"] == "open"]
    print(json.dumps(rows, ensure_ascii=False, indent=1))


def cmd_asks(a):
    st = load()
    cut = now() - dt.timedelta(days=ASK_EVERY)
    rows = []
    for t in st["tails"]:
        if t["state"] != "asking":
            continue
        last = t.get("last_asked")
        rows.append(dict(t, due=last is None or dt.datetime.fromisoformat(last) <= cut))
    print(json.dumps(rows, ensure_ascii=False, indent=1))


def cmd_tail_keep(a):
    st = load()
    t = find(st["tails"], a.id)
    t.update(state="open", born=now().date().isoformat(), nudges=0, last_nudged=None,
             last_asked=None, closed=None, note=a.note or "keep")
    store(st)
    print(f"{a.id}: open again")


def cmd_tail_add(a):
    st = load()
    t = add_tail(st, a.text, a.born or now().date().isoformat(), a.source or "session")
    store(st)
    print(t["id"] if t else "duplicate, not added")


def cmd_tail_close(a):
    if a.state not in ("done", "dropped"):
        sys.exit("state must be done | dropped")
    st = load()
    t = find(st["tails"], a.id)
    t.update(state=a.state, closed=now().date().isoformat(), note=a.note)
    store(st)
    print(f"{a.id}: {a.state}")


# ---------- sends ----------

def cmd_save(a):
    text = sys.stdin.read().strip()
    if not text:
        sys.exit("empty message on stdin")
    st = load()
    if a.kind in ("tail", "ask"):
        if not a.ref:
            sys.exit("--ref tN is required for a tail or an ask")
        find(st["tails"], a.ref)
    sid = next_id(st, "p")
    stamp = now()
    window = a.window or ("morning" if stamp.hour < 13 else "evening")
    st["sends"].append({"id": sid, "ts": stamp.isoformat(timespec="seconds"), "window": window,
                        "kind": a.kind, "ref": a.ref, "text": text, "sources": a.sources,
                        "status": "pending", "message_id": None,
                        "reaction": None, "reaction_note": None, "reaction_ts": None})
    store(st)
    os.makedirs(os.path.dirname(MSG), exist_ok=True)
    with open(MSG, "a", encoding="utf-8") as fh:
        if fh.tell():
            fh.write("\n")
        fh.write(text + f" [{sid}]\n")
    print(sid)


def pending_sends(st):
    rows = [s for s in st["sends"] if s["status"] == "pending"]
    if not rows:
        sys.exit("no pending send")
    return rows


def cmd_delivered(a):
    st = load()
    for s in pending_sends(st):
        s.update(status="delivered", message_id=a.message_id)
        if s["ref"]:
            t = find(st["tails"], s["ref"])
            if s["kind"] == "tail":
                t["nudges"] += 1
                t["last_nudged"] = s["ts"]
            elif s["kind"] == "ask":
                t["last_asked"] = s["ts"]
        print(f"{s['id']}: delivered")
    store(st)


def cmd_undelivered(a):
    st = load()
    for s in pending_sends(st):
        s.update(status="failed", reaction_note=a.reason)
        print(f"{s['id']}: failed")
    store(st)


def cmd_pending(a):
    st = load()
    rows = [s for s in st["sends"] if s["status"] == "delivered" and s["reaction"] is None]
    print(json.dumps(rows, ensure_ascii=False, indent=1))


def cmd_react(a):
    if a.reaction not in REACTIONS:
        sys.exit("reaction must be one of " + " | ".join(REACTIONS))
    st = load()
    s = find(st["sends"], a.id)
    s.update(reaction=a.reaction, reaction_note=a.note, reaction_ts=now().isoformat(timespec="seconds"))
    # Keep / drop answers to an ask go through tail-keep / tail-close; an
    # ignored ask leaves the tail asking, to be asked again.
    if s["kind"] in ("tail", "ask") and s["ref"]:
        t = find(st["tails"], s["ref"])
        if t["state"] in ("open", "asking"):
            if a.reaction == "acted":
                t.update(state="done", closed=now().date().isoformat(), note=a.note or "done")
            elif a.reaction in ("stop", "useless"):
                t.update(state="dropped", closed=now().date().isoformat(), note=a.note or REACTION_LABEL[a.reaction])
            elif s["kind"] == "tail" and a.reaction == "ignored" and t["nudges"] >= MAX_NUDGES:
                to_asking(t, f"{MAX_NUDGES} nudges without a reply")
    store(st)
    print(f"{a.id}: {a.reaction}")


def cmd_run(a):
    if a.result not in ("sent", "silent", "failed"):
        sys.exit("result must be sent | silent | failed")
    st = load()
    st["runs"].append({"ts": now().isoformat(timespec="seconds"), "window": a.window,
                       "result": a.result, "note": a.note})
    store(st)
    print("recorded")


# ---------- reporting ----------

def recent(rows, days, key="ts"):
    cut = now() - dt.timedelta(days=days)
    return [r for r in rows if dt.datetime.fromisoformat(r[key]) >= cut]


def cmd_journal(a):
    st = load()
    print(json.dumps({"sends": recent(st["sends"], a.days), "runs": recent(st["runs"], a.days),
                      "stop_notes": [s["reaction_note"] for s in st["sends"]
                                     if s["reaction"] in ("stop", "useless") and s["reaction_note"]]},
                     ensure_ascii=False, indent=1))


def stats_text(st, days):
    runs = recent(st["runs"], days)
    sends = [s for s in recent(st["sends"], days) if s["status"] == "delivered"]
    counts = {r: sum(s["reaction"] == r for s in sends) for r in REACTIONS}
    waiting = sum(s["reaction"] is None for s in sends)
    tails = st["tails"]
    lines = [f"Thinker over {days} days: runs {len(runs)}, sent {len(sends)}, "
             f"stayed silent {sum(r['result'] == 'silent' for r in runs)}."]
    if sends:
        lines.append("Reactions: " + ", ".join(f"{REACTION_LABEL[r]} {n}" for r, n in counts.items() if n)
                     + (f", awaiting {waiting}" if waiting else "") + ".")
        hit = counts["replied"] + counts["acted"]
        judged = len(sends) - waiting
        if judged:
            lines.append(f"Hits (replied or did it): {hit} of {judged}.")
    lines.append(f"Loose ends: open {sum(t['state'] == 'open' for t in tails)}, "
                 f"asking whether to drop {sum(t['state'] == 'asking' for t in tails)}, "
                 f"done {sum(t['state'] == 'done' for t in tails)}, "
                 f"dropped {sum(t['state'] == 'dropped' for t in tails)}.")
    return "\n".join(lines)


def cmd_stats(a):
    print(stats_text(load(), a.days))


def render(st):
    out = ["---", "title: Thinker journal", "---", "",
           "# Thinker journal", "",
           "What Ginarr wrote first, what you did with it, and which loose ends from conversations it keeps. "
           "Rebuilt from `state.json` on every change; do not edit by hand.", "",
           "## Last 14 days", "", stats_text(st, 14), "", "## Sent", ""]
    for s in reversed(st["sends"][-60:]):
        when = s["ts"][:16].replace("T", " ")
        status = REACTION_LABEL[s["reaction"]] if s["status"] == "delivered" else "not delivered"
        note = f" ({s['reaction_note']})" if s.get("reaction_note") else ""
        out.append(f"- **{s['id']}** {when}, {s['kind']}{' ' + s['ref'] if s['ref'] else ''}: "
                   f"{s['text'].splitlines()[0][:200]}  \n  → {status}{note}")
    out += ["", "## Loose ends", ""]
    for t in sorted(st["tails"], key=lambda t: (t["state"] not in ("open", "asking"), t["born"])):
        extra = f", nudged {t['nudges']}" if t["nudges"] else ""
        closed = f", {t['note']}" if t["state"] != "open" and t.get("note") else ""
        out.append(f"- **{t['id']}** [{TAIL_STATE_LABEL[t['state']]}] {t['born']}: {t['text']}{extra}{closed}")
    out += ["", "## Runs", ""]
    for r in reversed(st["runs"][-40:]):
        out.append(f"- {r['ts'][:16].replace('T', ' ')} {r['window']}: {r['result']}. {r['note']}")
    os.makedirs(DIR, exist_ok=True)
    with open(JOURNAL_MD, "w", encoding="utf-8") as fh:
        fh.write("\n".join(out) + "\n")


def cmd_render(a):
    render(load())
    print(JOURNAL_MD)


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("harvest"); s.add_argument("--days", type=int, default=TAIL_TTL); s.set_defaults(f=cmd_harvest)
    s = sub.add_parser("tails"); s.add_argument("--all", action="store_true"); s.set_defaults(f=cmd_tails)
    s = sub.add_parser("tail-add"); s.add_argument("text"); s.add_argument("--born"); s.add_argument("--source"); s.set_defaults(f=cmd_tail_add)
    s = sub.add_parser("asks"); s.set_defaults(f=cmd_asks)
    s = sub.add_parser("tail-keep"); s.add_argument("id"); s.add_argument("note", nargs="?"); s.set_defaults(f=cmd_tail_keep)
    s = sub.add_parser("tail-close"); s.add_argument("id"); s.add_argument("state"); s.add_argument("note"); s.set_defaults(f=cmd_tail_close)
    s = sub.add_parser("journal"); s.add_argument("--days", type=int, default=14); s.set_defaults(f=cmd_journal)
    s = sub.add_parser("pending"); s.set_defaults(f=cmd_pending)
    s = sub.add_parser("save"); s.add_argument("--kind", required=True, choices=["tail", "insight", "ask"])
    s.add_argument("--ref"); s.add_argument("--sources"); s.add_argument("--window"); s.set_defaults(f=cmd_save)
    s = sub.add_parser("delivered"); s.add_argument("message_id"); s.set_defaults(f=cmd_delivered)
    s = sub.add_parser("undelivered"); s.add_argument("reason"); s.set_defaults(f=cmd_undelivered)
    s = sub.add_parser("react"); s.add_argument("id"); s.add_argument("reaction"); s.add_argument("note", nargs="?"); s.set_defaults(f=cmd_react)
    s = sub.add_parser("run"); s.add_argument("window"); s.add_argument("result"); s.add_argument("note"); s.set_defaults(f=cmd_run)
    s = sub.add_parser("stats"); s.add_argument("--days", type=int, default=14); s.set_defaults(f=cmd_stats)
    s = sub.add_parser("render"); s.set_defaults(f=cmd_render)
    a = p.parse_args()
    a.f(a)


if __name__ == "__main__":
    main()
