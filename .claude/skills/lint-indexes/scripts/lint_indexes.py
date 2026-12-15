#!/usr/bin/env python3
"""lint-indexes: keep every folder's index.md in sync with the on-disk listing.

Listing skeleton is regenerated from disk; per-entry descriptions already
present in index.md are preserved verbatim. New entries get a description
derived from H1 -> frontmatter description: -> (left for LLM; reported).

Known parser traps (all handled here; do not rewrite the parser from the SKILL.md spec):
  1. parentheses inside angle-bracket link targets
  2. " — " inside the link target itself
  3. angle-bracket a target only when it contains space ( ) < >
  4. subdir display names carry a trailing slash
  5. Auto-Wiki/ excluded from the parent listing (not just the walk) when root is outside it
"""
import argparse
import locale
import os
import re
import sys

locale.setlocale(locale.LC_COLLATE, "en_US.UTF-8")

SKIP_DIRS = {".git", ".obsidian", "node_modules", "__pycache__", ".venv", "dist", "build",
             "_tools", "_attachments", "attachments"}
SKIP_FILES = {"_pending.md", "index.md"}

BULLET_RE = re.compile(
    r"^-\s*\[(?P<name>.+?)\]\((?:<(?P<t1>[^>]*)>|(?P<t2>[^)\s]*))\)"
    r"(?:\s+—\s*(?P<desc>.*?))?\s*$"
)
NEEDS_ANGLE = re.compile(r"[ ()<>]")


def link_target(t):
    return f"<{t}>" if NEEDS_ANGLE.search(t) else t


def parse_index(path):
    """Return dict display_name -> description (may be '') for existing bullets."""
    out = {}
    if not os.path.isfile(path):
        return None
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.rstrip("\n")
            if not line.startswith("- ["):
                continue
            m = BULLET_RE.match(line)
            if not m:
                print(f"  ! unparsed bullet in {path}: {line}", file=sys.stderr)
                continue
            out[m.group("name")] = (m.group("desc") or "").strip()
    return out


def derive_file_desc(path):
    try:
        with open(path, encoding="utf-8", errors="strict") as f:
            lines = [f.readline() for _ in range(60)]
    except (UnicodeDecodeError, OSError):
        return None
    base = os.path.splitext(os.path.basename(path))[0]
    for ln in lines[:30]:
        if ln.startswith("# "):
            h1 = ln[2:].strip()
            if h1 and h1 != base and h1 != os.path.basename(path):
                return h1
            break
    if lines and lines[0].strip() == "---":
        for ln in lines[1:]:
            if ln.strip() == "---":
                break
            m = re.match(r"^description:\s*(.+?)\s*$", ln)
            if m:
                v = m.group(1).strip().strip('"').strip("'")
                if v:
                    return v
    return None


def derive_dir_desc(path):
    base = os.path.basename(path)
    about = os.path.join(path, "_about.md")
    if os.path.isfile(about):
        with open(about, encoding="utf-8", errors="replace") as f:
            for ln in f:
                s = ln.strip()
                if not s:
                    continue
                if s.startswith("# "):
                    h = s[2:].strip()
                    if h and h != base:
                        return h
                    continue
                if not s.startswith("#"):
                    return s
    idx = os.path.join(path, "index.md")
    if os.path.isfile(idx):
        with open(idx, encoding="utf-8", errors="replace") as f:
            for ln in f:
                s = ln.strip()
                if s.startswith("## "):
                    break
                if s and not s.startswith("#") and not s.startswith("- "):
                    return s
    return None


def render(basename, files, subdirs):
    out = [f"# {basename}", ""]
    if files:
        out.append("## Files")
        out.append("")
        for name, desc in files:
            b = f"- [{name}]({link_target(name)})"
            out.append(b + (f" — {desc}" if desc else ""))
        out.append("")
    if subdirs:
        out.append("## Subdirectories")
        out.append("")
        for name, desc in subdirs:
            b = f"- [{name}/]({link_target(name + '/index.md')})"
            out.append(b + (f" — {desc}" if desc else ""))
        out.append("")
    if not files and not subdirs:
        return f"# {basename}\n"
    return "\n".join(out[:-1]) + "\n"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("root", nargs="?", default=os.environ.get("GINARR_VAULT_ROOT"))
    ap.add_argument("--apply", action="store_true")
    ap.add_argument("--cron", action="store_true")
    a = ap.parse_args()
    root = os.path.realpath(a.root)
    vault = os.path.realpath(os.environ.get("GINARR_VAULT_ROOT", os.path.expanduser("~/vault/Auto-Wiki")))
    outside = not (root == vault or root.startswith(vault + os.sep))
    skip_autowiki = outside

    created = rewritten = unchanged = need_llm = derived = 0
    key = locale.strxfrm

    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = [d for d in dirnames if d not in SKIP_DIRS
                       and not (skip_autowiki and d == "Auto-Wiki" and os.path.realpath(os.path.join(dirpath, d)) == vault)]
        dirnames.sort(key=lambda d: key(d.lower()))
        rel = os.path.relpath(dirpath, root)
        rel = "" if rel == "." else rel + "/"
        idx_path = os.path.join(dirpath, "index.md")
        prev = parse_index(idx_path)
        prev_map = prev or {}

        file_names = sorted((f for f in filenames if f not in SKIP_FILES), key=lambda s: key(s.lower()))
        sub_names = sorted(dirnames, key=lambda s: key(s.lower()))

        new_here = 0
        files = []
        for f in file_names:
            if f in prev_map:
                files.append((f, prev_map[f]))
            else:
                d = derive_file_desc(os.path.join(dirpath, f))
                new_here += 1
                if d:
                    derived += 1
                else:
                    need_llm += 1
                    print(f"  ? no auto description: {rel}{f}", file=sys.stderr)
                files.append((f, d or ""))
        subs = []
        for s in sub_names:
            k = s + "/"
            if k in prev_map:
                subs.append((s, prev_map[k]))
            else:
                d = derive_dir_desc(os.path.join(dirpath, s))
                new_here += 1
                if d:
                    derived += 1
                else:
                    need_llm += 1
                    print(f"  ? no auto description: {rel}{s}/", file=sys.stderr)
                subs.append((s, d or ""))

        fresh = render(os.path.basename(dirpath), files, subs)
        old = open(idx_path, encoding="utf-8").read() if prev is not None else None
        n = len(files) + len(subs)
        if old == fresh:
            unchanged += 1
            continue
        if old is None:
            created += 1
            print(f"{rel or './'}\n  + create index.md ({n} entries, {sum(1 for _, d in files + subs if d)} with descriptions)")
        else:
            rewritten += 1
            print(f"{rel or './'}\n  ~ rewrite index.md: {n} entries (was {len(prev_map)}); {new_here} new entries derived")
        if a.apply:
            with open(idx_path, "w", encoding="utf-8") as fh:
                fh.write(fresh)

    verb = ("created", "rewrote") if a.apply else ("would create", "rewrite")
    print(f"{verb[0]} {created} indexes, {verb[1]} {rewritten} indexes across {created + rewritten} directories; "
          f"derived {derived} new descriptions; {need_llm} entries need LLM derivation; {unchanged} unchanged")


if __name__ == "__main__":
    main()
