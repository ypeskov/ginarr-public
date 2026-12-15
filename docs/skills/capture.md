# `capture` — write-side memory skill

The skill that decides whether a user statement is worth persisting to the Auto-Wiki vault, and if so to which entity page. The owner-action-driven writer of `wiki/entities/<topic>/` (paired with `ingest-and-weave`, the cron-driven writer reading daily summaries).

## Source

- Skill: [`.claude/skills/capture/SKILL.md`](../../.claude/skills/capture/SKILL.md) — authoritative behaviour.
- Data store: `$GINARR_VAULT_ROOT/wiki/entities/` — owner-facing Markdown vault, see [`architecture.md`](../architecture.md).

## When it fires

The `description` field in the skill's frontmatter tells Claude Code when to load it: a user turn that states a fact about themselves, expresses a preference, gives feedback on how to work with them, makes a decision, or explicitly asks to remember. It also fires when work in the session reaches an outcome worth finding later (root cause, shipped fix or deploy, changed setting, settled question): the outcome goes to the matching entity page in the same turn it is reported, without waiting to be asked. The steps of debugging or code work themselves do not trigger it.

## Four paths

Triage by confidence:

| Path                 | Trigger                                                                        | Storage                                                                                  |
|----------------------|--------------------------------------------------------------------------------|------------------------------------------------------------------------------------------|
| **Auto-save**        | High confidence (explicit remember, direct feedback, factual self-claim, confirmed decision) | Append to `wiki/entities/<topic>/<slug>.md`. New page in resolved topic folder if no match. |
| **Unconfirmed save** | Medium (indirect preference, one-off choice, inferred fact)                    | Same routing, fact bullet tagged `(unconfirmed)`.                                        |
| **`_pending.md`**    | Low / ambiguous (speculation, thinking out loud)                               | Single block appended to `wiki/_pending.md` for later `/review`.                         |
| **Ask immediately**  | Contradicts existing fact, involves external stakeholders, or borders on sensitive data | No write until the owner answers.                                                        |

## Routing

| Statement is about              | Routes to                                       |
|---------------------------------|-------------------------------------------------|
| Owner himself (profile, biography, health, values, communication preferences) | `wiki/entities/_owner.md` (root level, sectioned: Profile, Family, Health, Values, Communication preferences, …) |
| Specific named person / project / place / technology / organization / event | `wiki/entities/<topic>/<slug>.md` (one entity per page; `<topic>` = primary topic from the entity's `topics:` frontmatter) |
| A colleague's situation, nuance or a dated "X said Y" | `wiki/entities/colleagues/<slug>.md` |
| Owner's relationship with another entity (e.g. "my manager returns from leave") | The other entity's page, with `[[_owner]]` mention inline |

Underscore-prefixed slug `_owner.md` is intentional — sort-priority hack so it appears at the top of the file explorer. The skill rule that excludes `_pending.md` / `_tools/` / `_attachments/` does not apply to `_owner.md`. `_owner.md` lives at the entities **root**, never inside a topic folder, and does not carry a `topics:` field.

## Topic folders

Entities live under one of the folders directly under `wiki/entities/` not starting with `_` (discovered at run time, not a fixed list; for example `colleagues`, `devops`, `family`, `finance`, `health`, `home`, `owner`, `tech`, `travel`, `work`). Each entity carries a `topics: [<primary>, <secondary>, ...]` frontmatter field; the first element dictates the folder. When creating a new page, `capture` resolves the primary topic from conversational context, co-mentioned entities, and type-defaults — and asks the owner inline if it is unsure (since `capture` is owner-action-driven, asking is on-pattern).

## Telegram side

- **High-confidence save** → 💾 reaction on the user's original message. No text reply. Fallback chain: 💾 → 🧠 → 👌.
- **Medium-confidence save** → 💾 reaction plus one short reply naming the entity path (e.g. `Saved as unconfirmed to wiki/entities/travel/lisbon.md`). No paraphrase of content.
- **Low-confidence (pending)** → silent.
- **Always-ask** → text question inline; action taken after owner's answer.

The reaction-only path for high-confidence saves is deliberate: it shows *that* something was captured without re-leaking the content into the visible reply (which would itself end up in the log).

## Threshold notification

When a low-confidence block lands in `_pending.md` and the queue reaches 5 candidates, `capture` sends one proactive Telegram message: `N candidates are waiting in /review. Go through them?`. Latch file `$GINARR_VAULT_ROOT/wiki/.pending_notified` prevents repeat pings; cleared by `review-pending` when the queue drops below 5. Terminal-only turns (no `<channel>` tag) are silent.

## Facts file

Large fact logs live outside the page: when `wiki/entities/<topic>/<slug>/<slug>_facts.md` exists, the page's `## Facts` is a one-line pointer and facts are deduped against and appended to that file (`updated:` bumped on both). `## Conflicts` stays on the page. See [`../tools/extract_facts.md`](../tools/extract_facts.md).

## Dedup

One entity = one page. Before every write the skill **recursively** searches `$GINARR_VAULT_ROOT/wiki/entities/` (across all topic folders) for the slug and any aliases:

```bash
find "$GINARR_VAULT_ROOT/wiki/entities" -name "<slug>.md"
grep -r "^aliases:" "$GINARR_VAULT_ROOT/wiki/entities"
```

If a match exists in any topic folder, `capture` updates that file in place — it does **not** move pages between folders based on a fact update (topic curation is a separate owner-driven action). Contradictions trigger the conflict protocol (both claims kept with date anchors, `## Conflicts` section flags the disagreement, owner asked).

## Migration history

- **Until 2026-04-26** — skill wrote into per-type folders (`wiki/{user,feedback,projects,reference,decisions}/`).
- **2026-04-26** — collapsed into the entity-page model under flat `wiki/entities/`. Skill version 2.0.
- **2026-05-02** — split flat layout into topic folders (`work/`, `tech/`, `health/`, …). Mandatory `topics:` field added to entity frontmatter; slug resolution and creation paths updated to handle nested directories. Skill version 2.1.
- **Skill version 2.2** — facts-file handling (`<slug>/<slug>_facts.md`) and colleague routing.
- **Skill version 2.3** (2026-10-22) — the topic taxonomy is discovered from the `wiki/entities/` folders instead of a closed nine-topic list.

## Relationship to `recall`, `review`, and `ingest-and-weave`

- `capture` writes — owner-action-driven.
- `ingest-and-weave` writes — cron-driven, reads daily summaries. Never writes to `_owner.md`. Same topic-folder convention.
- `recall` reads `wiki/entities/` first (recursively across topic folders), then `logs/summaries/`, then `logs/<date>.jsonl`.
- `review` walks `_pending.md` candidates with the owner.

## Relationship to Claude Code auto-memory

Auto-Wiki vault is the **owner-facing** store — visible in the owner's vault viewer, synced across devices. Claude Code auto-memory is **disabled** for this project (`autoMemoryEnabled: false`); there is no private notebook. Everything lives in owner-visible places: facts about the owner and the entities in his life go to the Auto-Wiki vault (`_owner.md`, `wiki/entities/<topic>/`); topic-scoped working rules go to the `## Topic-specific notes` section of `wiki/topics/<name>.md`; universal chat-behaviour rules live in the repo `CLAUDE.md` § Working rules (chat). A correction about how to work with him ("don't do X when Y") is captured as a topic note when it is topic-scoped, or proposed for `CLAUDE.md` when it applies to every session.

## Testing

`capture` is LLM-driven — there is no self-test harness. Walk it with representative prompts and verify the resulting vault state manually:

| Input                                                       | Expected                                                                                       |
|-------------------------------------------------------------|------------------------------------------------------------------------------------------------|
| "Remember my dog's name is Rex."                            | Append to `wiki/entities/_owner.md` § Family (or new entity `wiki/entities/family/dog_rex.md`), 💾 reaction. |
| "I think I might prefer darker colours in the UI."          | Append `(unconfirmed)` to `_owner.md` § Communication preferences, 💾 + short reply.           |
| "Maybe we should switch databases someday."                 | Block appended to `wiki/_pending.md`, no entity write, no reply.                               |
| "Don't summarise at the end of every response."             | Append to `_owner.md` § Communication preferences, 💾 reaction.                                |
| "My dog's name is actually Max, not Rex."                   | Conflict detected on prior fact. Both claims kept with date anchors, owner asked.              |
| "My manager returns from leave next week, I'm preparing the case." | Append fact to `wiki/entities/work/billing_migration.md`, mention `[[_owner]]` inline.   |
| "I booked a week in Lisbon for May."                        | Resolve primary topic = `travel`, create `wiki/entities/travel/lisbon.md`, 💾 reaction.         |
