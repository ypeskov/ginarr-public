# Auto-Wiki: from chat-memory to an LLM-managed encyclopedia

We extend the existing chat-memory into a full auto-generated wiki following Karpathy's pattern. The infrastructure is the same: the same logs, the same editor, the same cron. What changes is the write policy for `wiki/`, and indexing across the whole vault is added.

## Context

- Now: `chat-memory/logs/` are written by a hook, `chat-memory/logs/summaries/` by a cron job. `chat-memory/notes/` is already used by skills (`capture`, `recall`, `obsidian`), but as a card index, not a wiki: no active cross-links and no consolidated entity pages.
- Goal: turn `notes/` (after the rename, `wiki/`) into an LLM-managed wiki with entity/concept pages carrying facts, sources and mutual links. The main vault (`~/vault/` minus our subdirectory) stays a read-only area; we only add `index.md` files there for navigation.
- Source of the idea: Karpathy's post https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f
- No multi-vault: `chat-memory` already is a de-facto LLM-managed vault, a second one is not needed (discussion of 2026-04-26).

## 1. Renames

Done before indexing, so new `index.md` files already use the final paths.

- [x] 1.1. `~/vault/chat-memory/` → `~/vault/Auto-Wiki/`
  - stop the bot via the watchdog or `tmux kill-session -t ginarr`
  - `mv ~/vault/chat-memory ~/vault/Auto-Wiki`
  - `.claude/.env`: `GINARR_VAULT_ROOT=~/vault/Auto-Wiki`
  - the default in `.claude/scripts/summarize-day.sh`
  - `.claude/.env.example`
  - docs edits: `docs/architecture.md`, `docs/configuration.md`, all `docs/scripts/*.md`, all `docs/skills/*.md` that mention `chat-memory`, `CLAUDE.md`
  - check: the bot starts, `log_event` writes to `Auto-Wiki/logs/`, `summarize-day` finds the logs
- [x] 1.2. `Auto-Wiki/notes/` → `Auto-Wiki/wiki/`
  - `mv ~/vault/Auto-Wiki/notes ~/vault/Auto-Wiki/wiki`; the inner structure (`decisions/`, `feedback/`, `projects/`, `reference/`, `user/`, `archive/`) is kept
  - find all skills that write to `notes/`: `grep -r notes/ .claude/skills/`
  - update `capture`, `recall`, `obsidian` and any other skill that mentions `notes/`
  - edit `CLAUDE.md` (Directory layout section) and docs
  - check: `/capture` works, `/recall` finds existing pages

## 2. Skill: `lint-indexes`

A generic tree walker that repairs `index.md` in every folder. Does not edit content, only the index.

- [x] 2.1. Spec `.claude/skills/lint-indexes/SKILL.md`
  - input: root path (default `$GINARR_VAULT_ROOT`)
  - for every folder: if there is no `index.md`, create one; if there is, reconcile the list of files and subfolders
  - line format: `- [<name>](<file.md>) — <first H1 or empty string>`
  - never delete or rewrite existing `index.md` content, only add what is missing
  - touch no files other than `index.md`
- [x] 2.2. Run over `~/vault/Auto-Wiki/`, our own territory
- [x] 2.3. A dry-run mode in `lint-indexes` itself for the main vault: shows a diff (what it would add), writes nothing without `--apply`. On the main vault we run **only** in this mode. Why: indexes across the whole vault are needed for better grep search, but write access to someone else's territory is granted only under an explicit `--apply`.
- [x] 2.4. docs: `docs/skills/lint-indexes.md`, update `docs/skills/index.md`

## 3. Skill: `ingest-and-weave`

The main new piece. Finds entities (people, places, projects, technologies) in recent conversation and updates the matching entity pages in `wiki/`.

- [x] 3.1. Spec `.claude/skills/ingest-and-weave/SKILL.md`
  - **Structure of `wiki/entities/`**: one page per entity, snake_case slug, links between pages via `[[wiki-link]]` (Obsidian style)
  - **What goes on a page**: a short description + a list of dated facts with back-links to the source (`[[2026-04-26]]` or a path to the JSONL)
  - **Trigger**: manual (`/ingest-and-weave`) with an optional day range; not hooked to `Stop` for now
  - **Idempotency**: if a fact is already recorded, do not duplicate it; on a contradiction, add an entry "conflict: <old> vs <new>, date"
  - **Sources**: read `logs/summaries/` first (cheaper), fall back to the JSONL itself when needed
- [x] 3.2. Triggers: cron as the automatic default + manual as an escape hatch
  - **Auto**: a cron line at 00:15, chained after `summarize-day`. Reads the previous day's summary (not raw JSONL); for every entity in the `## People` / `## Decisions` / `## Files and paths` sections it appends a line to its entity page with a link to the date.
  - **Manual**: `/ingest-and-weave [<date>|now|<entity>]` for urgent updates, backfill, or rebuilding a specific entity.
  - The 24 h lag of the automatic default is covered by the manual mode.
- [x] 3.3. docs: `docs/skills/ingest-and-weave.md`, update `docs/skills/index.md`
- [x] 3.4. Migrate the existing `notes/decisions/`, `notes/feedback/`, `notes/user/` into `wiki/entities/`
  - done after the entity page format stabilises (3.1)
  - for every file in the typed folders: parse the fact, find/create the entity page, append the fact with a link to the source
  - the old folders move to `wiki/archive/migration-<date>/`, not deleted, so they can be compared
  - rewrite the `capture` skill: write straight to the entity page with a type tag (decisions / feedback / user) via a section or frontmatter, no parallel per-type folders
  - update the `capture` and `recall` docs (if recall walks the old folders)
  - topical aggregators (for example `wiki/topics/<topic>.md`) are allowed as aggregators linking to entity pages, not as a required structure

## 4. Skill: `lint-wiki`

Wiki health: contradictions, orphan pages, missing cross-references.

- [x] 4.1. Spec: find contradictions between entity pages, orphans (a page with no inbound links), gaps in cross-references
- [x] 4.2. Run: manual `/lint-wiki`. Cron gets only a weekly **reminder** ("time to run lint-wiki"); the lint itself never runs automatically.
- [x] 4.3. Output: a short report in chat + a record in `wiki/_health/<date>.md` for history
- [x] 4.4. docs: `docs/skills/lint-wiki.md`, update `docs/skills/index.md`

## 5. Skill: `cross-link`

Analyses the main vault (`~/vault/` minus Auto-Wiki) and proposes `[[...]]` links to existing entity pages, both in `Auto-Wiki/wiki/` and within the main vault itself. Goal: better connectivity and navigation across personal notes without replacing them. **Manual run only, dry-run by default.**

- [x] 5.1. Spec `.claude/skills/cross-link/SKILL.md`
  - input: `/cross-link <file|dir>`
  - reads the target file, looks for phrases matching existing entity slugs (or their aliases in the entity page frontmatter)
  - default is dry-run: shows the proposed `[[...]]` insertions without writing the file
  - `--apply` applies the edits
  - never creates a link to a page that does not exist (needs an up-to-date entity list; synergy with `ingest-and-weave`)
- [x] 5.2. Run: manual only. No cron: it is an intrusive operation in an area the owner writes himself.
- [x] 5.3. docs: `docs/skills/cross-link.md`, update `docs/skills/index.md`

## Open questions

(none)

## Closed

- Multi-vault (`GINARR_VAULT_ROOT` as a list): not needed. `chat-memory` already is an LLM-managed vault; a second Obsidian area would be redundant.
- `notes/wiki/` (a nested path under `notes/`): not needed. `notes/` itself becomes `wiki/`.
- `notes/journal/` (a separate folder for human notes): not needed. The main vault `~/vault/` plays that role.
- 3.2: `ingest-and-weave`: cron at 00:25 after `summarize-day` as the automatic default + manual as an escape hatch (see section 3.2).
- 2.3: `lint-indexes` on the main vault always runs in dry-run, `--apply` explicitly (see 2.3). Needed for a future search index over the vault.
- 4.2: `lint-wiki` is manual, cron gets only a reminder (see 4.2).
- Capture / type folders vs entity pages: we move to the wiki approach. Entity pages (`wiki/entities/`, one per entity) are the primary layer and the source of truth. Topic files (`wiki/topics/...`) are allowed as aggregators linking to entity pages, but not as a place where facts are stored. Migration of the existing `notes/{decisions,feedback,user}/` into entity pages is item 3.4.
