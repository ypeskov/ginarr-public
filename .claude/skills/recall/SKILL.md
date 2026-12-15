---
name: recall
description: >
  Answer retrospective questions about the owner or past conversations
  by searching the Auto-Wiki vault before replying. Consult whenever
  the user asks what they said earlier, when something was decided,
  what their plans or preferences were, or asks you to remember a past
  fact. Also consult when the owner asks to pick up an earlier
  conversation after a restart or /clear ("restore the context", "what were
  we talking about", "let's pick up where we left off"). Do not trigger on operational questions (how code works, what
  is in a file, run tests) — those are not retrospective.
metadata:
  project: Ginarr
  version: "1.5"
---

# recall

Read-side memory skill. Complements `capture` and `ingest-and-weave` (the two write-side skills). When the owner asks a retrospective question, search `$GINARR_VAULT_ROOT/wiki/entities/` first; if that doesn't resolve it, grep the per-day summaries in `$GINARR_VAULT_ROOT/logs/summaries/`; only then drill into the raw JSONL in `$GINARR_VAULT_ROOT/logs/YYYY/MM/*.jsonl`, and only on the days the summaries point to. Answer **from what you found**, citing the source. If nothing was found, say so — do not invent.

## Picking up the conversation

The bot starts fresh on every restart (no `--resume`), and the owner runs `/clear` often, so the earlier conversation is in the vault log, not in context. When he asks to pick it up ("restore the context", "what were we talking about this morning", "let's continue"), run:

```bash
python3 "$CLAUDE_PROJECT_DIR/.claude/scripts/recent-context.py" -n 20
```

It prints the last turns of the main session only, without cron runs, spares and task notifications (`-n`, `--days`, `--kind`, `--width`; see `docs/scripts/recent-context.md`). Read them, say in a line or two where you left off, and carry on. Raise `-n` or `--days` when the thread started earlier. Events before 2026-11-25 carry no session tag; for those fall back to the scope order below.

## Scope order (authoritative)

1. **`wiki/entities/` first.** Entity pages are curated facts — one page per person / project / place / technology / organization, organised into topic folders (one per folder directly under `wiki/entities/`, e.g. `work/`, `colleagues/`, `tech/`, `health/`, `travel/`; the set grows, so list the folders rather than assume it). Always **search recursively** (`grep -rli` walks subfolders by default; `find` calls must include the entire `wiki/entities/` tree). `_owner.md` lives at the entities root (no topic folder) and is the consolidated owner-meta page (profile, biography, health, values, communication preferences). Large pages keep their fact log in `<topic>/<slug>/<slug>_facts.md` (the page's `## Facts` is then a pointer); the recursive grep covers those files too. If an entity page covers the question, quote or summarise it and stop. Do not "double-check" in the logs: entities are the authority, logs are raw material.
2. **`logs/summaries/` second.** Per-day Markdown summaries built by `summarize-day`. Each is a sub-1KB index for one UTC date with topics, people, decisions. `grep -ril "<keyword>" "$GINARR_VAULT_ROOT/logs/summaries/"` is fast even across years and tells you which day(s) to drill into. If a summary's bullet already answers the question, quote that bullet and cite the summary file — no need to open the JSONL.
3. **`logs/` JSONL third, only on the days the summaries flagged.** When a summary points to a day but doesn't quote enough detail, open just that one `logs/YYYY/MM/<date>.jsonl` and grep within it. Do not blanket-grep all logs. If summaries returned nothing for the keyword and entities don't cover it, expand the JSONL grep to a bounded date window (see below) — but treat that as a fallback, not the default.
4. **`_pending.md` on demand.** If the question implies something the owner was recently thinking about but may not have confirmed, also consult `$GINARR_VAULT_ROOT/wiki/_pending.md`. Flag that the match is unconfirmed in the reply.
5. **`wiki/archive/` only when the question is explicitly historical.** Migration originals (pre-2026-04-26 type-folders) live there. Don't grep this layer by default; consult only if the user asks for the original / pre-migration version of a fact.
6. **Today (UTC)** has no summary yet — `summarize-day` only processes complete days. If the question is clearly about today, skip step 2 and grep today's JSONL directly.
7. **Nothing found.** Say it plainly — do not fabricate. Optionally suggest that `capture` will pick it up next time if the owner wants to start tracking the topic.

## Date windows and local time

The owner's default timezone is the one set in `$TZ` (the examples below assume a zone at UTC+2 in winter, UTC+3 in DST summer). The session prompt shows today's date in UTC.

When the question includes a relative phrase, convert it to a UTC window in-head using the owner's timezone and today's date:

| Phrase | Example window (today = 2026-04-24, DST → UTC+3) |
|---|---|
| "yesterday afternoon" | `2026-04-23T09:00:00Z..2026-04-23T15:00:00Z` |
| "last week" | `2026-04-13T00:00:00Z..2026-04-20T00:00:00Z` (Mon..Mon, local) |
| "an hour ago" | `now - 1h` |
| "in March" | `2026-03-01T00:00:00Z..2026-04-01T00:00:00Z` |

If unsure about an offset or DST boundary, cross-check with `TZ="$TZ" date -d "yesterday 14:00" -u +%FT%TZ` — Bash, read-only. If the owner is travelling and names a different TZ inline ("today 14:00 Bangkok time"), use the stated TZ for that query.

If no period is given and notes don't resolve the question, either:

- Default to the **last 7 days** and say so in the reply ("in the logs for the last week…"), or
- Ask "from when should I look?" before grepping.

## Workflow

1. **Parse the question.** Extract (a) topic / keyword(s), (b) date scope if any.
2. **Expand the query up front.** Before the first grep, build the full variant set for each keyword (see "Query expansion" below): roots in every language the owner uses, plus 2-3 close synonyms. Every later grep step uses the whole set, not the owner's single word.
3. **Grep entity pages.** `grep -rliE "<variant1>|<variant2>|..." "$GINARR_VAULT_ROOT/wiki/entities/"` (recursive, walks all topic folders), one alternation over the whole variant set. Also scan `aliases:` frontmatter — entities can match through alternate renderings: `grep -rh "^aliases:" "$GINARR_VAULT_ROOT/wiki/entities/"`.
4. **Match in entities?** → `Read` each hit. If the answer is there, reply and cite the entity path including its topic folder (`— from wiki/entities/_owner.md` for root pages, `— from wiki/entities/<topic>/<slug>.md` for topic-folder pages). Stop.
5. **No match, or note too thin?** → Grep summaries: `grep -rliE "<variant set>" "$GINARR_VAULT_ROOT/logs/summaries/"`. Each hit is a `YYYY-MM-DD.md` for one UTC day. If the bullet inside answers the question on its own, quote it and cite `logs/summaries/YYYY/MM/<date>.md`. Stop.
6. **Summary points to a day but lacks detail?** → Open just that one `logs/YYYY/MM/<date>.jsonl` and grep inside it: `grep -hiE "<variant set>" "$GINARR_VAULT_ROOT/logs/YYYY/MM/<date>.jsonl"`. Each line is a JSONL event — parse `ts`, `role`, `content`. Quote the relevant span with its UTC timestamp.
7. **Summaries returned nothing AND notes are thin?** → Fall back to a bounded JSONL grep over the date window (see below). Use this only when summaries genuinely missed; do not pre-empt step 5 with it.
8. **Today (UTC).** No summary exists. If the question is about today, skip the summary step and grep today's JSONL directly.
9. **Cite sources.** Every factual claim in the reply names its origin — note path, summary path, or log timestamp. No unsourced assertions.
10. **Nothing found.** State it plainly. Do not guess.

## Keyword search discipline

- Prefer **plain substrings** joined with `|` (`grep -iE`) over clever regex — each variant is usually a name, a root or a short phrase.
- Try morphological variants: `dog`/`dogs`, or a root (`walk` for `walked`/`walking`) to catch inflections.
- Parallelise independent greps in one turn to keep latency low.

## Query expansion

The vault is multilingual: the owner's chat language (owner chat, entity pages), English (docs, code, frontmatter, imported sources), and the local language of his country of residence (receipts, local services, documents). A single-language keyword misses the rest, so every search runs all of them from the start, not as a retry after a miss.

For each keyword build, in one pass:

- **Roots, not words:** truncate to the stem so inflections match (`health` catches `healthy`; `doctor`; `Arzt`; `médec`).
- **All languages:** roots in every language the vault uses for the same concept, even when the owner asked in one language (`dent` / `Zahn`; `apartment` / `Wohnung`). Closely related languages often share a root; add a separate one only where it differs.
- **2-3 close synonyms or neighbouring terms** the owner might have used instead (`burnout` → `exhausted`, `no energy`, `tired`). Keep it tight: synonyms widen recall, too many drown precision.
- **Proper names:** add known transliterations and `aliases:` from the entity frontmatter (`Munich` / `München`).

Combine the set into one case-insensitive alternation (`grep -rliE "health|gesund|wellbeing|sick"`) rather than N separate calls. Mention the expansion in the reply only if it is what found the answer and the match is not obvious from the owner's wording.

## Citing log events

JSONL line format:

```
{"ts": "2026-04-23T11:02:14.123Z", "role": "user", "content": "..."}
```

Cite as `logs/YYYY/MM/YYYY-MM-DD.jsonl#ts=<ts>` — same pointer shape the `capture` skill uses in note `source:` frontmatter, so a future promotion of the log event into a note keeps the chain intact.

## Write boundary

`recall` **never writes**. It reads `wiki/` and `logs/`, and that is all. If during recall you notice something the owner said that *should* have been captured but was not (no matching note), flag it in the reply — `capture` may pick it up on the next trigger, but `recall` itself does not create or amend notes.

## Reply shape (Telegram)

- Short, direct answer **first**.
- Source citation on a new line:
  - Note: `— from wiki/entities/_owner.md` or `— from wiki/entities/<topic>/<slug>.md`.
  - Log: `"..." — 2026-04-23T11:02Z`.
  - Pending (unconfirmed): `— from wiki/_pending.md, not confirmed yet`.
- If nothing found, one line, in the language of the question: "Nothing in the vault on that."
- No prefaces ("I looked through the notes and logs…") — cite after answering, not before.

## Topic-scoped recall

When the question is naturally bounded to a topic (e.g. "what did I say about work in March", "remind me of the current travel plans"), narrow the entity grep to the relevant topic folder first:

```bash
grep -rli "<keyword>" "$GINARR_VAULT_ROOT/wiki/entities/travel/"
```

For cross-topic membership, also grep the `topics:` frontmatter to find entities that participate in the topic as a secondary tag (e.g. a running app has `topics: [sport, tech]` — included by both `sport` and `tech` queries):

```bash
grep -rl "^topics:.*sport" "$GINARR_VAULT_ROOT/wiki/entities/"
```

The `/load-topic <name>` skill handles topic-scoped context loading at session-start scale; `recall` handles single-question lookups.

## Ginarr vault is the only memory

`$GINARR_VAULT_ROOT/wiki/` is the **owner-facing** vault — the source of truth for facts about the owner, mirrored to their vault viewer. Claude Code auto-memory is disabled for this project.

- Retrospective question about the owner or past sessions → Ginarr vault.
- Question about the assistant's own conventions / tool quirks → repo `CLAUDE.md` (Working rules) and the `## Topic-specific notes` of the relevant `wiki/topics/<name>.md`.

When in doubt, a question about the human goes to the Ginarr vault.
