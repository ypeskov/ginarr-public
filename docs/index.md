# Ginarr docs

Operator-level documentation of the bot: what exists, how it wires together, where to look when something is off.

## Update rule

Every directory under `docs/` carries an `index.md` listing its files and subdirectories with a one-line description. When you add, modify, or remove a script, hook, or skill, update the matching doc **and** the parent `index.md` in the same commit that touches the code. Out-of-date docs are worse than missing ones.

## Contents

### Files

- [architecture.md](architecture.md) — big picture: bot process, Auto-Wiki vault, hook-driven write-path.
- [bots-communication.svg](bots-communication.svg) — diagram of who talks to whom: owner, Ginarr, the Telegram bot, Aldaman (chat, queue homes, image executor), `peerq`, `~/shared`; explained in [architecture.md](architecture.md) → "Who talks to whom".
- [claude-code-upgrade.md](claude-code-upgrade.md) — upgrading and rolling back the shared `claude` binary, restart order, post-restart checks, traps from the 2.1.300 upgrade.
- [configuration.md](configuration.md) — environment variables, `.env` locations, `settings.json` env block (subagent model), long-lived OAuth token for cron runs, vault sync, system packages (HEIC conversion), host firewall and access (ufw, SSH, temporary sudo), cron table.
- [install.md](install.md) — installing a fresh instance from scratch: step order, packages, credentials, account-side setup, full cron block, checks.
- [hooks.md](hooks.md) — Claude Code hooks wired in `settings.json`; assistant-text extraction logic.
- [mods.md](mods.md) — Claude Code mods: what the API promises for remote surfaces and the 2026-10-15 finding that Remote Control clients do not draw them.
- [peerq.md](peerq.md) — the Ginarr ↔ Aldaman queue: Go binary with `serve` (MCP server, append-only event log as history, `/api/feed`), `worker` (runs Aldaman's Codex per job under his own user), `notify` (a Telegram line per message, both directions), `channel` (Claude Code channel plugin into the main session, behind a machine-wide allowlist), `wait` and shell clients, images (kind `image`, an isolated image executor, attachments and uploads, `fetch` / `draw`, participants with restrictions such as the Telegram bot); storage, enforced rules, config, install.
- [peerq-rs.md](peerq-rs.md) — archived Rust port of peerq (Go stays in production, 2026-10-22); compatibility and size/build/memory comparison with the Go build.
- [svitok.md](svitok.md) — production install of Svitok, the owner's web UI for the vault (it replaced Obsidian + Obsidian Sync): what runs where, passwordless upgrades by Ginarr (`svitok-update` + sudoers rule), how Ginarr makes changes to Svitok itself (branches, tests, Playwright browsers), why the unit has two narrow writable paths, the sandbox that hides the rest of the home dir, the deploy scripts and copies of the unit and Caddy config in `deploy/svitok/`.
- [portability.md](portability.md) — inventory of Claude Code and claude.ai dependencies and what another runtime would need to adapt.

### Subdirectories

- [agents/](agents/index.md) — subagent definitions under `.claude/agents/` (model and effort per kind of delegated work).
- [roadmap/](roadmap/index.md) — active and closed implementation plans (with checkboxes).
- [scripts/](scripts/index.md) — one file per `.claude/scripts/*` utility.
- [skills/](skills/index.md) — installed Agent Skills, with pointers to their authoritative `SKILL.md`.
- [tools/](tools/index.md) — standalone maintenance CLIs (`consolidate`, `search`, `archive`, `extract_facts`, `pack_skill`) under `tools/` at the repo root.
