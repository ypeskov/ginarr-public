# extract_facts.py

Move an entity page's oversized `## Facts` log into a companion facts file and leave a one-line pointer on the page. Dry-run by default.

## Source

[`tools/extract_facts.py`](../../tools/extract_facts.py).

## Why

Entity pages mixed two things: the current state (capsule, brief, open questions) and an ever-growing date-anchored fact log, much of it superseded by later facts. The log made pages heavy to read in Obsidian, pushed Hot entries past the `load-topic` full-read budget, and buried the live state. Moving the log out keeps the page about "what is true now" and makes the history a read-on-demand file.

## Convention

- Facts file: `wiki/entities/<topic>/<slug>/<slug>_facts.md`, inside the entity's companion folder (never auto-loaded by `load-topic`). The `<slug>_facts` basename keeps wikilinks unambiguous across topics.
- Facts file layout: frontmatter (`name: <Name> (facts)`, `type: facts`, `entity: <slug>`, `created`, `updated`), H1, back-link to `[[<slug>]]`, then `## Facts` with the bullets verbatim.
- Entity page: `## Facts` keeps its heading and becomes `Fact log: [[<slug>_facts]] (moved out <date>; new facts are appended there).` `## Conflicts` and every other section stay on the page.
- Writers (`capture`, `ingest-and-weave`, `review-pending`) check for the facts file on every write: if it exists, dedup and append there and bump `updated:` on both files; otherwise write inline. Writers never create a facts file themselves.
- Threshold: inline logs of 5 KB or more are candidates. `lint-wiki` reports them (and broken pointers); extraction stays a deliberate run of this script.

## Invocation

```
GINARR_VAULT_ROOT=… python3 tools/extract_facts.py \
    [--threshold 5120] \
    [--slug <slug> ...] \
    [--apply] [--json]
```

- No flags: list every entity page under `wiki/entities/<topic>/` whose `## Facts` body is at least the threshold.
- `--slug`: restrict to these slugs and ignore the threshold (repeatable).
- `--apply`: write the facts files and rewrite the pages.

Skipped with a reason: pages that already have a facts file, and sections without any `- ` bullet. `_owner.md`, `_about.md` and `index.md` are never touched; `_owner.md` uses topical sections instead of a flat log.

## Invariants

- Idempotent: a second run finds the facts file and skips the page.
- Fact bullets are moved byte-for-byte; nothing is reworded, deduplicated or dropped.
- The vault is not in git, so review the dry-run list before `--apply`.
