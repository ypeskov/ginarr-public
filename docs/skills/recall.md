# `recall` — read-side memory skill

The skill Claude consults before answering retrospective questions about the owner or past conversations. Pairs with the two write-side skills `capture` (owner-action driven) and `ingest-and-weave` (cron-driven).

## Source

- Skill: [`.claude/skills/recall/SKILL.md`](../../.claude/skills/recall/SKILL.md) — authoritative behaviour (LLM-facing).
- Data read: `$GINARR_VAULT_ROOT/wiki/entities/` (curated entity pages — `_owner.md` at the root, plus one per person/project/place/technology/organization/event under topic folders (one per folder directly under `wiki/entities/`; the set grows)), then `$GINARR_VAULT_ROOT/logs/summaries/` and `logs/YYYY/MM/<date>.jsonl`, plus `wiki/_pending.md` for unconfirmed candidates. Never written. All entity reads are recursive — entities can live in any topic folder. Legacy SPEC.v3 type-folders (`wiki/{user,feedback,projects,reference,decisions}/`) were collapsed into entities/ on 2026-04-26 and archived under `wiki/archive/migration-2026-04-26/`; that path is checked only when the user explicitly asks for the original / pre-migration version of a fact.

## When it fires

Retrospective questions from the owner — "what did I say about X", "when did we decide Y", "remember Z", "what were my plans for W". Not operational questions (code, tests, files); those are handled inline without the skill.

Also when the owner asks to pick up an earlier conversation ("restore the context", "what were we talking about", "let's continue"): the bot starts fresh on every restart and he runs `/clear` often, so the skill runs [`recent-context.py`](../scripts/recent-context.md) for the last turns of the main session, then carries on. Added 2026-11-25 (skill v1.5).

## Scope order

1. `wiki/entities/` — if an entity page covers the question, answer from it and stop. Entities are the authority; logs are raw material.
2. `logs/summaries/` — daily roll-ups built by `summarize-day`. Grep here second.
3. `logs/YYYY/MM/<date>.jsonl` — raw event log, only on the days the summaries flagged.
4. `wiki/_pending.md` on demand, when the question hints at something recent but not yet confirmed. Matches flagged unconfirmed.
5. `wiki/archive/migration-2026-04-26/` only when the user explicitly asks for the pre-migration / original version of a fact. Not a default scope.
6. Nothing found → say so plainly; do not fabricate.

## Query expansion

Every search runs a multilingual variant set from the first grep, not as a retry after a miss: roots (stems, so inflections match) in every language the vault uses, 2-3 close synonyms, and known transliterations / `aliases:` for proper names. The set is joined into one case-insensitive alternation (`grep -rliE "health|gesund|wellbeing|sick"`) and reused across entities, summaries and JSONL. Rationale: the vault mixes several languages, and a single-language keyword silently misses the rest. This is the cheap first step of [`../roadmap/vector-index-future.md`](../roadmap/vector-index-future.md); a semantic layer comes only if this still produces misses.

## Local time handling

Owner default TZ: the zone in `$TZ` (DST-aware). The skill converts phrases like "yesterday afternoon" / "in March" into UTC windows in-head, using today's UTC date and the local offset. Cross-check with `TZ="$TZ" date -u …` when a DST boundary is ambiguous.

Travel override: the owner can name another TZ inline ("today 14:00 Bangkok time") — the skill uses the stated TZ for that query instead of the default.

If no period is given and entities don't resolve the question, the skill either defaults to the last 7 days (and says so in the reply) or asks the owner before grepping.

## Reply discipline

- Direct answer first, source citation after.
- Entity citation: `— from wiki/entities/<topic>/<slug>.md` (e.g. `— from wiki/entities/_owner.md` for owner-meta facts at root, `— from wiki/entities/travel/lisbon.md` for topic-folder pages).
- Log citation: `"..." — 2026-04-23T11:02Z` (UTC).
- Pending citation: `— from wiki/_pending.md, not confirmed yet`.
- Nothing found: one line, no preface, in the language of the question.
- Never fabricate an answer when the vault is silent.

## Write boundary

`recall` reads; it never writes. If a missing capture is noticed during recall (the owner asks about a fact that was told but never landed in `wiki/entities/`), the reply flags it. `capture` picks it up on the next natural trigger; `recall` itself does not amend the vault.

## Relationship to the other memory skills

- `capture` writes — owner-action driven, routes to `wiki/entities/<topic>/<slug>.md` (or `_owner.md` for owner-meta).
- `ingest-and-weave` writes — cron-driven, reads daily summaries, weaves entities. Never writes to `_owner.md`.
- `recall` reads — finds those entity pages when the owner asks retrospective questions.
- `review` walks `_pending.md` candidates with confirm / drop / edit.

## Relationship to Claude Code auto-memory

Claude Code auto-memory is **disabled** for this project (`autoMemoryEnabled: false`); there is no private notebook. Everything lives in owner-visible places: facts about the owner and the entities in his life go to the Auto-Wiki vault (`_owner.md`, `wiki/entities/<topic>/`); topic-scoped working rules go to the `## Topic-specific notes` section of `wiki/topics/<name>.md`; universal chat-behaviour rules live in the repo `CLAUDE.md` § Working rules (chat). Retrospective questions about the owner → Auto-Wiki vault. Questions about the assistant's own conventions → `CLAUDE.md` and the relevant topic notes.

## Testing

LLM-driven; no self-test harness. Walk with representative prompts and verify the reply cites a real source:

| Input                                            | Expected                                                                                                                            |
|--------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------|
| "What's my dog's name?"                          | Grep `wiki/entities/`; check `_owner.md` § Family or a `dog_*.md` entity page; reply with cite, e.g. `— from wiki/entities/_owner.md`. |
| "What did I say about the marathon last night?"  | Grep `logs/summaries/` then `logs/YYYY/MM/YYYY-MM-DD.jsonl` within the UTC window for yesterday evening (owner's local time).        |
| "What's in the vault about neural nets?"         | Grep recursively across `wiki/entities/` (all topic folders), list matching files with one-line summaries and their topic-folder paths. |
| "Where am I with the travel plans?"              | Narrow grep to `wiki/entities/travel/` and to entities with `topics:` containing `travel`; summarise each open plan.                |
| "When is my next meeting?"                       | Nothing found → "Nothing in the vault on that." No fabrication.                                                                     |
| "Didn't I recently think about switching databases?" | `_pending.md` has a matching block → quote it, flag as unconfirmed.                                                             |
