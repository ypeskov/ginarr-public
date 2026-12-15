#!/usr/bin/env python3
"""Pack an Agent Skill folder into a zip ready for upload to claude.ai.

The archive contains the skill folder itself at its root (`<name>/SKILL.md`,
`<name>/scripts/...`), which is the layout the claude.ai skill upload expects.
Caches and editor junk are skipped. A gitignored `api_key` file in the skill
folder is included, so a key-bearing skill is uploaded with its key while the
repo copy keeps only a placeholder.
"""

import argparse
import re
import sys
import zipfile
from pathlib import Path

SKIP_DIRS = {"__pycache__", ".git", ".pytest_cache"}
SKIP_FILES = {".DS_Store"}
SKIP_SUFFIXES = {".pyc", ".pyo", ".swp"}


def check_skill(folder: Path) -> str | None:
    skill_md = folder / "SKILL.md"
    if not skill_md.is_file():
        sys.exit(f"error: {skill_md} not found")
    text = skill_md.read_text(encoding="utf-8")
    m = re.match(r"^---\n(.*?)\n---\n", text, re.DOTALL)
    if not m:
        sys.exit(f"error: {skill_md} has no frontmatter")
    name = re.search(r"^name:\s*(\S+)\s*$", m.group(1), re.MULTILINE)
    if not name:
        sys.exit(f"error: {skill_md} frontmatter has no name")
    value = name.group(1).strip("\"'")
    if value != folder.name:
        sys.exit(f"error: frontmatter name '{value}' != folder '{folder.name}'")
    if not re.search(r"^description:", m.group(1), re.MULTILINE):
        sys.exit(f"error: {skill_md} frontmatter has no description")
    version = re.search(r"^\s+version:\s*(\S+)\s*$", m.group(1), re.MULTILINE)
    return version.group(1).strip("\"'") if version else None


def iter_files(folder: Path):
    for path in sorted(folder.rglob("*")):
        rel = path.relative_to(folder)
        if any(part in SKIP_DIRS for part in rel.parts):
            continue
        if not path.is_file() or path.name in SKIP_FILES or path.suffix in SKIP_SUFFIXES:
            continue
        yield path


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("folder", help="skill folder, e.g. skills/ginarr-browser-remote")
    ap.add_argument("--out", help="output zip path (default: ./<name>.zip)")
    args = ap.parse_args()

    folder = Path(args.folder).resolve()
    if not folder.is_dir():
        sys.exit(f"error: {folder} is not a directory")
    version = check_skill(folder)

    if (folder / "api_key").is_file():
        print("note: including api_key (secret) in the archive", file=sys.stderr)

    suffix = f"-{version}" if version else ""
    out = Path(args.out) if args.out else Path.cwd() / f"{folder.name}{suffix}.zip"
    files = list(iter_files(folder))
    with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as zf:
        for path in files:
            zf.write(path, Path(folder.name) / path.relative_to(folder))
    print(f"{out} ({len(files)} files)")


if __name__ == "__main__":
    main()
