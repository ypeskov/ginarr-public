---
name: obsidian
description: >
  Read, search, create, and edit notes in the user's Obsidian vault.
  Use when the user asks to find a note, save something to Obsidian,
  check TODO, read a specific note, or says "obsidian", "vault", "note", "write it down".
allowed-tools: Read Edit Write Glob Grep
metadata:
  author: openclaw
  version: "1.0"
---

# Obsidian Vault Access

## Vault Location

`$OBSIDIAN_VAULT` (default `$HOME/vault`). Synced with Google Drive by a cron job every minute; the owner edits it through a separate web vault viewer and through Obsidian on the Mac, which opens the Drive folder. See `docs/scripts/vault-gdrive-sync.md`.

## Vault Structure

Before picking a folder, list the vault's top-level folders and follow the existing layout; ask when no folder fits. (The private deployment keeps its folder taxonomy in a separate owner-specific skill, omitted from this public copy.)

## Operations

### Search for a note
```bash
# By filename
Glob: $OBSIDIAN_VAULT/**/*keyword*.md

# By content
Grep: pattern in $OBSIDIAN_VAULT/ with glob *.md
```

### Read a note
Use the Read tool with the full path.

### Create a note
Use Write tool. Place in the appropriate folder. Use standard markdown.

### Edit a note
Use Edit tool. Read the note first.

### Sync after changes
Nothing to run: the cron job carries a change to Drive within a minute. Never run `ob sync`: the vault does not use Obsidian Sync.

## Rules
- **Never delete notes** without explicit user confirmation
- **Sensitive data** — vault contains personal info (accounts, addresses, medical). Never expose in Telegram group chats. Only share with the owner in DM.
- **Language** — match the language of existing notes.
- **Obsidian links** — use `[[Note Name]]` format for internal links
- A note the owner may have open in the web viewer or on the Mac: read it right before editing, and make one small edit rather than a rewrite; a concurrent change from the Mac arrives with up to a minute's delay.
