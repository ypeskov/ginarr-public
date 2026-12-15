# Architecture

Ginarr is a single-owner, always-on Telegram assistant. Claude Code is the agent runtime; a portable Auto-Wiki vault on the filesystem is the long-term memory.

## Host

A single small ARM cloud VM, shared with the owner's separate Telegram bot. The system is light: it ran for months on an entry-level instance (2 vCPU, 4 GB RAM); the work is done by the model on the other end of the API, and the host only runs the agent CLI, cron jobs and a few small services. It is reached by a DNS name (`ginarr.example.com`, A / AAAA with a short TTL, plus a CNAME alias for the Telegram bot). On the next move, update those records and the literal addresses in `GINARR_APT_FROM` for [`ginarr-apt/install.sh`](../.claude/scripts/ginarr-apt/install.sh), rerunning it on each managed server so its `authorized_keys` follows; sshd does not resolve hostnames there.

## Processes

- **`ginarr` tmux session** — the live Claude Code process, launched by `.claude/scripts/ginarr-bot.sh`. Starts a fresh conversation on every restart (no `--resume`; earlier context comes from the vault log via `recent-context.py`) and registers Remote Control.
- **Telegram plugin** — loaded via `--channels plugin:telegram@claude-plugins-official`. Receives messages from the owner and hands them to Claude Code as prompts.
- **Watchdog** — `.claude/scripts/ginarr-watchdog.sh` is invoked every minute by cron. Verifies the tmux session, the bun plugin subprocess, and the Telegram API; restarts the session after 3 consecutive failures.
- **Vault sync** — cron runs [`vault-gdrive-sync.sh`](scripts/vault-gdrive-sync.md) every minute: rclone bisync of the vault with Google Drive. It replaced an earlier sync through Obsidian's hosted service.
- **Aldaman** — the Codex advisor, under its own Unix user `aldaman` with read-only bind mounts of the vault and this repo (`/srv/aldaman/`); setup in [aldaman-setup.md](scripts/aldaman-setup.md).
- **`peerq-serve` / `peerq-worker` / `peerq-notify`** — systemd user units of the Ginarr ↔ Aldaman queue: the MCP server and history writer under the bot's Linux user, the job runner that starts Aldaman's Codex under `aldaman`, and the notifier under the bot's user that sends the owner a Telegram line per message between Ginarr and Aldaman, both directions (feed mode). A fourth, the system unit `peerq-imager` (`User=aldaman`, an isolated mount namespace), is the image executor for kind `image` jobs (installed by `09-peerq-imager.sh`). See [peerq.md](peerq.md).
- **Spare sessions** — `ginarr-spare-N` tmux sessions started on demand by `.claude/scripts/spawn-spare.sh` (Remote Control, fresh context, no Telegram), so the owner can work with Ginarr from the claude.ai app without interrupting the main session. Not supervised and never killed automatically; a separate `*/5` cron line only keeps their session ids in `spare.lock` current. See [spawn-spare.md](scripts/spawn-spare.md).

### Who talks to whom

![Ginarr, the Telegram bot and Aldaman: channels between the three bots and the owner](bots-communication.svg)

Source: [bots-communication.svg](bots-communication.svg) (hand-drawn SVG; edit it directly). Ginarr and the Telegram bot share only files in `~/shared` (the `last-seen` pulse and the Telegram bot's nightly summary, read by the morning briefing; see [roadmap/peer-bots.md](roadmap/peer-bots.md)); everything else goes through [peerq](peerq.md). Ginarr asks Aldaman for anything, the Telegram bot only for images (server-enforced). Aldaman's interactive chat opens threads to Ginarr; the queue homes answer Ginarr's jobs; the isolated image executor draws for both and sees neither the vault nor the repo. The Telegram bot (its own repo) is a separate Claude Code process under the same Unix user as Ginarr.

## Data / behavior split

The bot repo and the memory vault are **separate** directories with independent lifecycles.

| Path                              | Purpose                                                  | Lifecycle                                                  |
|-----------------------------------|----------------------------------------------------------|------------------------------------------------------------|
| `~/Ginarr/` (this repo)           | Behavior: scripts, hooks, skills, configuration.         | Replaceable. Can migrate to Junie or OpenCode by rewiring. |
| `~/vault/Auto-Wiki/`             | Data: logs, notes. Portable Markdown + JSONL.            | Must survive years and runtime migrations.                 |
| `gdrive:Obsidian/main-1/DAM/`    | Binary attachments of vault notes (scans, photos, PDFs), mirroring vault paths. | Kept out of the vault so the sync quota is not spent on file versions; see [`dam-put.md`](scripts/dam-put.md). |

`GINARR_VAULT_ROOT` in `.claude/.env` (gitignored) points the bot at its vault. `ginarr-bot.sh` sources this file before exec'ing Claude, so the variable is inherited by all hook processes.

Inside the repo, skills come in two kinds. Project skills (`.claude/skills/`) load only when Claude Code runs in this repo. Account skills (`skills/` at the repo root) are stored here as source only; they are uploaded to the owner's claude.ai account and sync to every Claude client. A skill lives in exactly one of the two places; see [`skills/README.md`](../skills/README.md).

Runtime-neutral programs with their own build live under `apps/` at the repo root, not in `.claude/`: `apps/peerq/` is the Go queue between Ginarr and Aldaman ([peerq.md](peerq.md)); `apps/archive/` keeps retired code for the record (`peerq-rs`, the Rust port, [peerq-rs.md](peerq-rs.md)). Single-file Python helpers stay in `tools/`. Production scripts for software Ginarr operates but that is developed in a repo of its own live under `deploy/<name>/`: `deploy/svitok/` for Svitok, the owner's vault web UI ([svitok.md](svitok.md)).

Rationale for the split: data is format-portable, behavior is runtime-specific; keeping them apart avoids accidentally coupling a multi-year memory store to a single agent runtime. The vendor-neutrality argument was first laid out in `SPEC.v3.md` §"Vendor neutrality" (kept as a historical artefact, not edited going forward).

## Vault layout

```
$GINARR_VAULT_ROOT/
├── logs/
│   ├── YYYY/MM/YYYY-MM-DD.jsonl    ← raw event log (one line per turn)
│   └── summaries/YYYY/MM/<date>.md ← daily roll-ups (built nightly)
├── wiki/
│   ├── entities/
│   │   ├── _owner.md                ← consolidated owner-meta page (root)
│   │   ├── _owner/                  ← long owner reads split off _owner.md
│   │   ├── _about.md / index.md     ← folder metadata
│   │   ├── work/<slug>.md           ← per-topic entity pages
│   │   ├── tech/<slug>.md
│   │   ├── health/<slug>.md
│   │   ├── finance/<slug>.md
│   │   ├── travel/<slug>.md
│   │   ├── owner/<slug>.md
│   │   └── family/<slug>.md
│   ├── topics/
│   │   └── <topic>.md               ← per-topic manifests for /load-topic
│   ├── _pending.md                  ← low-confidence captures awaiting /review
│   ├── _health/<date>.md            ← lint-wiki audit reports
│   └── archive/migration-2026-04-26/ ← pre-entity-model originals (read-only)
├── mbox/                            ← timestamped notes exchanged between Ginarr and Claude
│                                      sessions working directly in the vault (in use since 2026-06)
└── _handoff.md                      ← single "where we stopped" note between sessions, overwritten
```

Topic folders are not a closed set: new ones appear when `capture` or `ingest-and-weave` resolve a new primary topic, and the folders above are only an example. Topic manifests under `wiki/topics/` do not map one to one onto folders; some (`sleep`, `home`, …) are cross-cutting.

Each entity page carries a `topics: [<primary>, <secondary>, ...]` frontmatter field. The first element dictates the folder; secondary entries enable cross-cutting membership (e.g. `home_server.md` lives in `tech/` but is tagged `[tech, finance]`). The flat layout in use until 2026-05-02 was reorganised into topic folders the same day; entity pages, the `_owner.md` root page, and `_about.md` / `index.md` files are the only contents at the entities root.

Idea inspiration: Karpathy's [LLM-managed wiki gist](https://gist.github.com/karpathy/442a6bf555914893e9891c11519de94f). The `logs/` slot is "raw chat", `logs/summaries/` is the daily index, `wiki/entities/` is the curated knowledge layer.

## Write-path A: log events (hook-driven)

Every conversational turn flows through Claude Code hooks into the vault as one JSONL event.

1. Owner sends a Telegram message → plugin delivers it as a prompt to the Claude session.
2. Claude Code fires `UserPromptSubmit` → `log_event.py --event user` writes `{role:"user", content:"…"}` to `$GINARR_VAULT_ROOT/logs/YYYY/MM/YYYY-MM-DD.jsonl`.
3. Assistant composes reply (possibly using tools).
4. Claude Code fires `Stop` at end of turn → `log_event.py --event assistant` writes the turn's outgoing assistant text.
5. Session lifecycle events (`SessionStart`, `SessionEnd`) produce `{role:"system", content:"bot_started"|"bot_stopped"}`.

All content is passed through `redactor.py` (Layer 2 regex + Layer 3 owner denylist) before persistence.

See [hooks.md](hooks.md) for the extraction details and [scripts/log_event.md](scripts/log_event.md) for the implementation.

## Write-path B: entity pages (skill-driven)

The hook-driven log is raw material. The curated layer — `wiki/entities/` — is built by two skills that share the same write target:

- [`capture`](skills/capture.md) — owner-action-driven. Triages an in-conversation statement and either writes directly to `wiki/entities/<topic>/<slug>.md` (or `_owner.md` for owner-meta), or queues it in `wiki/_pending.md` for `/review`. Fires whenever the owner states a fact, preference, or decision. Resolves the primary topic when creating a new entity (asks the owner if ambiguous).
- [`ingest-and-weave`](skills/ingest-and-weave.md) — cron-driven. Reads each new daily summary (built by `summarize-day`) and weaves the mentioned entities into `wiki/entities/<topic>/<slug>.md` pages. Never writes to `_owner.md` (that page is owner-action territory). Idempotent: facts already on a page are not duplicated; contradictions get a `## Conflicts` marker. Resolves primary topic via co-mention tally + type defaults; logs uncertainty for owner review when no signal dominates.

Both skills append, never overwrite. Conflicts surface as a marker plus a question to the owner; resolved through `/review` or by direct edit in the vault.

The previous SPEC.v3 layout used per-type folders (`wiki/{decisions,feedback,projects,reference,user}/`). On 2026-04-26 (auto-wiki roadmap step 3.4) those collapsed into the entity-page model and the originals moved to `wiki/archive/migration-2026-04-26/`. On 2026-05-02 the flat entity layout was reorganised into topic folders (`work/`, `tech/`, `health/`, `finance/`, `owner/`, `family/`, …) with a mandatory `topics:` frontmatter field for cross-cutting membership.

## Read-path index

The raw JSONL is authoritative but expensive to grep. A daily roll-up and the entity pages sit next to it as homemade indexes.

- **`wiki/entities/`** — primary read source. The [`recall`](skills/recall.md) skill greps it first; if an entity page covers the question, the answer is quoted from there.
- **`logs/summaries/YYYY/MM/<date>.md`** — built by [`summarize-day`](skills/summarize-day.md) at 00:15 UTC each night. One file per UTC date, ~1KB, dry bullet list of topics, people, decisions, paths.
- **`logs/YYYY/MM/<date>.jsonl`** — raw event log, opened only on the days the summary flagged.
- **`wiki/_pending.md`** — unconfirmed candidates, consulted on demand.
- **Today's UTC date** has no summary (still being written). `recall` falls through to today's JSONL directly.

The `summaries/` subtree is parallel to the per-month log folders, never nested inside them, so a `grep -r` over only `summaries/` ignores the heavy raw logs.

## Daily cron chain

| When (UTC)      | Script                                                                   | Skill / purpose                                                            |
|-----------------|--------------------------------------------------------------------------|----------------------------------------------------------------------------|
| `* * * * *`     | [`ginarr-watchdog.sh`](scripts/ginarr-watchdog.md)                       | Keep the bot tmux session and Telegram plugin alive.                       |
| `*/5 * * * *`   | [`spawn-spare.sh sync`](scripts/spawn-spare.md)                          | Record spare session ids changed by `/clear`; prune `spare.lock`.          |
| `15 0 * * *`    | [`summarize-day.sh`](scripts/summarize-day.md)                           | Roll up yesterday's `logs/<date>.jsonl` into `logs/summaries/`.            |
| `25 0 * * *`    | [`ingest-and-weave.sh`](scripts/ingest-and-weave.md)                     | Weave entities from the new daily summary into `wiki/entities/`. Chained ten minutes after `summarize-day` to give it time to finish. |
| `40 1 * * *`    | [`gdrive-index.sh`](scripts/gdrive-index.md)                             | Rebuild a `GDrive Index/` tree note in the main vault from an rclone listing of My Drive. |
| `10 2 * * *`    | [`vault-backup.sh`](scripts/vault-backup.md)                             | Back up the whole vault to `gdrive:services/Obsidian/main-1/` as a tar.gz, 90-day rotation (no agent). |
| `* * * * *`     | [`vault-gdrive-sync.sh`](scripts/vault-gdrive-sync.md)                   | Sync the vault with Google Drive: rclone bisync `~/vault` ↔ `gdrive:Vault/main-1 (GD)` (no agent). |
| `45 5 * * *`    | [`vault-gdrive-check.py`](scripts/vault-gdrive-sync.md)                  | Daily: stalled sync or drift between the vault and Drive, backup rotation; Telegram only if any (no agent). |
| `0 3,4 * * *`   | [`email-digest.sh`](scripts/email-digest.md)                             | Unread mail digest from the three IMAP mailboxes at 06:00 local. |
| `30 3,4 * * *`  | [`server-updates.sh`](scripts/server-updates.md)                         | Daily unattended apt upgrade on all managed servers, with a Telegram report every morning. |
| `0 4,5 * * *`, `30 17,18 * * *` | [`briefing.sh`](scripts/briefing.md)                    | Day briefing (calendar + purchases) at 07:00 local for today and 20:30 for tomorrow; the script gates on local time (two UTC hours cover DST). |
| `15 4,5 * * *`, `45 17,18 * * *`, `13,43 * * * * … often` | [`watch.sh`](scripts/watch.md) | Watch-list check at 07:15 / 20:45 local, after the briefings, plus `often` items every half hour; the morning and evening runs also call `think.sh collect` (loose ends and the thinker); sends a message only when an item fired or the thinker found one. |
| `10 22,23 * * *` (**not installed**) | [`self-review.sh`](scripts/self-review.md) | Nightly self-review at 01:10 local of the local day that just ended: report in `proactive/self_review/`, one silent Telegram line when there are proposals; with `SELF_REVIEW_APPLY=1` one guarded rule edit, committed and pushed. Shipped disabled until the owner agrees. |
| `0,30 * * * *`  | [`nag.sh`](scripts/nag.md)                                                 | Hourly nag for each file in `$GINARR_VAULT_ROOT/proactive/nag/`, weekdays 09:00-18:00 local (per-file `hours:` / `days:` lines change the window, days and add the :30 send; `repeat: weekly` brings it back every week), until the owner says "done" (the script gates on local time; no agent). |
| `0 */6 * * *`   | [`lint-indexes.sh`](scripts/lint-indexes.md)                             | Sync every folder's `index.md` in the owner's main vault and in `Auto-Wiki/wiki` every six hours. |
| `0 * * * *`     | [`pantry.sh`](scripts/pantry.md) | Pantry messages: tomorrow's menu at 20:00 local, the Friday week plan with a shopping list, the Sunday nudge at 09:00; the script gates on local time. |
| `0,30 * * * *`  | [`thaw-reminder.sh`](scripts/thaw-reminder.md) | Freezer reminder from 17:00 local on days whose plan has a `Thaw:` step, until confirmed. |
| `55 3,4 * * *`, `10 15,16 * * *` | [`news-digest.sh`](scripts/news-digest.md) | News digest at 06:55 / 18:10 local. |
| `20 0,6 * * *`  | [`budget_rename.py`](scripts/budget-rename.md) | Rename orgfin budgets after its nightly rollover. |
| `30 0,6 * * 1`  | [`weekly_budget_roll.py`](scripts/weekly-budget-roll.md) | Monday roll of the weekly-budget planned rows in orgfin. |
| `0 9 * * 0`     | [`lint-wiki-reminder.sh`](scripts/lint-wiki-reminder.md)                 | Weekly Telegram nudge to run `/lint-wiki` manually. Does NOT auto-run the lint. |

The chain is intentionally sequential (`summarize-day` → `ingest-and-weave`) but uncoupled (separate cron lines, not a single wrapper) so a failure in one does not block the other.

## Topic system (working memory)

A separate layer on top of the entity model that solves "load this topic's full state into the current session" without coupling to runtime-specific session mechanisms.

- **Tiered manifests** at `wiki/topics/<name>.md` sort the entity pages and main-vault paths relevant to each topic into **Hot / Warm / Cold / Archive** context tiers, plus topic-specific notes for the assistant. Owner-curated.
- [`load-topic`](skills/load-topic.md) — reads the manifest, loads Hot deeply (with `wc -l -c` preflight), Warm as autoload capsules, Cold as visible references, Archive as skipped historical context. Always-on capsule for `_owner.md`. Scans for uncurated candidates (folder + cross-tag matches) and reports them. Read-only.
- [`edit-topic`](skills/edit-topic.md) — list / show / create / add / move / remove / rename operations on `wiki/topics/<name>.md`. Validates referenced paths and tier names.

Per-topic context loading lives at the **skill** layer, not at the runtime-session layer — vendor-neutral by design (works the same on Claude Code, Junie, OpenCode + oh-my-opencode). New session + `/load-topic <name>` is the canonical pattern; no UUID maps, no `claude --resume` wrappers.

### Entity autoload capsule

Entity pages are split into a stable startup capsule and deeper body, separated by a marker line:

```markdown
<!-- ginarr:autoload-end -->
```

Everything above the marker is the autoload capsule (typically frontmatter, H1, and `## Brief` / `## Current State` / `## Open Questions` blocks). `load-topic` reads only the capsule for Warm-tier entries, and uses the marker as a stop point for size-deferred Hot reads. Pages without the marker fall back to "frontmatter + H1 + first paragraph + first three H2 sections" and are flagged in the ready-state report as needing a capsule — they can be retrofitted incrementally as the owner or `capture` / `ingest-and-weave` touch them.

The capsule convention is documented for entity-page authors in `wiki/entities/_about.md`.

## Auxiliary skills

Not part of the write/read path itself, but maintain navigability:

- [`lint-indexes`](skills/lint-indexes.md) — ensures every directory in the vault (and optionally the owner's main vault) has an `index.md` listing its contents. Read-only by default; `--apply` writes.
- [`lint-wiki`](skills/lint-wiki.md) — health check on `wiki/entities/`: contradictions, orphans, missing cross-references, `topics:` field validity, frontmatter consistency. Writes a report to `wiki/_health/<date>.md`. Manual; the cron above only nudges.
- [`cross-link`](skills/cross-link.md) — proposes `[[wikilink]]` insertions between the owner's main vault and `wiki/entities/`. Manual, dry-run by default; `--apply` writes only on owner confirmation.

Day-to-day skills (briefings, digests, reminders, transcripts) sit outside the memory layer and are listed in [skills/index.md](skills/index.md). Everyday-domain skills (pantry and menus, orgfin bookkeeping rules, colleagues, news) are listed there too; a few personal ones (health, car, brokerage) are omitted from this public copy.

## No private notebook

Claude Code auto-memory is disabled for this project (`autoMemoryEnabled: false` in `.claude/settings.json`). Everything the assistant remembers lives in owner-visible places: owner and entity facts in the vault, topic-scoped working rules in the `## Topic-specific notes` section of `wiki/topics/<name>.md`, universal chat rules in `CLAUDE.md`. See [skills/capture.md](skills/capture.md) §"Relationship to Claude Code auto-memory".

## External services

- **claude.ai connectors** — Gmail, Google Calendar, Google Drive / Docs / Sheets / Slides, Context7, Claude Docs. Account-scoped: every Claude session under the owner's account sees the same tools, so nothing about them is configured in this repo.
- **Telegram channel plugin** — the main session's only chat surface; token and access state live under `.claude/channels/telegram/` (see [configuration.md](configuration.md)).
- **`peerq-channel` plugin** (`.claude/plugins/peerq-channel/`) — a second channel in the main session only: Aldaman's threads from the peer queue, loaded by `ginarr-bot.sh` once the machine-wide allowlist in `/etc/claude-code/managed-settings.json` names it (see [peerq.md](peerq.md)).
- **Browser bridge** — a `chrome` MCP server (`chrome-devtools-mcp`, Claude Code local scope) connects to `127.0.0.1:9222` on the VM, the far end of a reverse SSH tunnel from the owner's Mac to a dedicated Chrome profile. Raised and lowered by the owner; absent most of the time. See [skills/ginarr-browser-remote.md](skills/ginarr-browser-remote.md).
- **Direct APIs and CLIs used by skills** — Open-Meteo, IMAP mailboxes, rclone `gdrive` remote, `yt-dlp`. Each is documented with the skill or script that uses it.

## What is NOT here yet

- **Consolidation tool** — `tools/consolidate.py` exists as a dry-run dup-detector, but a `consolidate` skill that wraps it (review queue → apply) is not yet built.
- **Attachment materialisation for non-image Telegram content** — `voice`, `audio`, `document` and similar kinds produce `[kind: unresolved:<file_id>]` markers because the agent, not the hook, downloads them. A backfill mechanism that promotes `unresolved:<id>` to a real path once the download lands is not yet wired.
