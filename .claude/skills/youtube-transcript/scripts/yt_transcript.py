#!/usr/bin/env python3
"""Download YouTube transcripts via yt-dlp and convert them to plain text.

Uses the owner's own signed-in YouTube session (exported cookies file), Node as
the JS runtime yt-dlp needs for YouTube's player script, and paces batch
requests with random pauses so a long batch does not hammer the service. Stops
the batch as soon as YouTube asks for a sign-in or rate-limits.

Output: one `<id>.txt` per video in --out, plus one JSON line per video on
stdout ({"id", "status", "path", "chars", "track", "title", ...}).

Exit codes: 0 all ok, 1 some videos failed, 2 bad usage / missing deps,
3 batch stopped because YouTube asked for a sign-in or rate-limited (429).
"""

import argparse
import json
import os
import random
import re
import shutil
import subprocess
import sys
import time
from pathlib import Path

COOKIES = Path(os.environ.get("YT_COOKIES", Path.home() / ".config/ginarr/youtube_cookies.txt"))
YTDLP = os.environ.get("YTDLP") or shutil.which("yt-dlp") or str(Path.home() / ".local/bin/yt-dlp")
BATCH_CAP = 15
STOP_MARKERS = (  # sign-in requests and rate limits: stop, do not retry
    "confirm you're not a bot",
    "confirm you’re not a bot",
    "not a bot",
    "page needs to be reloaded",
    "http error 429",
    "too many requests",
)
ID_RE = re.compile(r"(?:v=|youtu\.be/|shorts/|live/|embed/)([A-Za-z0-9_-]{11})")


def video_id(arg):
    if re.fullmatch(r"[A-Za-z0-9_-]{11}", arg):
        return arg
    m = ID_RE.search(arg)
    return m.group(1) if m else None


def pick_track(info, langs, got):
    """Prefer manual subs in the requested languages, then the original-language
    auto track (`*-orig`), then any auto track in the requested languages.
    `got` is the set of languages actually downloaded (yt-dlp strips
    `requested_subtitles` from the info JSON, so it comes from disk)."""
    manual = info.get("subtitles") or {}
    spoken = info.get("language")
    for lang in langs:
        if lang in got and lang in manual:
            return lang, "manual"
    origs = [l for l in got if l.endswith("-orig")]
    if len(origs) == 1:
        return origs[0], "auto-original"
    if origs:
        # A video with a YouTube AI dub has one `*-orig` track per audio track
        # (e.g. `de-orig` plus `en-US-orig`), and `info.language` then reports
        # the dub's language, so it cannot tell which one is the real original.
        # Pick by --lang; the label says the choice was a guess.
        for lang in langs:
            for o in origs:
                if o.split("-")[0] == lang:
                    return o, "auto-original (dubbed video, picked by --lang)"
        return origs[0], "auto (dubbed video, original unclear)"
    for lang in langs:
        if lang in got:
            return lang, "auto" if lang == spoken else "auto-translated"
    for lang in got:
        return lang, "auto"
    return None, None


def json3_to_text(path, timestamps):
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    lines = []
    for ev in data.get("events", []):
        text = "".join(s.get("utf8", "") for s in ev.get("segs") or []).replace("\n", " ").strip()
        if not text:
            continue
        if timestamps:
            sec = int(ev.get("tStartMs", 0) / 1000)
            lines.append(f"[{sec // 60:02d}:{sec % 60:02d}] {text}")
        else:
            lines.append(text)
    if timestamps:
        return "\n".join(lines)
    flat = re.sub(r"\s+", " ", " ".join(lines)).strip()
    # Paragraphs of ~800 chars, split at a sentence end.
    paras, buf = [], ""
    for sentence in re.split(r"(?<=[.!?…])\s+", flat):
        buf = f"{buf} {sentence}".strip()
        if len(buf) >= 800:
            paras.append(buf)
            buf = ""
    if buf:
        paras.append(buf)
    return "\n\n".join(paras)


def fetch(vid, out, langs, timestamps):
    url = f"https://www.youtube.com/watch?v={vid}"
    sub_langs = ",".join(langs + [".*-orig"])
    cmd = [
        YTDLP, "--js-runtimes", "node", "--remote-components", "ejs:github",
        "--cookies", str(COOKIES),
        "--skip-download", "--write-subs", "--write-auto-subs",
        "--sub-langs", sub_langs, "--sub-format", "json3",
        "--write-info-json", "--no-write-playlist-metafiles",
        "--sleep-requests", "1", "--sleep-subtitles", "2",
        "--no-progress", "-o", str(out / "%(id)s"), url,
    ]
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=300)
    log = (proc.stdout + proc.stderr)
    if any(m in log.lower() for m in STOP_MARKERS):
        return {"id": vid, "status": "blocked", "error": last_error(log)}
    info_path = out / f"{vid}.info.json"
    if not info_path.exists():
        return {"id": vid, "status": "error", "error": last_error(log)}
    info = json.loads(info_path.read_text(encoding="utf-8"))
    got = sorted(p.name[len(vid) + 1:-len(".json3")] for p in out.glob(f"{vid}.*.json3"))
    lang, kind = pick_track(info, langs, got)
    result = {
        "id": vid, "title": info.get("title"), "channel": info.get("channel"),
        "upload_date": info.get("upload_date"), "duration": info.get("duration_string"),
    }
    sub_path = out / f"{vid}.{lang}.json3" if lang else None
    if not sub_path or not sub_path.exists():
        cleanup(out, vid)
        return {**result, "status": "no_subtitles", "error": last_error(log) or "video has no subtitles"}
    text = json3_to_text(sub_path, timestamps)
    header = (
        f"# {info.get('title')}\n\n"
        f"- Channel: {info.get('channel')}\n- Uploaded: {info.get('upload_date')}\n"
        f"- Duration: {info.get('duration_string')}\n- URL: {url}\n- Track: {lang} ({kind})\n\n"
    )
    txt_path = out / f"{vid}.txt"
    txt_path.write_text(header + text + "\n", encoding="utf-8")
    cleanup(out, vid)
    return {**result, "status": "ok", "path": str(txt_path), "chars": len(text), "track": f"{lang} ({kind})"}


def cleanup(out, vid):
    for p in out.glob(f"{vid}.*"):
        if p.suffix in (".json3", ".json"):
            p.unlink(missing_ok=True)


def last_error(log):
    errs = [l for l in log.splitlines() if l.startswith("ERROR")]
    return errs[-1][:300] if errs else None


def main():
    ap = argparse.ArgumentParser(description="Download YouTube transcripts as plain text (yt-dlp + owner cookies), pacing batches.")
    ap.add_argument("videos", nargs="+", help="YouTube URLs or 11-char video ids")
    ap.add_argument("--out", default=os.path.join(os.environ.get("TMPDIR", "/tmp"), "yt-transcripts"),
                    help="output directory for <id>.txt (default: $TMPDIR/yt-transcripts)")
    ap.add_argument("--lang", default=os.environ.get("YT_LANG", "en"),
                    help="preferred subtitle languages, comma-separated (default: $YT_LANG or en); the original-language auto track is always fetched too. Each extra language is one more request to YouTube")
    ap.add_argument("--timestamps", action="store_true", help="one line per caption with [mm:ss] instead of paragraphs")
    ap.add_argument("--pause", default="30-90", help="random pause between videos in seconds, MIN-MAX (default: 30-90)")
    ap.add_argument("--force", action="store_true", help=f"allow more than {BATCH_CAP} videos in one run")
    args = ap.parse_args()

    if not Path(YTDLP).exists():
        sys.exit(f"yt-dlp not found (looked at {YTDLP}); install it into ~/.local/bin")
    if not shutil.which("node"):
        sys.exit("node not found; yt-dlp needs it as the JS runtime")
    if not COOKIES.exists():
        sys.exit(f"cookies file missing: {COOKIES}")

    ids, bad = [], []
    for v in args.videos:
        vid = video_id(v)
        (ids if vid else bad).append(vid or v)
    for b in bad:
        print(json.dumps({"input": b, "status": "bad_input"}, ensure_ascii=False))
    ids = list(dict.fromkeys(ids))
    if len(ids) > BATCH_CAP and not args.force:
        print(f"{len(ids)} videos is over the per-run cap of {BATCH_CAP}; split the list or pass --force", file=sys.stderr)
        sys.exit(2)

    lo, hi = (float(x) for x in args.pause.split("-"))
    out = Path(args.out)
    out.mkdir(parents=True, exist_ok=True)
    langs = [l.strip() for l in args.lang.split(",") if l.strip()]

    failed = bool(bad)
    for i, vid in enumerate(ids):
        if i:
            wait = random.uniform(lo, hi)
            print(f"pause {wait:.0f}s before next video", file=sys.stderr, flush=True)
            time.sleep(wait)
        res = fetch(vid, out, langs, args.timestamps)
        print(json.dumps(res, ensure_ascii=False), flush=True)
        if res["status"] == "blocked":
            for rest in ids[i + 1:]:
                print(json.dumps({"id": rest, "status": "skipped"}, ensure_ascii=False))
            sys.exit(3)
        failed |= res["status"] != "ok"
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
