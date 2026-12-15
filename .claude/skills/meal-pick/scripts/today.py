#!/usr/bin/env python3
"""Sum one local day's logged food from the Kkal Tracker diary.

Usage: today.py [--date YYYY-MM-DD] [--file food.json]
Without --file, fetches the diary from the Kkal Tracker API
($KCAL_API_URL, default https://kcal.example.com; key in $KCAL_API_KEY).
--file reads a saved API answer ({"food": [...]}) instead.
The day is local to $OWNER_TZ (default Europe/Berlin); the API stores UTC.
Prints JSON: date, kcal, protein_g, fat_g, carbs_g, last_meal_local, entries.
Exit codes: 0 success, 1 fetch error.
"""
import argparse
import json
import os
import sys
import urllib.error
import urllib.request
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


def parse_utc(ts):
    """Parse '2026-10-06T18:37:23.063169354Z' (nanosecond fraction) as UTC."""
    base, _, frac = ts.rstrip("Z").partition(".")
    dt = datetime.fromisoformat(base + ("." + frac[:6].ljust(6, "0") if frac else ""))
    return dt.replace(tzinfo=ZoneInfo("UTC"))


def fetch(day):
    key = env("KCAL_API_KEY")
    if not key:
        sys.exit("error: KCAL_API_KEY is not set (the Kkal Tracker API key)")
    d = date.fromisoformat(day)
    # The API stores UTC; fetch the day before too so the local day's edges are covered.
    qs = f"?type=food&from={(d - timedelta(days=1)).isoformat()}&to={d.isoformat()}"
    req = urllib.request.Request(KCAL_API + qs, headers={"X-API-Key": key})
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            return json.load(resp).get("food", [])
    except (urllib.error.URLError, ValueError) as e:
        print(f"error: kcal fetch failed: {e}", file=sys.stderr)
        sys.exit(1)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--date", help="local date, default today in $OWNER_TZ")
    ap.add_argument("--file", help="saved API answer instead of a live fetch")
    a = ap.parse_args()
    day = a.date or datetime.now(TZ).date().isoformat()
    food = json.load(open(a.file)).get("food", []) if a.file else fetch(day)
    tot = {"kcal": 0.0, "protein_g": 0.0, "fat_g": 0.0, "carbs_g": 0.0}
    entries, last = [], None
    for e in food:
        ts = e.get("meal_datetime")
        if not ts:
            continue
        local = parse_utc(ts).astimezone(TZ)
        if local.date().isoformat() != day:
            continue
        w = (e.get("weight") or 0) / 100
        tot["kcal"] += e.get("calories") or 0
        tot["protein_g"] += (e.get("proteins") or 0) * w
        tot["fat_g"] += (e.get("fats") or 0) * w
        tot["carbs_g"] += (e.get("carbs") or 0) * w
        entries.append(f'{local:%H:%M} {e.get("food")} {e.get("weight")} g')
        last = max(last, local) if last else local
    out = {"date": day, **{k: round(v) for k, v in tot.items()},
           "last_meal_local": last.strftime("%H:%M") if last else None,
           "entries": sorted(entries)}
    print(json.dumps(out, ensure_ascii=False, indent=1))


if __name__ == "__main__":
    main()
