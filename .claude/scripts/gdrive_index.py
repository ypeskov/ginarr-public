#!/usr/bin/env python3
"""Nightly Google Drive index for the vault.

Lists the whole of My Drive with `rclone lsjson -R` (metadata only, nothing
is downloaded, moved or deleted) and rewrites one generated note,
`<vault>/GDrive Index/Google Drive tree.md`: per folder the file count,
size, years and types. Each folder falls into one of four modes, chosen by
the longest matching path prefix in MODES:

- list      -- stats plus every direct file (name, type, size, date);
- count     -- stats only, plus one level of child folders as counter lines;
- sensitive -- stats only, no file or subfolder names at all;
- default   -- folders not in MODES are treated as `count` and flagged as
               unclassified, so a new top-level folder never leaks names.

The script owns only its output file and never writes any other note in
the folder (its index.md belongs to lint-indexes).

Usage: gdrive_index.py [--remote gdrive:] [--vault ~/vault]
                       [--input lsjson.json] [--dry-run]
"""

import argparse
import collections
import datetime as dt
import json
import os
import re
import subprocess
import sys
import tempfile

OUT_DIR = "GDrive Index"
OUT_NAME = "Google Drive tree.md"

LIST, COUNT, SENSITIVE = "list", "count", "sensitive"

# Longest prefix wins. "" is the My Drive root (its direct files only).
# The folder names below are examples; edit them to match your Drive.
MODES = {
    "": LIST,
    "Manuals": LIST,
    "tmp": LIST,
    "Other": LIST,
    "Personal": LIST,
    # Noise: counters only.
    "Archive": COUNT,
    "Books": COUNT,
    "Films": COUNT,
    "Music": COUNT,
    "services": COUNT,
    "Screenshots": COUNT,
    "Personal/Photos": COUNT,
    "Personal/Archive": COUNT,
    # Sensitive: no names below this point.
    "Personal/Recovery codes": SENSITIVE,
    "Personal/Docs/Passport": SENSITIVE,
    "Personal/Health": SENSITIVE,
}

# A listed folder with more direct files than this shows counters only
# (scan batches, image series): a thousand UID-named files are not an index.
BULK_LIMIT = 100
RECENT_DAYS = 14
RECENT_MAX = 40
# More fresh files than this in one folder collapse into a single line.
RECENT_GROUP = 5
# Refuse to overwrite the note if the listing shrinks below this share of
# the previous run: an rclone hiccup must not wipe the index.
SHRINK_GUARD = 0.5

SHORT_MIME = {
    "application/pdf": "pdf",
    "image/jpeg": "jpeg",
    "image/png": "png",
    "image/heic": "heic",
    "text/plain": "txt",
    "application/dicom": "dicom",
    "application/x-gzip": "gz",
    "application/gzip": "gz",
    "application/zip": "zip",
    "application/x-zip-compressed": "zip",
    "text/x-sql": "sql",
    "application/json": "json",
    "application/octet-stream": "bin",
    "video/quicktime": "mov",
    "video/x-msvideo": "avi",
    "video/mp4": "mp4",
    "video/mpeg": "mpeg",
    "audio/mpeg": "mp3",
    "application/msword": "doc",
    "application/vnd.ms-excel": "xls",
    "application/vnd.openxmlformats-officedocument.wordprocessingml.document": "docx",
    "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": "xlsx",
    "application/vnd.openxmlformats-officedocument.presentationml.presentation": "pptx",
}
GDOC_KIND = {"docx": "Google Doc", "xlsx": "Google Sheet",
             "pptx": "Google Slides", "svg": "Google Drawing"}


def short_type(f):
    mime = f.get("MimeType") or ""
    t = SHORT_MIME.get(mime) or mime.split("/")[-1][:20] or "?"
    if f["Size"] < 0:  # Google-native file, rclone reports the export format
        return GDOC_KIND.get(t, "Google file")
    return t


def display_name(f):
    name = f["Name"]
    if f["Size"] < 0 and "." in name:  # drop rclone's export extension
        name = name.rsplit(".", 1)[0]
    return name


def human(n):
    for unit, k in (("GB", 1 << 30), ("MB", 1 << 20), ("KB", 1 << 10)):
        if n >= k:
            return f"{n / k:.1f} {unit}"
    return f"{n} B"


def mode_of(path):
    best, mode = -1, None
    for prefix, m in MODES.items():
        if prefix == "" and path != "":
            continue
        if path == prefix or (prefix and path.startswith(prefix + "/")):
            if len(prefix) > best:
                best, mode = len(prefix), m
    return mode


class Node:
    def __init__(self, path):
        self.path = path
        self.name = path.rsplit("/", 1)[-1] if path else "My Drive"
        self.children = {}
        self.files = []
        self.agg = None

    def walk(self):
        yield self
        for c in sorted(self.children.values(), key=lambda n: n.name.lower()):
            yield from c.walk()


def build_tree(entries):
    root = Node("")

    def get(path):
        node = root
        acc = ""
        for part in path.split("/") if path else []:
            acc = f"{acc}/{part}" if acc else part
            node = node.children.setdefault(part, Node(acc))
        return node

    for e in entries:
        if e["IsDir"]:
            get(e["Path"])
        else:
            parent = e["Path"].rsplit("/", 1)[0] if "/" in e["Path"] else ""
            get(parent).files.append(e)
    aggregate(root)
    return root


def aggregate(node):
    files = list(node.files)
    for c in node.children.values():
        files.extend(aggregate(c))
    node.agg = files
    return files


def stats(files, direct=None, subdirs=None):
    size = sum(max(f["Size"], 0) for f in files)
    years = collections.Counter(f["ModTime"][:4] for f in files)
    types = collections.Counter(short_type(f) for f in files)
    if not years:
        yr = "—"
    elif len(years) <= 6:
        yr = ", ".join(f"{y} ({n})" for y, n in sorted(years.items()))
    else:
        yr = f"{min(years)}–{max(years)}"
    count = f"{len(files)}"
    if direct is not None and direct != len(files):
        count = f"{len(files)} ({direct} directly in the folder)"
    parts = [f"files: {count}", f"size: {human(size)}", f"years: {yr}"]
    if subdirs:
        parts.insert(1, f"subfolders: {subdirs}")
    tline = ", ".join(f"{t} {n}" for t, n in types.most_common(6))
    return " · ".join(parts), tline


def year_span(files):
    ys = sorted({f["ModTime"][:4] for f in files})
    if not ys:
        return ""
    return ys[0] if ys[0] == ys[-1] else f"{ys[0]}–{ys[-1]}"


def render(root, now):
    out = []
    total = root.agg
    gdocs = sum(1 for f in total if f["Size"] < 0)
    s, t = stats(total)
    out += [
        "---",
        "generated_by: Ginarr/.claude/scripts/gdrive_index.py",
        f"generated: {now:%Y-%m-%dT%H:%MZ}",
        f"files: {len(total)}",
        "---",
        "",
        "# Google Drive tree",
        "",
        f"Generated automatically {now:%Y-%m-%d %H:%M} UTC with `rclone lsjson -R`, "
        "metadata only. The file is rebuilt every night; manual edits will be "
        "overwritten.",
        "",
        f"**My Drive:** {s}. Google-native files (no size): {gdocs}.",
        f"Types: {t}.",
        "",
        "Not included: computer backups, the trash, "
        "\"Shared with me\". Noisy folders show counters only; sensitive ones "
        "hide file and subfolder names.",
        "",
        "## Top level",
        "",
        "| Folder | Mode | Files | Size | Years |",
        "|---|---|---|---|---|",
    ]
    label = {LIST: "list", COUNT: "counters", SENSITIVE: "hidden", None: "new, counters"}
    for c in sorted(root.children.values(), key=lambda n: -sum(max(f["Size"], 0) for f in n.agg)):
        size = sum(max(f["Size"], 0) for f in c.agg)
        out.append(f"| {c.name} | {label[mode_of(c.path)]} | {len(c.agg)} | "
                   f"{human(size)} | {year_span(c.agg)} |")
    out.append("")

    unclassified = [c.name for c in root.children.values() if mode_of(c.path) is None]
    if unclassified:
        out += ["**New folders without a mode** (add them to the script's `MODES`): "
                + ", ".join(sorted(unclassified)) + ".", ""]

    by_path = {n.path: n for n in root.walk()}

    def listed(f):
        parent = f["Path"].rsplit("/", 1)[0] if "/" in f["Path"] else ""
        return (mode_of(parent) == LIST
                and len(by_path[parent].files) <= BULK_LIMIT)

    recent = sorted(
        (f for f in total
         if listed(f)
         and dt.datetime.fromisoformat(f["ModTime"][:19]) >= now.replace(tzinfo=None) - dt.timedelta(days=RECENT_DAYS)),
        key=lambda f: f["ModTime"], reverse=True)
    out += [f"## Fresh in the last {RECENT_DAYS} days", ""]
    if recent:
        groups = collections.OrderedDict()
        for f in recent:
            groups.setdefault(f["Path"].rsplit("/", 1)[0] if "/" in f["Path"] else "/", []).append(f)
        shown = 0
        for folder, fs in groups.items():
            if shown >= RECENT_MAX:
                out.append(f"- …and {len(groups) - list(groups).index(folder)} more folders")
                break
            if len(fs) > RECENT_GROUP:
                out.append(f"- `{folder}`: {len(fs)} files, {fs[-1]['ModTime'][:10]}"
                           f"…{fs[0]['ModTime'][:10]}")
                shown += 1
                continue
            for f in fs:
                out.append(f"- `{folder}` {display_name(f)} ({short_type(f)}, {f['ModTime'][:10]})")
                shown += 1
    else:
        out.append("Nothing new in the listed folders.")
    out += ["", "## Folders", ""]

    for node in root.walk():
        if node is root:
            continue
        mode = mode_of(node.path)
        parent_mode = mode_of(node.path.rsplit("/", 1)[0]) if "/" in node.path else LIST
        # Below a counted or hidden folder nothing gets its own section.
        if parent_mode in (COUNT, SENSITIVE, None) and "/" in node.path:
            continue
        depth = min(node.path.count("/") + 3, 6)
        out.append(f"{'#' * depth} {node.path}")
        if mode == SENSITIVE:
            s, t = stats(node.agg)
            out += [f"- {s}", f"- types: {t}" if t else "- empty",
                    "- sensitive: file and subfolder names hidden", ""]
            continue
        s, t = stats(node.agg, direct=len(node.files), subdirs=len(node.children))
        out.append(f"- {s}")
        if t:
            out.append(f"- types: {t}")
        if mode in (COUNT, None):
            for c in sorted(node.children.values(), key=lambda n: n.name.lower()):
                cs, _ = stats(c.agg)
                out.append(f"  - {c.name}: {cs}")
            out.append("")
            continue
        if len(node.files) > BULK_LIMIT:
            out.append(f"- names not listed: {len(node.files)} files directly in the folder")
        else:
            for f in sorted(node.files, key=lambda f: f["Name"].lower()):
                size = "" if f["Size"] < 0 else f", {human(f['Size'])}"
                out.append(f"  - {display_name(f)} ({short_type(f)}{size}, {f['ModTime'][:10]})")
        out.append("")

    # Root direct files go last under their own heading.
    out.append("## Files in the root")
    for f in sorted(root.files, key=lambda f: f["Name"].lower()):
        size = "" if f["Size"] < 0 else f", {human(f['Size'])}"
        out.append(f"- {display_name(f)} ({short_type(f)}{size}, {f['ModTime'][:10]})")
    out.append("")
    return "\n".join(out)


def strip_volatile(text):
    return re.sub(r"(?m)^(generated: .*|Generated automatically .*)$", "", text)


def previous_count(path):
    try:
        with open(path, encoding="utf-8") as fh:
            head = fh.read(2000)
    except OSError:
        return None
    m = re.search(r"(?m)^files: (\d+)$", head)
    return int(m.group(1)) if m else None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--remote", default=os.environ.get("GDRIVE_REMOTE", "gdrive:"))
    ap.add_argument("--vault", default=os.environ.get(
        "GINARR_MAIN_VAULT", os.path.expanduser("~/vault")))
    ap.add_argument("--input", help="read an existing lsjson dump instead of calling rclone")
    ap.add_argument("--dry-run", action="store_true", help="print the note, write nothing")
    args = ap.parse_args()

    if args.input:
        with open(args.input, encoding="utf-8") as fh:
            entries = json.load(fh)
    else:
        rclone = os.environ.get("RCLONE", "rclone")
        proc = subprocess.run(
            [rclone, "lsjson", "-R", "--fast-list", args.remote],
            capture_output=True, text=True, timeout=1800)
        if proc.returncode != 0:
            sys.exit(f"rclone failed ({proc.returncode}): {proc.stderr.strip()[-500:]}")
        entries = json.loads(proc.stdout)

    now = dt.datetime.now(dt.timezone.utc)
    root = build_tree(entries)
    text = render(root, now)
    if args.dry_run:
        print(text)
        return

    out_dir = os.path.join(args.vault, OUT_DIR)
    out_path = os.path.join(out_dir, OUT_NAME)
    if not os.path.isdir(out_dir):
        sys.exit(f"vault folder missing: {out_dir}")
    prev = previous_count(out_path)
    if prev and len(root.agg) < prev * SHRINK_GUARD:
        sys.exit(f"listing shrank from {prev} to {len(root.agg)} files; not overwriting")
    try:
        with open(out_path, encoding="utf-8") as fh:
            if strip_volatile(fh.read()) == strip_volatile(text):
                print(f"unchanged: {len(root.agg)} files")
                return
    except OSError:
        pass
    fd, tmp = tempfile.mkstemp(dir=out_dir, prefix=".gdrive-index-", suffix=".tmp")
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(text)
    os.chmod(tmp, 0o644)
    os.replace(tmp, out_path)
    print(f"written: {out_path} ({len(root.agg)} files, {len(text.splitlines())} lines)")


if __name__ == "__main__":
    main()
