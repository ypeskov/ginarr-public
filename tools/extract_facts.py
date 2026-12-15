#!/usr/bin/env python3
"""Move an entity page's `## Facts` log into a companion facts file.

An entity page `wiki/entities/<topic>/<slug>.md` keeps its capsule and
current-state sections; the date-anchored fact log moves to
`wiki/entities/<topic>/<slug>/<slug>_facts.md` and the page's `## Facts`
section is replaced with a one-line pointer. Writers (`capture`,
`ingest-and-weave`, `review-pending`) append to the facts file once it
exists. See docs/tools/extract_facts.md for the convention.

Candidates are entity pages whose `## Facts` section is at least
--threshold bytes (default 5120) and that have no facts file yet.
`--slug` forces specific pages regardless of size. Dry-run by default.
"""

import argparse
import json
import os
import re
import sys
from datetime import datetime, timezone
from pathlib import Path


SKIP_NAMES = {"index.md", "_about.md", "_owner.md"}
FM_RE = re.compile(r"^---\n(.*?)\n---\n", re.DOTALL)
H2_RE = re.compile(r"^## ", re.MULTILINE)


def parse_frontmatter(text: str) -> dict:
    m = FM_RE.match(text)
    if not m:
        return {}
    fm: dict = {}
    for line in m.group(1).splitlines():
        if ":" not in line or line.startswith((" ", "\t", "#")):
            continue
        key, _, val = line.partition(":")
        fm[key.strip()] = val.strip()
    return fm


def facts_span(text: str) -> tuple[int, int] | None:
    """Return (start, end) of the `## Facts` section, heading included."""
    m = re.search(r"^## Facts[ \t]*$", text, re.MULTILINE)
    if not m:
        return None
    nxt = H2_RE.search(text, m.end())
    return m.start(), (nxt.start() if nxt else len(text))


def facts_path(page: Path) -> Path:
    return page.parent / page.stem / f"{page.stem}_facts.md"


def entity_pages(entities: Path) -> list[Path]:
    pages = []
    for topic in sorted(p for p in entities.iterdir() if p.is_dir()):
        if topic.name.startswith("_"):
            continue
        for page in sorted(topic.glob("*.md")):
            if page.name not in SKIP_NAMES:
                pages.append(page)
    return pages


def build_facts_file(page: Path, fm: dict, body: str, today: str) -> str:
    name = fm.get("name") or page.stem
    updated = fm.get("updated") or today
    return (
        "---\n"
        f"name: {name} (facts)\n"
        "type: facts\n"
        f"entity: {page.stem}\n"
        f"created: {today}\n"
        f"updated: {updated}\n"
        "---\n\n"
        f"# {name}: facts\n\n"
        f"Date-anchored fact log for [[{page.stem}]]. Not auto-loaded; "
        "read on demand. `capture` and `ingest-and-weave` append here.\n\n"
        "## Facts\n\n"
        f"{body.strip()}\n"
    )


def pointer(slug: str, today: str) -> str:
    return (
        "## Facts\n\n"
        f"Fact log: [[{slug}_facts]] (moved out {today}; "
        "new facts are appended there).\n\n"
    )


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--vault-root", default=os.environ.get("GINARR_VAULT_ROOT"))
    ap.add_argument("--threshold", type=int, default=5120,
                    help="minimum `## Facts` size in bytes (default 5120)")
    ap.add_argument("--slug", action="append", default=[],
                    help="force this slug regardless of size (repeatable)")
    ap.add_argument("--apply", action="store_true", help="write changes")
    ap.add_argument("--json", action="store_true", help="JSON output")
    args = ap.parse_args()

    if not args.vault_root:
        print("GINARR_VAULT_ROOT is not set and --vault-root not given", file=sys.stderr)
        return 2
    entities = Path(args.vault_root).expanduser() / "wiki" / "entities"
    if not entities.is_dir():
        print(f"not a directory: {entities}", file=sys.stderr)
        return 2

    today = datetime.now(timezone.utc).strftime("%Y-%m-%d")
    forced = set(args.slug)
    results = []
    for page in entity_pages(entities):
        if forced and page.stem not in forced:
            continue
        text = page.read_text(encoding="utf-8")
        span = facts_span(text)
        if not span:
            continue
        section = text[span[0]:span[1]]
        body = section.split("\n", 1)[1] if "\n" in section else ""
        size = len(body.encode("utf-8"))
        target = facts_path(page)
        rel = str(page.relative_to(entities))
        if target.exists():
            results.append({"page": rel, "bytes": size, "action": "skip: facts file exists"})
            continue
        if page.stem not in forced and size < args.threshold:
            continue
        if not re.search(r"^- ", body, re.MULTILINE):
            results.append({"page": rel, "bytes": size, "action": "skip: section is not a bullet log"})
            continue
        results.append({"page": rel, "bytes": size, "action": "extract",
                        "target": str(target.relative_to(entities))})
        if args.apply:
            fm = parse_frontmatter(text)
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(build_facts_file(page, fm, body, today), encoding="utf-8")
            new = text[:span[0]] + pointer(page.stem, today) + text[span[1]:]
            page.write_text(new.rstrip("\n") + "\n", encoding="utf-8")

    if args.json:
        print(json.dumps(results, ensure_ascii=False, indent=2))
    else:
        mode = "APPLIED" if args.apply else "DRY-RUN"
        for r in results:
            print(f"{r['action']:<34} {r['bytes']:>8} B  {r['page']}")
        n = sum(r["action"] == "extract" for r in results)
        print(f"{mode}: {n} page(s) to extract, threshold {args.threshold} B")
    return 0


if __name__ == "__main__":
    sys.exit(main())
