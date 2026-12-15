# Ginarr

A long-term memory layer and an always-on personal assistant built on top of it, for one owner.

The assistant runs as a long-lived [Claude Code](https://docs.anthropic.com/en/docs/claude-code) process on a small Linux server and talks to its owner over Telegram. Everything it remembers lives as plain Markdown and JSONL files in a separate vault directory, so the memory survives process restarts, model upgrades and a change of agent runtime.

No embeddings, no vector database, no vendor-specific storage: `grep` over well-shaped files is the search mechanism.

> This is a sanitised public copy of a private repository. Personal data, the owner's chat rules and a few purely personal skills (health, car, brokerage) were removed; skills that touch daily life (pantry, bookkeeping rules, colleagues) keep their mechanisms with invented example content. Paths such as `/home/ginarr` and domains such as `example.com` are placeholders.

## Why it exists

Chat assistants forget. Vendor "memory" features are opaque, tied to one product, and hard to audit. Ginarr takes the opposite bet:

- **Memory is data, not a feature.** A day of conversation is a JSONL file; a person, project or decision is a Markdown page with dated facts. A human can read, grep, edit or delete any of it.
- **Behaviour is replaceable.** Hooks, skills and scripts in this repo are the only runtime-specific part. Moving to another agent runtime means rewiring them, not migrating a database.
- **Boring tools win.** Cron instead of an internal scheduler, `grep` instead of RAG, regexes instead of ML-based PII detection, systemd units instead of an orchestrator.

## Architecture

```
            Telegram                         claude.ai app (Remote Control)
               │                                         │
               ▼                                         ▼
   ┌───────────────────────────┐              ┌──────────────────────┐
   │ main Claude Code session  │              │ spare sessions       │
   │ (tmux, Telegram plugin)   │              │ ginarr-spare-N       │
   └─────────────┬─────────────┘              └──────────┬───────────┘
                 │ hooks: UserPromptSubmit / Stop / PreToolUse ...
                 ▼                                        │
   ┌───────────────────────────────────────────────────────────────────┐
   │ vault ($GINARR_VAULT_ROOT)                                        │
   │   logs/YYYY/MM/<date>.jsonl   raw turns, redacted on write        │
   │   logs/summaries/...          nightly roll-ups                    │
   │   wiki/entities/<topic>/*.md  curated pages with dated facts      │
   │   wiki/topics/*.md            tiered topic manifests              │
   └───────────────────────────────────────────────────────────────────┘
                 ▲                                        ▲
        cron: summarize-day → ingest-and-weave     peerq (Go) ⇄ Aldaman
             briefing, watch, think, lint, backup  (Codex, separate Unix user,
                                                    read-only mounts)
```

### Behaviour in the repo, data in the vault

| Path | Holds | Lifecycle |
|---|---|---|
| this repo | hooks, skills, cron wrappers, the peer queue | replaceable, runtime-specific |
| `$GINARR_VAULT_ROOT` | logs, daily summaries, entity pages, topic manifests | must survive years and runtime migrations |

### Write path A: every turn is logged by hooks

Claude Code's `UserPromptSubmit` and `Stop` hooks call [`log_event.py`](.claude/scripts/log_event.py), which appends one JSONL event per turn to the day's log. Content passes through [`redactor.py`](.claude/scripts/redactor.py) first (regex layer for keys and tokens plus an owner-maintained denylist). `/nolog` pauses logging; `/redact` extends the denylist. A `PreToolUse` hook ([`pre_tool_denylist.py`](.claude/scripts/pre_tool_denylist.py)) blocks tool calls that would leak denylisted strings.

### Write path B: curated entity pages

The raw log is a firehose. Two skills turn it into curated knowledge:

- [`capture`](.claude/skills/capture/SKILL.md) fires in conversation when the owner states a fact, a preference or a decision, and writes it to the right entity page (or queues it in `_pending.md` for `/review`).
- [`ingest-and-weave`](.claude/skills/ingest-and-weave/SKILL.md) runs nightly from cron over the day's summary and weaves mentioned people, projects and decisions into their pages.

Both append dated facts and never overwrite. A contradiction becomes a `## Conflicts` block and a question to the owner, not a silent edit.

### Read path

[`recall`](.claude/skills/recall/SKILL.md) answers "what did I say about X" by grepping, in order: entity pages, daily summaries, then the raw JSONL only for the days the summaries point to. [`load-topic`](.claude/skills/load-topic/SKILL.md) loads a tiered manifest (hot / warm / cold / archive) so a topic-focused session starts with the right context.

### Proactivity

Cron-driven skills make the assistant speak first, but sparingly: a morning and evening [briefing](.claude/skills/briefing/SKILL.md), a [watch list](.claude/skills/watch/SKILL.md) checked twice a day that only reports when something fires, repeating nags until the owner confirms, and a [thinker](.claude/skills/think/SKILL.md) that looks over fresh pages, mail, calendar and open loose ends and defaults to silence. It keeps a journal of how the owner reacted to each unprompted message.

### Self-maintenance

- A per-minute [watchdog](.claude/scripts/ginarr-watchdog.sh) keeps the tmux session, the Telegram plugin and the Telegram API reachable, restarting after repeated failures.
- [`lint-wiki`](.claude/skills/lint-wiki/SKILL.md) audits the entity graph (orphans, conflicts, stale frontmatter); [`lint-indexes`](.claude/skills/lint-indexes/SKILL.md) keeps every folder's `index.md` in sync.
- [`self-review`](.claude/skills/self-review/SKILL.md) reads the day's log at night, looks for places where the owner corrected the assistant, and proposes (optionally applies, guarded) one rule edit.

### The peer queue: a second agent on a different vendor

[`apps/peerq`](apps/peerq) is a small Go service (MCP server, job worker, notifier, all systemd units) that lets Ginarr hand work to **Aldaman**, a Codex-based agent running under its own Unix user with read-only bind mounts of the vault and the repo. Ginarr sends research and fact-gathering errands there to spend a different quota; Aldaman can also open threads back to Ginarr. An isolated image executor, in its own mount namespace with no access to the vault or repo, serves drawing jobs. Every message between the two agents is mirrored to the owner on Telegram. Design and protocol: [`docs/peerq.md`](docs/peerq.md). An earlier Rust port is kept in [`apps/archive/peerq-rs`](apps/archive/peerq-rs) for the record.

### Everyday domains: long-lived state an agent keeps honest

The memory layer is the base; the skills below show what an agent does with it day to day.

- **[Pantry and menus](.claude/skills/pantry/SKILL.md).** A running stock of the fridge and cupboard, treated as an estimate rather than a fact: it grows from grocery receipts, shrinks from the food diary, and is corrected by the owner in plain chat ("we are out of cucumbers"). From it the agent writes a Friday week plan with a shopping list grouped by shop, a menu for tomorrow every evening, and a freezer reminder that repeats until confirmed. Owner decisions are pinned so the next plan does not undo them. [`pantry.py`](.claude/skills/pantry/scripts/pantry.py) owns the state; the agent owns the judgement.
- **[Bookkeeping rules](.claude/skills/orgfin-rules/SKILL.md)** for orgfin.run, the owner's own finance tracker. The rules live in a note the owner reads and edits; the agent re-reads it before every write and updates it in the same turn when a rule changes ([example note](docs/skills/orgfin-rules-example.md)). Two small cron scripts tidy budgets after the tracker's nightly rollover.
- **[Colleagues](.claude/skills/colleagues/SKILL.md).** One card per person plus a dated, speaker-attributed history of 1-1s, chats and emails, so "who promised what" is a grep away before the next meeting.
- **[News digest](.claude/skills/news-digest/SKILL.md).** RSS and Hacker News, deduplicated against an archive, twice a day, with configurable sections.

### Svitok: replacing a commercial tool with our own

The vault started life in Obsidian, synced through Obsidian's paid hosted service. Svitok exists mostly on principle: to read one of your own notes you needed an Obsidian client, because the hosted vault had no web access at all. The smaller reason was cost: the sync subscription was there mainly for the phone, while an already paid Google Drive sat next to it.

It went fast. The owner asked one morning whether the hosted vault could be opened from a browser; the answer was no, so Ginarr wrote a task brief for a development agent on another server, and by the evening a first version was deployed behind a reverse proxy with password and TOTP sign-in. That same evening the second idea followed: with a web UI, the phone no longer needed the paid sync, so the vault could move to Google Drive, with an offline mode in the browser covering the phone. The next day the project got its name, the vault was switched to an `rclone bisync` cron job with Google Drive (a planned week of running two vaults side by side was skipped in favour of an atomic swap with the old vault frozen as a fallback), an offline PWA mode shipped, and the sync subscription was left to run out.

**Svitok** is a self-hosted web UI for the vault: a Go server with a TypeScript web frontend, covered by Go race tests, vitest and Playwright end-to-end runs, developed in its own repository.

Ginarr operates the production install itself: it builds from the repo, stages and installs upgrades, and keeps rollback, using the scripts in [`deploy/svitok/`](deploy/svitok). The service runs under a strict systemd sandbox that can only see the vault and its own state, and every replaced or deleted version of a note goes to a safety journal before the write. Details: [`docs/svitok.md`](docs/svitok.md).

## Repository layout

```
.claude/
  scripts/     launcher, watchdog, hooks, cron wrappers, server setup for the peer agent
  skills/      project skills (memory layer, proactivity, digests, research)
  commands/    slash commands (/nolog, /redact, /review, /ginarr-new)
  agents/      subagent definitions
  settings.json  hook wiring
apps/peerq/    Go queue between the two agents (+ systemd units)
apps/archive/  retired code (Rust port of peerq)
deploy/svitok/ production scripts for Svitok, the self-hosted vault web UI
skills/        account-level skills packaged for claude.ai
tools/         standalone Python CLIs (search, archive, consolidate, extract_facts, pack_skill)
docs/          operator documentation, one page per script and skill; start at docs/index.md
SPEC*.md       the original design specs, kept as history
```

## How it was built

Ginarr was built almost entirely by coding agents. The owner acted as architect, product owner and reviewer: deciding what to build, setting the invariants (data/behaviour split, no vector DB, docs updated in the same commit as code), reviewing diffs and correcting behaviour. The code, docs and most design write-ups were produced by Claude Code sessions, increasingly by Ginarr working on its own repository.

A few practices made that work:

- **Rules live in files the agent reads every session.** Project invariants sit in `CLAUDE.md`; when the owner corrects the agent, the correction becomes a rule there or in a skill, not a one-off fix in chat. The nightly `self-review` closes the loop by proposing rule edits from the day's corrections.
- **Docs are part of the change.** Every script, hook and skill has a page under `docs/`, updated in the same commit. Agents start from the docs rather than re-deriving the system from code, which keeps long-running work coherent across sessions.
- **Model routing by task.** Routine sweeps and extraction go to a cheaper subagent model, code changes and reviews to a stronger one, web research to the second agent on another vendor's quota.
- **Portability is tracked.** [`docs/portability.md`](docs/portability.md) lists every dependency on the agent runtime, so the cost of moving off it stays known.

By the numbers (private repository, as of December 2026):

- Development period: since April 2026, about eight months.
- Commits: about 450.
- This copy: 28 project skills and 2 account skills, 37 scripts under `.claude/scripts/`, and about 9,600 lines of Go in `peerq`, of which 3,500 are tests.

## Status

A personal system in daily use, published as a showcase rather than a product. It assumes one owner, one server and Claude Code; [`docs/install.md`](docs/install.md) and [`docs/configuration.md`](docs/configuration.md) describe the bootstrap for anyone who wants to adapt it.

## License

[MIT](LICENSE).
