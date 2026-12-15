# `obsidian` — full vault access

Read, search, create, and edit notes anywhere in the owner's Obsidian-format vault at `~/vault/` (`$OBSIDIAN_VAULT`). Distinct from the Ginarr memory layer, which targets only the `Auto-Wiki/` sub-vault.

## Source

- Skill: [`.claude/skills/obsidian/SKILL.md`](../../.claude/skills/obsidian/SKILL.md) — authoritative behaviour.
- Origin: copied from an OpenClaw deployment's `obsidian` skill.

## Dependencies

- Claude Code standard tools (`Read`, `Edit`, `Write`, `Glob`, `Grep`).
- No sync command: the vault reaches Google Drive, and through it the Mac, by the every-minute cron job in [`docs/scripts/vault-gdrive-sync.md`](../scripts/vault-gdrive-sync.md). Obsidian Sync and `ob sync` are not used.

## Scope and boundary vs. Ginarr memory

| Skill | Scope | Write path |
|---|---|---|
| `obsidian` | **Entire** vault — work, household, personal notes | User decides folder (following the vault's existing layout). |
| `capture` / `recall` | Only `Auto-Wiki/` sub-vault — long-term conversational memory | Automatic routing into `wiki/entities/<topic>/<slug>.md` (one page per entity, organised under topic folders; see [`capture`](capture.md)). |

Rule of thumb: facts about the owner that the assistant would want to recall in future chats → `capture`. Operational notes, shopping lists, recipes, work docs → `obsidian`.

## Rules enforced by the skill

- Never delete without explicit confirmation.
- Do not leak personal info into group Telegram chats. DMs only.
- Match existing note language.
- Use `[[Note Name]]` for internal links.
- Read a note right before editing it; the owner may have it open in the web viewer or on the Mac.

## Known gaps

- SKILL.md carries no folder taxonomy of its own; the folder is picked from the vault's existing layout.
