#!/usr/bin/env python3
"""Pantry ledger for the owner's kitchen: stock in, stock out, manual fixes.

Stock comes in from grocery transactions in orgfin (item lines live in the
transaction notes when a receipt was photographed) and goes out with food
entries in the kcal tracker (raw weights). Matching receipt lines and diary
entries to stock items is the agent's job; this script only fetches what is
new, applies the agent's decisions, and keeps the books.

State lives in $GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/:
  state.json   current stock plus the ids already processed
  log.jsonl    one line per applied operation (audit trail)
The owner's read-only view of the stock is rendered on every apply to
$OBSIDIAN_VAULT/_Lists/Stock.md (default ~/vault).

Environment: OWNER_TZ (default Europe/Berlin), KCAL_API_URL (default
https://kcal.example.com), KCAL_API_KEY (Kkal Tracker API key),
OBSIDIAN_VAULT, SHOPPING_FILE, PANTRY_FOOD_CATEGORY, PANTRY_NON_GROCERY,
GINARR_MAIL_ADDRESS, GINARR_SMTP_HOST.

Commands:
  pending                 new grocery transactions and diary entries, plus stock
  apply                   read {"ops": [...], "seen": {...}} from stdin, update stock
  show                    current stock with age in days
  rhythm [--days N]       purchase and eating frequency over the last N days
  grocery-total --date D  sum of grocery spend on a local date (EUR)
  menu-table              read {"meals": [...]} from stdin, print the menu block
  table                   read {"blocks": [...]} from stdin, print fixed-width tables
  tg-html FILE            convert a message file to Telegram HTML (``` -> <pre>)
  email FILE              send a message file to the owner's mailbox (``` -> HTML tables)
  tg-images FILE DIR      render each table fence to DIR/N.png, the plain text to DIR/caption.txt
  thaw [--date D]         what is still to take out of the freezer today (empty: nothing)
  thaw-done [--left TEXT] mark today's freezer step done, or narrow it to what is left
  archive-week plan|fact  copy the week plan to wiki/entities/food/_data/menus/ (never overwrites)
  buy add|replace|tick|group ITEM...  merge items into the owner's one shopping list
  shop-check ITEM...      print the names no shop in the directory claims
  pin DATE MEAL [TEXT]    pin an owner decision about a future meal; pins lists them
  menu-png OUT, md-pictures FILE  render menu blocks as phone-width pictures

Exit codes: 0 success, 1 fetch error, 2 invalid input.
"""

import argparse
import glob
import re
import html
import json
import os
import smtplib
import subprocess
import sys
import urllib.error
import urllib.request
from collections import defaultdict
from email.mime.multipart import MIMEMultipart
from email.mime.text import MIMEText
from datetime import date, datetime, timedelta
from zoneinfo import ZoneInfo



def env(name, default=None):
    """An environment value, else the same key in the repo's .claude/.env (the
    file the cron wrappers source), so in-session runs see it too."""
    if os.environ.get(name):
        return os.environ[name]
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "..", ".env")
    try:
        for line in open(path, encoding="utf-8"):
            k, sep, v = line.strip().partition("=")
            if sep and k.strip() == name and v.strip():
                return v.strip().strip("'\"")
    except OSError:
        pass
    return default


TZ = ZoneInfo(env("OWNER_TZ", "Europe/Berlin"))
KCAL_API = env("KCAL_API_URL", "https://kcal.example.com").rstrip("/") + "/api/v1/data"
# The orgfin client ships with orgfin.run's account skill, synced either as a plugin or as a bare skill.
ORGFIN_CLIENT_GLOBS = [os.path.expanduser(p) for p in (
    "~/.claude/plugins/synced/*/orgfin-finance/skills/orgfin-finance/scripts/orgfin_client.py",
    "~/.claude/skills/synced/*/orgfin-finance/scripts/orgfin_client.py")]
# The orgfin expense category that holds food, and those of its children that are
# not groceries brought home (comma-separated, matched as substrings).
FOOD_CATEGORY = os.environ.get("PANTRY_FOOD_CATEGORY") or "Food"
NON_GROCERY = tuple(x.strip() for x in (os.environ.get("PANTRY_NON_GROCERY")
                                        or "Delivery,Fast food,Cafe").split(",") if x.strip())
OWNER_EMAIL = env("GINARR_MAIL_ADDRESS", "owner@example.com")
SMTP_HOST = env("GINARR_SMTP_HOST", "smtp.gmail.com")
FIRST_RUN_DAYS = 7
SEEN_KEEP = 2000


def die(msg, code=2):
    print(f"error: {msg}", file=sys.stderr)
    sys.exit(code)


def today():
    return datetime.now(TZ).date()


def state_dir():
    root = os.environ.get("GINARR_VAULT_ROOT")
    if not root:
        die("GINARR_VAULT_ROOT is not set")
    path = os.path.join(root, "wiki", "entities", "food", "_data", "pantry")
    os.makedirs(path, exist_ok=True)
    return path


def load_state():
    path = os.path.join(state_dir(), "state.json")
    if not os.path.exists(path):
        return {"stock": {}, "seen": {"orgfin": [], "kcal": []}, "last_sync": None}
    with open(path) as f:
        return json.load(f)


def save_state(st):
    path = os.path.join(state_dir(), "state.json")
    for k in st["seen"]:
        st["seen"][k] = st["seen"][k][-SEEN_KEEP:]
    tmp = path + ".tmp"
    with open(tmp, "w") as f:
        json.dump(st, f, ensure_ascii=False, indent=1, sort_keys=True)
    os.replace(tmp, path)
    render_md(st)


def main_vault():
    return os.path.expanduser(os.environ.get("OBSIDIAN_VAULT") or "~/vault")


def stock_view_path():
    return os.path.join(main_vault(), "_Lists", "Stock.md")


STORAGE = (("fridge", "Fridge"), ("freezer", "Freezer"), ("pantry", "Pantry"))
# Notes that name another spot on the kitchen side land in the pantry section.
STORAGE_ALIASES = {"on the counter": "pantry", "kitchen": "pantry", "drawer": "pantry",
                   "cupboard": "pantry", "frozen": "freezer", "refrigerator": "fridge"}
# Kinds that get their own table after the pantry so they do not crowd it, matched by
# item-name prefix: snack bars, and seasonings plus supplements.
KINDS = (("bars", "Snack bars", ("snack bar", "protein bar")),
         ("supplements", "Seasonings and supplements", ("seasoning", "spice", "psyllium", "protein powder")))


def kind_of(item):
    return next((key for key, _, prefixes in KINDS if item.startswith(prefixes)), None)


def storage_of(note):
    """Where an item lies, from the first storage word in its note; None if the note names none."""
    note = (note or "").lower()
    words = {k: k for k, _ in STORAGE}
    words.update(STORAGE_ALIASES)
    hits = [(note.find(w), place) for w, place in words.items() if w in note]
    return min(hits)[1] if hits else None


def render_md(st):
    """Write a read-only Markdown view of the stock to the owner's lists folder,
    one table per storage place."""
    lines = ["---", "title: Stock", f"updated: {st.get('last_sync') or ''}", "---", "",
             "# Stock", "",
             "An estimate, not a fact: in from orgfin receipts, out from the Kkal Tracker diary, "
             "fixed by the owner. Rendered by a script; correct it through the chat.", "",
             f"Last sync: {st.get('last_sync') or 'never'}"]
    groups = defaultdict(list)
    for it in stock_view(st):
        key = kind_of(it["item"]) or storage_of(it.get("note"))
        groups[key].append(it)
    sections = list(STORAGE) + [(k, t) for k, t, _ in KINDS] + [(None, "Location not given")]
    for key, title in sections:
        items = groups.get(key)
        if not items and key not in dict(STORAGE):
            continue
        lines += ["", f"## {title}", "",
                  "| Item | Qty | Bought | Days | Ready | Note |",
                  "|---|---|---|---|---|---|"]
        for it in sorted(items or [], key=lambda x: -(x["age_days"] or 0)):
            qty = f"{it['qty']:g} {'g' if it['unit'] == 'g' else 'pcs'}"
            ready = {True: "yes", False: "no"}.get(it.get("ready"), "")
            added = it.get("added") or ""
            if len(added) == 10:  # YYYY-MM-DD -> DD.MM, keeps the column from wrapping
                added = f"{added[8:10]}.{added[5:7]}"
            lines.append(f"| {it['item']} | {qty} | {added} | "
                         f"{'' if it['age_days'] is None else it['age_days']} | {ready} | {it.get('note') or ''} |")
        if not items:
            lines.append("| (empty) | | | | | |")
    path = stock_view_path()
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write("\n".join(lines) + "\n")


def log_ops(entries):
    with open(os.path.join(state_dir(), "log.jsonl"), "a") as f:
        for e in entries:
            f.write(json.dumps(e, ensure_ascii=False) + "\n")


# --- orgfin ---------------------------------------------------------------

def orgfin(*args):
    paths = [p for g in ORGFIN_CLIENT_GLOBS for p in glob.glob(g)]
    if not paths:
        die("orgfin client (orgfin-finance skill) not found", 1)
    client = paths[0]
    r = subprocess.run([sys.executable, client, *args], cwd=os.path.dirname(os.path.dirname(client)),
                       capture_output=True, text=True, timeout=120)
    if r.returncode != 0:
        die(f"orgfin {args[0]}: {r.stderr.strip()[:300]}", 1)
    return json.loads(r.stdout)


def grocery_category_ids():
    cats = orgfin("categories")
    # Expense categories may carry a "(-) " type prefix; children are "<parent> >> <child>".
    names = (FOOD_CATEGORY, f"(-) {FOOD_CATEGORY}")
    parent = next((c["id"] for c in cats if c["name"] in names), None)
    if parent is None:
        die(f"category {FOOD_CATEGORY!r} not found", 1)
    ids = [parent]
    for c in cats:
        name = c["name"]
        if name.startswith(tuple(f"{n} >> " for n in names)) and not any(x in name for x in NON_GROCERY):
            ids.append(c["id"])
    return ids


def grocery_transactions(d_from, d_to):
    ids = ",".join(str(i) for i in grocery_category_ids())
    rows, page = [], 1
    while True:
        batch = orgfin("tx-list", "--from", d_from.isoformat(), "--to", d_to.isoformat(),
                       "--types", "expense", "--categories", ids,
                       "--page", str(page), "--per-page", "100")
        rows.extend(batch)
        if len(batch) < 100:
            break
        page += 1
    out = []
    for t in rows:
        local = parse_ts(t["dateTime"]).astimezone(TZ)
        out.append({"id": t["id"], "date": local.date().isoformat(), "amount": t["amount"],
                    "category": (t.get("category") or {}).get("name"),
                    "label": t.get("label") or "", "notes": t.get("notes") or ""})
    return sorted(out, key=lambda x: (x["date"], x["id"]))


# --- kcal -----------------------------------------------------------------

def kcal_key():
    key = env("KCAL_API_KEY")
    if not key:
        die("KCAL_API_KEY is not set (the Kkal Tracker API key)", 1)
    return key


def kcal_food(d_from, d_to):
    # The API stores UTC; widen by a day so local-day edges are covered.
    qs = f"?type=food&from={(d_from - timedelta(days=1)).isoformat()}&to={d_to.isoformat()}"
    req = urllib.request.Request(KCAL_API + qs, headers={"X-API-Key": kcal_key()})
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            food = json.load(resp).get("food", [])
    except (urllib.error.URLError, ValueError) as e:
        die(f"kcal fetch failed: {e}", 1)
    out = []
    for e in food:
        if not e.get("meal_datetime"):
            continue
        local = parse_ts(e["meal_datetime"]).astimezone(TZ)
        if local.date() < d_from:
            continue
        out.append({"id": e["id"], "local": local.strftime("%Y-%m-%d %H:%M"),
                    "food": e.get("food"), "weight_g": e.get("weight")})
    return sorted(out, key=lambda x: (x["local"], x["id"]))


def parse_ts(ts):
    """Parse RFC3339 with Z and up to nanosecond fractions."""
    base, _, frac = ts.rstrip("Z").partition(".")
    dt = datetime.fromisoformat(base + ("." + frac[:6].ljust(6, "0") if frac else ""))
    return dt.replace(tzinfo=ZoneInfo("UTC")) if dt.tzinfo is None else dt


# --- commands -------------------------------------------------------------

def stock_view(st):
    t = today()
    items = []
    for name, it in sorted(st["stock"].items()):
        added = it.get("added")
        age = (t - date.fromisoformat(added)).days if added else None
        items.append({"item": name, **it, "age_days": age})
    return items


def cmd_pending(_):
    st = load_state()
    t = today()
    if st["last_sync"]:
        d_from = date.fromisoformat(st["last_sync"]) - timedelta(days=2)
    else:
        d_from = t - timedelta(days=FIRST_RUN_DAYS)
    seen_o, seen_k = set(st["seen"]["orgfin"]), set(st["seen"]["kcal"])
    purchases = [p for p in grocery_transactions(d_from, t) if p["id"] not in seen_o]
    eaten = [e for e in kcal_food(d_from, t) if e["id"] not in seen_k]
    print(json.dumps({"today": t.isoformat(), "last_sync": st["last_sync"],
                      "stock": stock_view(st), "new_purchases": purchases,
                      "new_eaten": eaten}, ensure_ascii=False, indent=1))


def cmd_apply(_):
    try:
        req = json.load(sys.stdin)
    except ValueError as e:
        die(f"stdin is not JSON: {e}")
    st = load_state()
    now = datetime.now(TZ).isoformat(timespec="seconds")
    t = today().isoformat()
    applied = []
    for op in req.get("ops", []):
        kind = op.get("op")
        name = (op.get("item") or "").strip().lower()
        if kind not in ("add", "consume", "set", "remove") or not name:
            die(f"bad op: {op}")
        cur = st["stock"].get(name)
        if kind == "remove":
            st["stock"].pop(name, None)
        else:
            qty = op.get("qty")
            if not isinstance(qty, (int, float)) or qty < 0:
                die(f"bad qty in op: {op}")
            unit = op.get("unit") or (cur or {}).get("unit") or "g"
            if cur and cur.get("unit") != unit and kind != "set":
                die(f"unit mismatch for {name}: stock in {cur.get('unit')}, op in {unit}")
            if kind == "add":
                base = cur["qty"] if cur else 0
                st["stock"][name] = {**(cur or {}), "qty": base + qty, "unit": unit,
                                     "added": op.get("added") or t}
            elif kind == "set":
                st["stock"][name] = {**(cur or {}), "qty": qty, "unit": unit,
                                     "added": op.get("added") or (cur or {}).get("added") or t}
            else:
                if not cur:
                    applied.append({**op, "ts": now, "skipped": "not in stock"})
                    continue
                cur["qty"] = max(0, cur["qty"] - qty)
                if cur["qty"] == 0:
                    st["stock"].pop(name)
            if name in st["stock"]:
                for k in ("ready", "note"):
                    if k in op:
                        st["stock"][name][k] = op[k]
        applied.append({**op, "ts": now})
    seen = req.get("seen", {})
    for k in ("orgfin", "kcal"):
        st["seen"][k].extend(i for i in seen.get(k, []) if i not in st["seen"][k])
    if seen:
        st["last_sync"] = t
    save_state(st)
    log_ops(applied)
    print(json.dumps({"applied": len(applied), "stock": stock_view(st)}, ensure_ascii=False, indent=1))


def cmd_show(_):
    print(json.dumps(stock_view(load_state()), ensure_ascii=False, indent=1))


def cmd_rhythm(a):
    t = today()
    d_from = t - timedelta(days=a.days - 1)
    buys = defaultdict(list)
    for p in grocery_transactions(d_from, t):
        buys[p["category"]].append(p["date"])
    eats = defaultdict(set)
    for e in kcal_food(d_from, t):
        eats[(e["food"] or "").strip().lower()].add(e["local"][:10])

    def cadence(days):
        days = sorted(set(days))
        gaps = [(date.fromisoformat(b) - date.fromisoformat(a)).days for a, b in zip(days, days[1:])]
        return {"days": len(days), "last": days[-1],
                "median_gap": sorted(gaps)[len(gaps) // 2] if gaps else None}

    out = {"window_days": a.days,
           "purchases_by_category": {c: cadence(d) for c, d in sorted(buys.items())},
           "eaten_top": sorted(({"food": f, **cadence(d)} for f, d in eats.items()),
                               key=lambda x: -x["days"])[:40]}
    print(json.dumps(out, ensure_ascii=False, indent=1))


def cmd_grocery_total(a):
    d = date.fromisoformat(a.date)
    print(round(sum(p["amount"] for p in grocery_transactions(d, d)), 2))


MENU_WIDTH = 30
# menu-table: rows at most this wide, rules (---, ===) as wide as the table:
# a note viewer on a phone wraps a code block after ~25 characters.
MENU_ROW_MAX = 25
TABLE_CACHE = "tables.json"
TABLE_CACHE_KEEP = 30


def remember_table(text, blocks):
    """Keep the source of a rendered table so `email` can draw it as HTML."""
    if not os.environ.get("GINARR_VAULT_ROOT"):
        return
    path = os.path.join(state_dir(), TABLE_CACHE)
    try:
        cache = json.load(open(path, encoding="utf-8"))
    except (OSError, ValueError):
        cache = []
    cache = [c for c in cache if c["text"] != text][-(TABLE_CACHE_KEEP - 1):]
    cache.append({"text": text, "blocks": blocks})
    with open(path, "w", encoding="utf-8") as f:
        json.dump(cache, f, ensure_ascii=False)


def cached_tables():
    if not os.environ.get("GINARR_VAULT_ROOT"):
        return {}
    try:
        return {c["text"]: c["blocks"] for c in
                json.load(open(os.path.join(state_dir(), TABLE_CACHE), encoding="utf-8"))}
    except (OSError, ValueError):
        return {}


def cmd_menu_table(_):
    """Fixed-width menu block, columns in label order: g, kcal, fat, carbs, protein.

    stdin: {"meals": [{"name": "BREAKFAST",
                       "items": [{"n": "Salmon fillet", "g": 150, "k": 310, "f": 20, "c": 0, "p": 31},
                                 {"n": "Cucumber", "g": 100, ..., "group": "salad"}]}]}
    Items with a "group" are printed last in the meal under a "<group>:" line.
    The block is MENU_WIDTH characters wide (fits a phone); the name column gets
    whatever the number columns leave; the rest of a longer name goes on the
    line(s) below its numbers.
    """
    try:
        meals = json.load(sys.stdin)["meals"]
    except (ValueError, KeyError) as e:
        die(f"bad menu json: {e}")
    keys = ("g", "k", "f", "c", "p")
    # Fibre ("fb", g, one decimal) is an optional last column, "Fb"; it appears
    # only when some item carries it, and then the row limit grows by its width
    # so the names do not shrink.
    fib = any(i.get("fb") is not None for m in meals for i in m["items"])
    ncol = 7 if fib else 6
    row_max = MENU_ROW_MAX + (5 if fib else 0)

    def row(name, vals, fb=None):
        r = [name] + [("" if v is None else str(round(v))) for v in vals]
        return r + ([fmt_fiber(fb)] if fib else [])

    def irow(i):
        return row(i["n"], [i.get(k) for k in keys], i.get("fb"))

    def total(label, items):
        # Grams are summed too: total weight per meal and day.
        return row(label, [sum(i.get(k) or 0 for i in items) for k in keys],
                   sum(i.get("fb") or 0 for i in items))

    every = [i for m in meals for i in m["items"]]
    day = total("DAY TOTAL", every)
    # The day total is not aligned: its 3- and 4-digit sums would widen every
    # column for one row, so it goes under the table as two plain lines.
    rows = [["", "g", "K", "F", "C", "P"] + (["Fb"] if fib else [])] + [irow(i) for i in every]
    rows += [total("total", m["items"]) for m in meals]
    w = [max(len(r[c]) for r in rows) for c in range(ncol)]
    # The name gets what the numbers leave under MENU_ROW_MAX (a phone fits
    # ~25 characters); totals have no name to cut.
    w[0] = min(w[0], row_max - sum(w[1:]) - (ncol - 1))

    def fmt(r):
        name = r[0] if r[0] == "total" else r[0][:w[0]]
        return " ".join([name.ljust(w[0])] + [r[c].rjust(w[c]) for c in range(1, ncol)]).rstrip()

    def item(r):
        # A name that does not fit is never cut: as many words as fit share the
        # numbers line, the rest goes below at full row width (clipped stubs are
        # unreadable in the archive later). A first word longer than the column
        # is split with a hyphen.
        words = r[0].split()
        if len(r[0]) <= w[0] or not words:
            return [fmt(r)]
        if len(words[0]) > w[0]:
            words[:1] = [words[0][:w[0] - 1] + "-", words[0][w[0] - 1:]]
        head = words.pop(0)
        while words and len(head) + 1 + len(words[0]) <= w[0]:
            head += " " + words.pop(0)
        return [fmt([head] + r[1:])] + (wrap(" ".join(words), row_max) if words else [])

    width = max(len(fmt(r)) for r in rows)
    out = [fmt(rows[0])]
    for n, m in enumerate(meals):
        if n:
            out.append("")
        out.append(m["name"])
        group = None
        # Grouped items (a salad) go after the rest of the meal under "<group>:".
        for i in sorted(m["items"], key=lambda i: bool(i.get("group"))):
            if i.get("group") and i["group"] != group:
                group = i["group"]
                out.append(f"{group}:")
            out += item(irow(i))
        out += ["-" * width, fmt(total("total", m["items"]))]
    out += ["", "=" * width, f"DAY TOTAL {day[2]} kcal, {day[1]} g",
            f"F {day[3]}  C {day[4]}  P {day[5]}" + (f"  Fb {day[6]}" if fib else "")]
    text = "\n".join(out)
    # Cached so tg-images and email can draw the same menu as a real table
    # (the wrapped monospace block is hard to read).
    remember_table(text, [{"menu": meals}])
    print(text)


def fmt_fiber(v):
    """Fibre grams with one decimal ("0.7"), blank when unknown."""
    if v is None:
        return ""
    return "0" if round(v, 1) == 0 else f"{v:.1f}"


def wrap(text, width):
    """Split text into lines of at most width characters, on spaces where possible."""
    lines, cur = [], ""
    for word in text.split():
        while len(word) > width:
            if cur:
                lines.append(cur)
                cur = ""
            lines.append(word[:width])
            word = word[width:]
        if not cur:
            cur = word
        elif len(cur) + 1 + len(word) <= width:
            cur += " " + word
        else:
            lines.append(cur)
            cur = word
    return lines + [cur] if cur or not lines else lines


def ordered_rows(rows, order, title):
    """Sort the rows under each header by the first cell, in "order"; a label
    outside "order" is an error, so every day of a plan reads the same way."""
    out, group = [], []

    def flush():
        for r in group:
            if r[0] not in order:
                die(f"block {title!r}: label {r[0]!r} is not one of {order}")
        out.extend(sorted(group, key=lambda r: order.index(r[0])))
        group.clear()

    for r in rows:
        if len(r) > 1:
            group.append(r)
        else:
            flush()
            out.append(r)
    flush()
    return out


def cmd_table(_):
    """Fixed-width tables for lists (stock, shopping list, week plan).

    stdin: {"blocks": [{"title": "STOCK", "cols": ["", "qty", "date"],
                        "rows": [["pantry:"], ["bulgur", "850 g", "09.10"], []],
                        "flex": 0, "indent": 0, "align": "lrr"}]}
    Each block is MENU_WIDTH characters wide. The "flex" column (default 0)
    gets whatever the other columns leave; a longer value wraps onto
    continuation lines. Other columns are sized to their content. "align" has
    one l/r letter per column (default: flex left, the rest right). A row with
    one cell is a header printed flush left as given; an empty row is a blank
    line; every other row is shifted right by "indent" spaces. "order" (a list
    of first-cell labels) sorts the rows under each header and rejects any
    other label.
    """
    try:
        blocks = json.load(sys.stdin)["blocks"]
    except (ValueError, KeyError) as e:
        die(f"bad table json: {e}")
    out = []
    for b in blocks:
        cols = [str(c) for c in b.get("cols") or []]
        rows = [[("" if v is None else str(v)) for v in r] for r in b["rows"]]
        if b.get("order"):
            rows = ordered_rows(rows, b["order"], b.get("title"))
            b["rows"] = rows
        n = max([len(cols)] + [len(r) for r in rows if len(r) > 1])
        flex = b.get("flex", 0)
        indent = b.get("indent", 0)
        align = b.get("align") or "".join("l" if c == flex else "r" for c in range(n))
        full = [r + [""] * (n - len(r)) for r in ([cols] if cols else []) + [r for r in rows if len(r) > 1]]
        w = [max(len(r[c]) for r in full) if full else 0 for c in range(n)]
        w[flex] = MENU_WIDTH - indent - sum(w[c] for c in range(n) if c != flex) - (n - 1)
        if w[flex] < 4:
            die(f"block {b.get('title')!r}: fixed columns leave {w[flex]} characters for the flex column")

        def fmt(r):
            r = r + [""] * (n - len(r))
            lines = []
            for k, part in enumerate(wrap(r[flex], w[flex])):
                cells = [(part if c == flex else (r[c] if k == 0 else "")) for c in range(n)]
                lines.append((" " * indent + " ".join(
                    cells[c].ljust(w[c]) if align[c] == "l" else cells[c].rjust(w[c])
                    for c in range(n))).rstrip())
            return lines

        if out:
            out.append("")
        if b.get("title"):
            out.append(b["title"])
        if cols:
            out += fmt(cols)
            out.append("-" * MENU_WIDTH)
        for r in rows:
            if not r:
                out.append("")
            elif len(r) == 1:
                out += wrap(r[0], MENU_WIDTH)
            else:
                out += fmt(r)
    text = "\n".join(out)
    remember_table(text, blocks)
    print(text)


def cmd_tg_html(a):
    """Escape a plain-text message for Telegram HTML; ``` fenced blocks become <pre>."""
    text = open(a.file, encoding="utf-8").read()
    parts = text.split("```")
    out = []
    for n, part in enumerate(parts):
        part = part.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
        out.append(f"<pre>{part.strip(chr(10))}</pre>" if n % 2 else part)
    sys.stdout.write("".join(out))


FONT = "-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif"


def html_table(b):
    """One `table` block as an email-safe HTML table (inline styles only)."""
    rows = [[("" if v is None else str(v)) for v in r] for r in b["rows"]]
    cols = [str(c) for c in b.get("cols") or []]
    n = max([len(cols)] + [len(r) for r in rows if len(r) > 1] + [1])
    flex = b.get("flex", 0)
    align = b.get("align") or "".join("l" if c == flex else "r" for c in range(n))
    pad = "22px" if b.get("indent") else "10px"
    td = "padding:7px 10px;border-bottom:1px solid #eceef1;vertical-align:top;"
    out = [f'<table cellpadding="0" cellspacing="0" style="border-collapse:collapse;width:100%;'
           f'max-width:560px;margin:0 0 24px;font-family:{FONT};font-size:15px;color:#1f2328">']
    if b.get("title"):
        out.append(f'<tr><td colspan="{n}" style="padding:0 10px 8px;font-size:17px;font-weight:700;'
                   f'border-bottom:2px solid #2f6f4f;letter-spacing:.3px">{html.escape(b["title"])}</td></tr>')
    if any(cols):
        out.append("<tr>" + "".join(
            f'<td style="padding:6px 10px;font-size:12px;color:#6b7280;text-transform:uppercase;'
            f'text-align:{"left" if align[c] == "l" else "right"}">{html.escape(cols[c] if c < len(cols) else "")}</td>'
            for c in range(n)) + "</tr>")
    for r in rows:
        if not r:
            continue
        if len(r) == 1:
            out.append(f'<tr><td colspan="{n}" style="padding:12px 10px 6px;background:#f3f6f4;'
                       f'font-weight:700;color:#2f6f4f">{html.escape(r[0].rstrip(":"))}</td></tr>')
            continue
        r = r + [""] * (n - len(r))
        cells = []
        for c in range(n):
            style = td + f'text-align:{"left" if align[c] == "l" else "right"};'
            if c == 0:
                style += f"padding-left:{pad};"
            if c != flex:
                style += "white-space:nowrap;width:1%;"
                if align[c] == "l":
                    style += "color:#6b7280;"
            cells.append(f'<td style="{style}">{html.escape(r[c])}</td>')
        out.append("<tr>" + "".join(cells) + "</tr>")
    return "".join(out) + "</table>"


def html_menu(meals):
    """A `menu-table` day as an HTML table: one line per food, name on the left,
    grams, kcal, fat, carbs, protein on the right; a part of the name in
    parentheses is shown smaller and grey. Fits IMAGE_WIDTH."""
    keys = ("g", "k", "f", "c", "p")
    num = "padding:4px 0 4px 8px;text-align:right;white-space:nowrap;width:1%;"
    td = "border-bottom:1px solid #eceef1;vertical-align:top;"

    def name(n):
        m = re.match(r"^(.*?)\s*(\(.*\))\s*$", n)
        if not m:
            return html.escape(n)
        return (html.escape(m.group(1)) + ' <span style="color:#8a9099;font-size:12px">'
                + html.escape(m.group(2)) + "</span>")

    fib = any(i.get("fb") is not None for m in meals for i in m["items"])
    ncol = 7 if fib else 6

    def cell(v, k):
        if k == "fb":
            return fmt_fiber(v)
        return "" if v is None else round(v)

    cols = keys + (("fb",) if fib else ())

    def nums(vals, bold=False):
        w = "font-weight:700;" if bold else ""
        return "".join(f'<td style="{td}{num}{w}">{cell(v, k)}</td>' for v, k in zip(vals, cols))

    def sums(items):
        return [sum(i.get(k) or 0 for i in items) for k in cols]

    out = [f'<table cellpadding="0" cellspacing="0" style="border-collapse:collapse;width:100%;'
           f'max-width:560px;font-family:{FONT};font-size:14px;line-height:1.3;color:#1f2328">'
           '<tr>' + '<td style="padding:0 0 6px"></td>' + "".join(
               f'<td style="padding:0 0 6px 8px;text-align:right;font-size:12px;color:#6b7280">{h}</td>'
               for h in ("g", "K", "F", "C", "P") + (("Fb",) if fib else ())) + "</tr>"]
    for m in meals:
        out.append(f'<tr><td colspan="{ncol}" style="padding:10px 6px 4px;background:#f3f6f4;font-weight:700;'
                   f'color:#2f6f4f;letter-spacing:.3px">{html.escape(m["name"])}</td></tr>')
        group = None
        for i in sorted(m["items"], key=lambda i: bool(i.get("group"))):
            if i.get("group") and i["group"] != group:
                group = i["group"]
                out.append(f'<tr><td colspan="{ncol}" style="padding:6px 6px 2px;font-size:12px;color:#6b7280">'
                           f'{html.escape(group)}</td></tr>')
            pad = "14px" if i.get("group") else "6px"
            out.append(f'<tr><td style="{td}padding:4px 0 4px {pad}">{name(i["n"])}</td>'
                       + nums([i.get(k) for k in cols]) + "</tr>")
        out.append(f'<tr><td style="{td}padding:4px 6px;color:#6b7280">total</td>'
                   + nums(sums(m["items"]), True) + "</tr>")
    every = [i for m in meals for i in m["items"]]
    out.append('<tr><td style="padding:10px 6px 0;font-weight:700;border-top:2px solid #2f6f4f">DAY TOTAL</td>'
               + "".join(f'<td style="padding:10px 0 0 8px;text-align:right;white-space:nowrap;font-weight:700;'
                         f'border-top:2px solid #2f6f4f">{cell(v, k)}</td>'
                         for v, k in zip(sums(every), cols)) + "</tr>")
    return "".join(out) + "</table>"


def html_block(b):
    """A cached block: a `menu-table` day or a `table` block."""
    return html_menu(b["menu"]) if "menu" in b else html_table(b)


# A plain headless build first: the snap chromium cannot read or write
# hidden directories such as ~/.cache, where the images are rendered.
CHROMIUM = (*sorted(glob.glob(os.path.expanduser(
    "~/.cache/ms-playwright/chromium_headless_shell-*/*/headless_shell")), reverse=True),
    "chromium-browser", "chromium", "google-chrome")
IMAGE_WIDTH = 420  # CSS px, a phone screen; rendered at 2x


def chromium(args):
    for exe in CHROMIUM:
        try:
            return subprocess.run([exe, "--headless", "--disable-gpu", "--hide-scrollbars",
                                   "--no-first-run", *args], capture_output=True, text=True, timeout=60)
        except FileNotFoundError:
            continue
    die("no chromium found", 1)


def render_png(inner, png):
    """Screenshot an HTML fragment at phone width (IMAGE_WIDTH, 2x). Two chromium
    passes: the first reports the page height through the DOM, the second takes
    a screenshot of exactly that size. Returns whether the PNG was written."""
    page = png[:-4] + ".html"
    with open(page, "w", encoding="utf-8") as f:
        f.write('<!doctype html><html><head><meta charset="utf-8"></head>'
                '<body style="margin:0;background:#fff">'
                f'<div id="w" style="padding:14px 14px 4px 8px;width:{IMAGE_WIDTH - 22}px;overflow:hidden">'
                + inner + "</div>"
                '<script>document.title="H"+Math.ceil(document.getElementById("w")'
                '.getBoundingClientRect().height)</script></body></html>')
    dom = chromium([f"--window-size={IMAGE_WIDTH},2000", "--dump-dom", f"file://{page}"]).stdout
    h = int(dom.split("<title>H", 1)[1].split("<", 1)[0]) if "<title>H" in dom else 2000
    if os.path.exists(png):
        os.remove(png)
    chromium(["--force-device-scale-factor=2", f"--window-size={IMAGE_WIDTH},{h}",
              f"--screenshot={png}", f"file://{page}"])
    os.remove(page)
    return os.path.exists(png)


def cmd_menu_png(a):
    """Render a `menu-table` day (same stdin JSON) as a PNG at phone width, for
    the day menu note."""
    try:
        meals = json.load(sys.stdin)["meals"]
    except (ValueError, KeyError) as e:
        die(f"bad menu json: {e}")
    out = os.path.abspath(os.path.expanduser(a.out))
    os.makedirs(os.path.dirname(out), exist_ok=True)
    if not render_png(html_menu(meals), out):
        die("screenshot failed", 1)
    print(out)


MEAL_NAMES = ("BREAKFAST", "SNACK", "HOME SNACK", "MAIN MEAL", "EVENING")


def parse_menu_text(text):
    """Read a `menu-table` block back into its meals JSON, or None if the block
    is not one. Continuation lines join the name of the item above; a name
    split with a hyphen is glued back without a space."""
    lines = text.splitlines()
    if not lines or lines[0].split() not in (["g", "K", "F", "C", "P"], ["g", "K", "F", "C", "P", "Fb"]):
        return None
    fib = lines[0].split()[-1] == "Fb"
    meals, item, group = [], None, None
    num = re.compile(r"^(.*?)\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)" + (r"\s+(\d+(?:\.\d)?)" if fib else "()") + "$")
    for line in lines[1:]:
        t = line.strip()
        if not t or t.startswith("---") or t.startswith("total"):
            item = None
            continue
        if t.startswith("==="):
            break
        if t in MEAL_NAMES or (t.isupper() and not any(ch.isdigit() for ch in t)):
            meals.append({"name": t, "items": []})
            item, group = None, None
            continue
        if t.endswith(":") and not any(ch.isdigit() for ch in t):
            group, item = t[:-1], None
            continue
        m = num.match(t)
        if m and meals:
            item = {"n": m.group(1).strip(), **dict(zip("gkfcp", map(int, m.groups()[1:6])))}
            if m.group(7):
                item["fb"] = float(m.group(7))
            if group:
                item["group"] = group
            meals[-1]["items"].append(item)
        elif item:
            item["n"] = item["n"][:-1] + t if item["n"].endswith("-") else item["n"] + " " + t
    return meals if meals and any(m["items"] for m in meals) else None


DATA_HEAD = "## Menu data for Ginarr"
DATA_ITEM = re.compile(r"^\s+- (.+?) \| (\d+) g \| K (\d+) \| F (\d+) \| C (\d+) \| P (\d+)"
                       r"(?: \| Fb (\d+(?:\.\d+)?))?(?: \| (.+))?$")


def menu_data_text(blocks):
    """The data section at the end of a menu note: plain Markdown lists, one
    `### <picture name>` per menu, read by the agent and re-rendered from."""
    out = ["%%", DATA_HEAD, "", "Internal: the pictures above are drawn from here (pantry.py md-pictures).", ""]
    for name, meals in blocks.items():
        out.append(f"### {name}")
        for meal in meals:
            out.append(f"- {meal['name']}")
            for it in meal["items"]:
                fb = f" | Fb {fmt_fiber(it['fb'])}" if it.get("fb") is not None else ""
                tail = f" | {it['group']}" if it.get("group") else ""
                out.append(f"  - {it['n']} | {it['g']} g | K {it['k']} | F {it['f']} | C {it['c']} | P {it['p']}{fb}{tail}")
        out.append("")
    out.append("%%")
    return "\n".join(out) + "\n"


def parse_menu_data(section):
    blocks, meals = {}, None
    for line in section.splitlines():
        if line.startswith("### "):
            meals = blocks.setdefault(line[4:].strip(), [])
        elif meals is not None and line.startswith("- "):
            meals.append({"name": line[2:].strip(), "items": []})
        elif meals and (m := DATA_ITEM.match(line)):
            it = {"n": m.group(1).strip(), **dict(zip("gkfcp", map(int, m.groups()[1:6])))}
            if m.group(7):
                it["fb"] = float(m.group(7))
            if m.group(8):
                it["group"] = m.group(8).strip()
            meals[-1]["items"].append(it)
    return blocks


def cmd_md_pictures(a):
    """Swap every menu-table block in a vault note for a picture: the PNG goes
    to _img/ next to the note and the embed takes the block's place. The numbers
    move to one data section at the very end of the note, as plain Markdown
    lists inside %% %% (hidden tables between the pictures get in the way, and
    the numbers are for the agent, so no table formatting). Idempotent: on a rerun every embed is re-rendered from
    its list, so a patch edits the list and reruns. A plain fence (a fresh
    write) or an old embed with a hidden fence below it is converted. One menu
    in the note: "<note>.png"; several: "<note> <DD.MM of the heading above>.png",
    so an archived week keeps its own pictures."""
    path = os.path.abspath(os.path.expanduser(a.file))
    text = open(path, encoding="utf-8").read()
    stem = os.path.splitext(os.path.basename(path))[0]
    img_dir = os.path.join(os.path.dirname(path), "_img")
    blocks = {}
    dm = re.search(r"\n*%%\n" + re.escape(DATA_HEAD) + r"\n(.*?)\n%%\s*$", text, re.S)
    if dm:
        blocks = parse_menu_data(dm.group(1))
        text = text[:dm.start()].rstrip("\n") + "\n"
    pat = re.compile(r"(?:!\[\[[^\]\n]+\.png\]\]\n)?(?:%%\n)?```\n(.*?)\n```(?:\n%%)?", re.S)
    found = [m for m in pat.finditer(text) if parse_menu_text(m.group(1))]
    out, last = [], 0
    multi = len(found) > 1 or any(k != stem for k in blocks)
    for n, m in enumerate(found):
        name = stem
        if multi:
            heads = re.findall(r"^#+ .*?(\d{1,2}\.\d{1,2})", text[:m.start()], re.M)
            name = f"{stem} {heads[-1] if heads else n + 1}"
        blocks[name] = parse_menu_text(m.group(1))
        out += [text[last:m.start()], f"![[{name}.png]]"]
        last = m.end()
    out.append(text[last:])
    body = "".join(out).rstrip("\n") + "\n"
    used = [e for e in re.findall(r"!\[\[([^\]\n]+)\.png\]\]", body) if e in blocks]
    os.makedirs(img_dir, exist_ok=True)
    for name in used:
        png = os.path.join(img_dir, f"{name}.png")
        if not render_png(html_menu(blocks[name]), png):
            die(f"screenshot failed: {png}", 1)
    if used:
        body += "\n" + menu_data_text({k: blocks[k] for k in dict.fromkeys(used)})
        with open(path, "w", encoding="utf-8") as f:
            f.write(body)
    print(len(used))


def cmd_tg_images(a):
    """Telegram cannot show HTML tables, so each table fence becomes a PNG of
    the same HTML the email uses (see render_png). Fences without a cached source and the plain text go to
    caption.txt, which stays under Telegram's 1024-character caption limit."""
    text = open(a.file, encoding="utf-8").read().strip()
    os.makedirs(a.dir, exist_ok=True)
    for old in glob.glob(os.path.join(a.dir, "*.png")):
        os.remove(old)
    tables = cached_tables()
    caption, n_img = [], 0
    for n, part in enumerate(text.split("```")):
        block = part.strip("\n")
        if not (n % 2 and block in tables):
            if block.strip():
                caption.append(block.strip())
            continue
        n_img += 1
        png = os.path.join(os.path.abspath(a.dir), f"{n_img}.png")
        if not render_png("".join(html_block(b) for b in tables[block]), png):
            die(f"screenshot {n_img} failed", 1)
    cap = "\n\n".join(caption)
    if len(cap) > 1024:
        cap = cap[:1020].rsplit("\n", 1)[0] + "\n..."
    with open(os.path.join(a.dir, "caption.txt"), "w", encoding="utf-8") as f:
        f.write(cap)
    print(n_img)


def cmd_email(a):
    """Send a message file to the owner by SMTP (owner to himself): first line is the subject.
    A ``` fenced block rendered by `table` goes out as HTML tables drawn from
    its cached source; any other fence stays monospace <pre>. A plain-text
    part with the Telegram layout rides along."""
    text = open(a.file, encoding="utf-8").read().strip()
    if not text:
        die("empty message")
    subject, _, rest = text.partition("\n")
    tables = cached_tables()
    body = [f'<div style="font-family:{FONT};font-size:20px;font-weight:700;margin:0 0 16px;'
            f'color:#1f2328">{html.escape(subject.strip())}</div>']
    for n, part in enumerate(rest.split("```")):
        if n % 2:
            block = part.strip("\n")
            if block in tables:
                body += [html_block(b) for b in tables[block]]
            else:
                body.append('<pre style="font-family:Menlo,Consolas,monospace;font-size:14px;'
                            f'line-height:1.35;margin:8px 0">{html.escape(block)}</pre>')
        elif part.strip():
            body.append(f'<p style="font-family:{FONT};font-size:15px;line-height:1.5;color:#1f2328;'
                        'margin:0 0 16px;max-width:560px">'
                        + html.escape(part.strip("\n")).replace("\n", "<br>") + "</p>")
    msg = MIMEMultipart("alternative")
    msg["Subject"] = subject
    msg["From"] = msg["To"] = OWNER_EMAIL
    msg.attach(MIMEText(text.replace("```\n", "").replace("```", ""), "plain", "utf-8"))
    msg.attach(MIMEText('<html><body style="margin:0;padding:16px;background:#ffffff">'
                        + "".join(body) + "</body></html>", "html", "utf-8"))
    try:
        password = subprocess.run(["pass", "show", f"email/{OWNER_EMAIL}"], capture_output=True,
                                  text=True, check=True).stdout.splitlines()[0].strip()
        with smtplib.SMTP_SSL(SMTP_HOST, 465, timeout=30) as s:
            s.login(OWNER_EMAIL, password)
            s.send_message(msg)
    except (subprocess.CalledProcessError, IndexError, OSError, smtplib.SMTPException) as e:
        die(f"email not sent: {type(e).__name__}: {e}", 1)
    print("sent")


def week_plan_path():
    return os.path.join(main_vault(), "_Dashboard", "Week menu.md")


def cmd_archive_week(a):
    """Copy the week plan to wiki/entities/food/_data/menus/<start date> <plan|fact>.md, never overwriting."""
    src = week_plan_path()
    try:
        text = open(src, encoding="utf-8").read()
    except OSError as e:
        die(f"no week plan: {e}", 1)
    m = re.search(r"^#\s.*?(\d{1,2})\.(\d{1,2})", text, re.M)
    if not m:
        die("week plan has no start date in its H1", 1)
    t = today()
    start = date(t.year, int(m.group(2)), int(m.group(1)))
    if start > t + timedelta(days=7):
        start = start.replace(year=t.year - 1)
    kind = a.kind
    root = os.environ.get("GINARR_VAULT_ROOT")
    if not root:
        die("GINARR_VAULT_ROOT is not set")
    dst = os.path.join(root, "wiki", "entities", "food", "_data", "menus", f"{start.isoformat()} {kind}.md")
    if os.path.exists(dst):
        print(f"exists: {dst}")
        return
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    with open(dst, "w", encoding="utf-8") as f:
        f.write(text)
    print(f"archived: {dst}")


def load_thaw():
    path = os.path.join(state_dir(), "thaw.json")
    if not os.path.exists(path):
        return {}
    with open(path) as f:
        return json.load(f)


def plan_thaw(d):
    """The `Thaw:` line of day d in the week plan, or None."""
    try:
        lines = open(week_plan_path(), encoding="utf-8").read().splitlines()
    except OSError:
        return None
    in_day = False
    for line in lines:
        m = re.match(r"^##\s+\S+\s+(\d{1,2})\.(\d{1,2})\b", line)
        if m:
            in_day = (int(m.group(1)), int(m.group(2))) == (d.day, d.month)
        elif line.startswith("## "):
            in_day = False
        elif in_day:
            m = re.match(r"^-\s*\*\*Thaw:\*\*\s*(.+)$", line, re.I)
            if m:
                return m.group(1).strip()
    return None


def cmd_thaw(a):
    d = date.fromisoformat(a.date) if a.date else today()
    rec = load_thaw().get(d.isoformat(), {})
    if rec.get("done"):
        return
    print(rec.get("left") or plan_thaw(d) or "")


def cmd_thaw_done(a):
    data = load_thaw()
    keep = (today() - timedelta(days=30)).isoformat()
    data = {k: v for k, v in data.items() if k >= keep}
    rec = {"at": datetime.now(TZ).isoformat(timespec="seconds")}
    if a.left:
        rec["left"] = a.left.strip()
    else:
        rec["done"] = True
    data[today().isoformat()] = rec
    path = os.path.join(state_dir(), "thaw.json")
    with open(path + ".tmp", "w") as f:
        json.dump(data, f, ensure_ascii=False, indent=1, sort_keys=True)
    os.replace(path + ".tmp", path)
    print(json.dumps(rec, ensure_ascii=False))


# Week-plan row labels, in day order; also the meals a pin can name.
PLAN_LABELS = ["breakfast", "snack", "home snack", "lunch", "dinner", "cook", "thaw"]


def pins_path():
    return os.path.join(state_dir(), "pins.json")


def load_pins():
    try:
        with open(pins_path()) as f:
            return json.load(f)
    except (OSError, ValueError):
        return {}


def save_pins(data):
    path = pins_path()
    with open(path + ".tmp", "w") as f:
        json.dump(data, f, ensure_ascii=False, indent=1, sort_keys=True)
    os.replace(path + ".tmp", path)


def cmd_pin(a):
    """Record an owner decision about a future day's meal, made in a session.
    Cron runs must keep a pinned meal exactly as given."""
    d = date.fromisoformat(a.date)
    data = load_pins()
    keep = today().isoformat()
    data = {k: v for k, v in data.items() if k >= keep}
    day = [p for p in data.get(d.isoformat(), []) if p["meal"] != a.meal]
    if a.text:
        day.append({"meal": a.meal, "text": a.text.strip(),
                    "at": datetime.now(TZ).isoformat(timespec="seconds")})
    if day:
        data[d.isoformat()] = day
    else:
        data.pop(d.isoformat(), None)
    save_pins(data)
    print(json.dumps({d.isoformat(): day}, ensure_ascii=False))


def cmd_pins(_):
    keep = today().isoformat()
    data = {k: v for k, v in load_pins().items() if k >= keep}
    print(json.dumps(data, ensure_ascii=False, indent=1, sort_keys=True))


def buy_list_path():
    return os.path.expanduser(os.environ.get("SHOPPING_FILE")
                              or os.path.join(main_vault(), "_Lists", "Shopping.md"))


BUY_LINE = re.compile(r"^(\s*)- \[([ xX])\]\s+(.+?)\s*$")


def shops_path():
    return os.path.join(os.path.dirname(buy_list_path()), "Shops.md")


ANYWHERE = "Anywhere"
# Unmatched items go here (a bottom "Anywhere" section gets scrolled past and
# forgotten); ANYWHERE is only the fallback when the directory has no such shop.
DEFAULT_SHOP = "Supermarket"


def load_shops():
    """The owner's shop directory: [(shop, [item name stems])] in file order; [] without the file."""
    try:
        text = open(shops_path(), encoding="utf-8").read()
    except FileNotFoundError:
        return []
    shops = []
    for line in text.splitlines():
        if line.startswith("## "):
            shops.append((line[3:].strip(), []))
        elif shops and line.startswith("- "):
            shops[-1][1].append(buy_key(line[2:]).split())
    return [s for s in shops if s[1]]


def _same_word(a, b):
    """Words match when equal or one starts the other with at least 4 letters in common
    ("tomato" / "tomatoes"), so plural and singular land in the same shop."""
    return a == b or (min(len(a), len(b)) >= 4 and (a.startswith(b) or b.startswith(a)))


def shop_of(key, shops):
    """Shop whose directory entry matches the longest run of words in the item name."""
    words, best, best_len = key.split(), None, 0
    for shop, entries in shops:
        for e in entries:
            n = len(e)
            if n <= best_len:
                continue
            if any(all(_same_word(words[i + j], e[j]) for j in range(n))
                   for i in range(len(words) - n + 1)):
                best, best_len = shop, n
    return best


def group_by_shop(lines, shops):
    """Rewrite the list as one `## <shop>` section per shop in directory order, open lines
    before ticked ones, unmatched items under "Supermarket" ("Anywhere" only when the directory
    has no such shop). Lines are only moved, never dropped."""
    if not shops:
        return lines
    first = next((i for i, l in enumerate(lines) if BUY_LINE.match(l) or l.startswith("## ")), len(lines))
    head = lines[:first]
    while head and not head[-1].strip():
        head.pop()
    tasks, other = [], []
    for l in lines[first:]:
        m = BUY_LINE.match(l)
        if m:
            tasks.append((m, l))
        elif l.strip() and not l.startswith("## "):  # shop headings are ours, rebuilt below
            other.append(l)
    default = DEFAULT_SHOP if any(s == DEFAULT_SHOP for s, _ in shops) else ANYWHERE
    groups = defaultdict(list)
    for m, l in tasks:
        groups[shop_of(buy_key(m.group(3)), shops) or default].append((m.group(2) != " ", l))
    out = head + ([""] + other if other else [])
    for shop in [s for s, _ in shops] + [ANYWHERE]:
        if groups.get(shop):
            out += ["", f"## {shop}", ""] + [l for _, l in sorted(groups[shop], key=lambda x: x[0])]
    return out


def buy_key(text):
    """Product name without quantity or comment: text before the first comma or parenthesis."""
    head = re.split(r"[,(]", text, maxsplit=1)[0]
    return re.sub(r"\s+", " ", head.strip().lower())


def cmd_buy(a):
    """Merge pantry items into Shopping.md, the owner's one shopping list.

    add:  an item whose product name (text before the first comma) is exactly a
          name already on the list has that line replaced by the new text, quantity
          included, and unticked; any other name is appended at the end. No fuzzy
          matching: "sour cream 15%" and "sour cream Acme 15%" are told apart by the
          assistant, who reads the list first and either reuses the existing name or
          uses replace.
    replace OLD NEW: the line whose product name is exactly OLD gets the text NEW,
          unticked (the assistant decided both name the same product).
    tick: the unticked line with exactly this product name is ticked.
    group: only regroup.
    After every call the list is regrouped by shop from Shops.md.
    Nothing is ever removed: the owner deletes lines himself."""
    path = buy_list_path()
    try:
        lines = open(path, encoding="utf-8").read().splitlines()
    except FileNotFoundError:
        lines = ["---", "title: Shopping", "---", "# Shopping", ""]

    def find(k):
        """Line with exactly this product name. An open line wins over a ticked one."""
        best = None
        for i, line in enumerate(lines):
            m = BUY_LINE.match(line)
            if not m:
                continue
            if buy_key(m.group(3)) == k:
                if m.group(2) == " ":
                    return i
                best = i if best is None else best
        return best

    report = []
    if a.action == "replace":
        if len(a.items) != 2:
            sys.exit("buy replace takes exactly two arguments: OLD NEW")
        old, new = (x.strip() for x in a.items)
        i = find(buy_key(old))
        if i is None:
            sys.exit(f"no line named: {old}")
        lines[i] = f"{BUY_LINE.match(lines[i]).group(1)}- [ ] {new}"
        report.append(f"replaced: {old} -> {new}")
        a.items = [new]
    for item in (x.strip() for x in (a.items if a.action != "replace" else [])):
        if not item:
            continue
        i = find(buy_key(item))
        m = BUY_LINE.match(lines[i]) if i is not None else None
        if a.action == "add":
            if m:
                lines[i] = f"{m.group(1)}- [ ] {item}"
                report.append(f"{'updated' if m.group(2) == ' ' else 'reopened'}: {item}")
            else:
                while lines and not lines[-1].strip():
                    lines.pop()
                if not any(BUY_LINE.match(l) for l in lines):
                    lines.append("")
                lines.append(f"- [ ] {item}")
                report.append(f"added: {item}")
        elif a.action == "group":
            continue
        elif m and m.group(2) == " ":
            lines[i] = f"{m.group(1)}- [x] {m.group(3)}"
            report.append(f"ticked: {m.group(3)}")
        else:
            report.append(f"no open line: {item}")
    shops = load_shops()
    if a.action in ("add", "replace") and shops:
        # Never guess a shop (non-food items would land under Supermarket by default);
        # each "no shop:" line is a question for the owner.
        report += [f"no shop: {x.strip()}" for x in a.items
                   if x.strip() and not shop_of(buy_key(x), shops)]
    lines = group_by_shop(lines, shops)
    tmp = path + ".tmp"
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(tmp, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")
    os.replace(tmp, path)
    print("\n".join(report))


def cmd_shop_check(a):
    """Print the item names that no shop in Shops.md claims, one per line (the agent then
    offers to bind new receipt items to their shop)."""
    shops = load_shops()
    for item in (x.strip() for x in a.items):
        if item and not shop_of(buy_key(item), shops):
            print(item)


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("pending").set_defaults(fn=cmd_pending)
    sub.add_parser("apply").set_defaults(fn=cmd_apply)
    sub.add_parser("show").set_defaults(fn=cmd_show)
    r = sub.add_parser("rhythm")
    r.add_argument("--days", type=int, default=90)
    r.set_defaults(fn=cmd_rhythm)
    g = sub.add_parser("grocery-total")
    g.add_argument("--date", required=True)
    g.set_defaults(fn=cmd_grocery_total)
    sub.add_parser("menu-table").set_defaults(fn=cmd_menu_table)
    mdp = sub.add_parser("md-pictures")
    mdp.add_argument("file")
    mdp.set_defaults(fn=cmd_md_pictures)
    mp = sub.add_parser("menu-png")
    mp.add_argument("out")
    mp.set_defaults(fn=cmd_menu_png)
    t = sub.add_parser("tg-html")
    t.add_argument("file")
    t.set_defaults(fn=cmd_tg_html)
    sub.add_parser("table").set_defaults(fn=cmd_table)
    e = sub.add_parser("email")
    e.add_argument("file")
    e.set_defaults(fn=cmd_email)
    i = sub.add_parser("tg-images")
    i.add_argument("file")
    i.add_argument("dir")
    i.set_defaults(fn=cmd_tg_images)
    th = sub.add_parser("thaw")
    th.add_argument("--date")
    th.set_defaults(fn=cmd_thaw)
    td = sub.add_parser("thaw-done")
    td.add_argument("--left")
    td.set_defaults(fn=cmd_thaw_done)
    aw = sub.add_parser("archive-week")
    aw.add_argument("kind", choices=["plan", "fact"])
    aw.set_defaults(fn=cmd_archive_week)
    b = sub.add_parser("buy")
    b.add_argument("action", choices=["add", "replace", "tick", "group"])
    b.add_argument("items", nargs="*")
    b.set_defaults(fn=cmd_buy)
    pn = sub.add_parser("pin")
    pn.add_argument("date")
    pn.add_argument("meal", choices=PLAN_LABELS)
    pn.add_argument("text", nargs="?", default="")
    pn.set_defaults(fn=cmd_pin)
    sub.add_parser("pins").set_defaults(fn=cmd_pins)
    sc = sub.add_parser("shop-check")
    sc.add_argument("items", nargs="+")
    sc.set_defaults(fn=cmd_shop_check)
    a = ap.parse_args()
    a.fn(a)


if __name__ == "__main__":
    main()
