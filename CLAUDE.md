# Ginarr: project conventions

Instructions for coding agents working in this repository.

## Ground rules

- **Language.** All documentation, comments, commit messages and code identifiers are in English.
- **Docs stay in sync.** Operator documentation lives under [`docs/`](docs/index.md); every directory there has an `index.md`. When you add, change or remove a script, hook or skill, update its doc page **and** the parent `index.md` in the same commit as the code.
- **Track runtime coupling.** Any change that adds, removes or changes a dependency on the agent runtime (a hook, a `claude` CLI call, an MCP tool name, a runtime env var, an account skill or connector) also updates [`docs/portability.md`](docs/portability.md) in the same commit.
- **Current state lives in `docs/`.** This file holds stable conventions; what is wired right now is documented in `docs/`.
- **Specs are history.** `SPEC.md`, `SPEC.v2.md` and `SPEC.v3.md` are historical; do not edit them and do not add a new revision. Current decisions live in `docs/`.

## What this project is

A file-based memory layer stored as plain Markdown and JSONL, readable by any agent runtime, plus a single-owner assistant built on it. The reference deployment is a long-running Claude Code process on a server, reached over Telegram. No embeddings, no vector DB, no vendor-specific storage.

## Runtime targets

- Reference runtime: Claude Code.
- Supported migration targets (same skill/agent format): Junie, OpenCode with the `oh-my-opencode` plugin.
- Out of scope: Cursor (different skill model).

## Directory layout

Behaviour (scripts, hooks, skills) lives in this repo under `.claude/`. Runtime-neutral programs with their own build (the `peerq` queue) live in `apps/`, retired ones in `apps/archive/`; they must not depend on `.claude/`. Data (logs, wiki) lives in a separate vault at `$GINARR_VAULT_ROOT`. The split is deliberate: data is format-portable and long-lived, behaviour is runtime-specific and replaceable. See [`docs/architecture.md`](docs/architecture.md).

## Subagent model routing

- Routine work (file and log sweeps, summarising, extraction, routine edits): the `worker` subagent on a cheaper model.
- Refactoring, non-trivial code changes, code review, architecture: a stronger model.
- Web research and fact gathering: the peer agent through the queue (see [`docs/peerq.md`](docs/peerq.md)), falling back to `worker`.

## Naming conventions

- Note filenames: `snake_case.md`.
- Vault directory names are neutral (`logs`, `wiki`, `skills`, `agents`, `_tools`): no `claude_*`, `gpt_*`, `anthropic_*`, `openai_*`.
- `_tools/` scripts: one file, one language, pure Python/Node, no LLM-SDK dependencies.
- Reserved `system` event `content` identifiers: `bot_started`, `bot_stopped`, `log_paused`, `log_resumed`, `hook_error`, `consolidation_run`.

## Anti-patterns (do not propose)

- RAG / embeddings / vector index: `grep` is the search mechanism.
- ML-based PII detection: regex layers only.
- Retroactive rescans of historical logs for secrets: they create a false sense of safety.
- Versioning `logs/` in git: manual redactions leak through history.
- An internal bot scheduler: use system cron or systemd timers.
- Multi-user or group-chat extensions.

## Git

- Default branch: `main`.
- Commit messages in English; grep the message for stray attribution footers before committing.
