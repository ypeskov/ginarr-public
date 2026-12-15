# `colleagues` — work people and the history of talking to them

Keeps the owner's colleagues in the vault: who each person is, his own nuances about them, what is open between them, and a dated record of what was said in 1-1s, syncs, chats and emails, with every line attributed to a speaker.

## Source

- Skill: [`.claude/skills/colleagues/SKILL.md`](../../.claude/skills/colleagues/SKILL.md) — authoritative behaviour and file formats.
- Data: `$GINARR_VAULT_ROOT/wiki/entities/colleagues/`; topic manifest `wiki/topics/colleagues.md`.

## Layout

| Path | Holds | Loaded by `load-topic` |
|---|---|---|
| `colleagues/<slug>.md` | Card: profile, owner's notes, open threads (above the autoload marker), then sources, facts, conflicts | capsule only |
| `colleagues/<slug>/<slug>_log.md` | History of communication, oldest first, one `## YYYY-MM-DD · <kind> · <subject>` heading per conversation | no, grep target |
| `colleagues/_meetings/YYYY-MM-DD_<topic>.md` | One group meeting (3+ people) with a `participants:` list; participants' logs carry a pointer line | no |

The owner's own agenda notes in the main vault (the folder named by `Owner notes:` in the topic manifest) stay where they are; cards link them under `## Sources`.

## Writers

- `colleagues` — owner-driven: recording a conversation, adding a nuance, opening and closing threads.
- `capture` — routes any colleague statement to the card or the log per the skill's rules.
- `ingest-and-weave` — nightly; appends only to a card's `## Facts`, never to the log or meetings.

## Portability and privacy

`SKILL.md` holds only structure and procedure, with placeholder names, so it can be copied to another deployment (the owner's work-side Ginarr gets the skill, never the data). Per-deployment values (the path to the owner's own notes, the employer page slug, privacy rules) live in the `## Topic-specific notes` of the vault manifest `wiki/topics/colleagues.md`. Sibling skills (`capture`, `ingest-and-weave`, `recall`, `load-topic`) are optional integrations.

The reference deployment keeps colleague data only in this vault and never copies it into a work-side copy of Ginarr or any employer system.

## Topic split

`work` covers the employer as a company (position, projects, compensation). People live in `colleagues`, with `topics: [colleagues, work]`, so loading `work` does not pull every card.
