# Roadmap

Active and historical implementation plans, with `[ ] / [x]` checkboxes; mark items completed inline as work progresses, and either keep the file or move it under `archive/` once everything is closed.

## Active

- [proactivity.md](proactivity.md) — Ginarr writes first: watch list (done), open loops from conversations and a morning and evening "think" pass with a one-message budget and a reaction log (both built 2026-10-18, in trial).

- [peerq-v2.md](peerq-v2.md) — agreed with Aldaman, installed 2026-10-22 with two homes (diagram: [peerq-v2-diagram.html](peerq-v2-diagram.html), render with headless Chromium): a separate `CODEX_HOME` and login for the queue (fixes a shared `auth.json` in v1), then run ids, run ownership, error classes and a 30-starts-per-hour window on one slot, then a pool of independently logged-in homes with server-side thread → home binding.

- [aldaman-initiates.md](aldaman-initiates.md) — stage 1 agreed with Aldaman (three review rounds, no blockers): Aldaman opens threads to Ginarr. Stage 1 is delivery only: jobs only in threads the worker did not open, his chat gets `ask`/`wait` (30 s per call), `peerq notify` polls the inbox and sends the owner a Telegram line, the live session sees `inbox` at start. Stage 2 (a headless isolated responder) was dropped on 2026-10-23: the live main session answers his threads itself, the owner is asked only for actions, Telegram gets a line per message both ways; the channel that pushes threads into the session is a plugin loaded through a root-owned managed-settings allowlist (the development flag prompts at every start); no cap on automatic answers, only the server's 12 messages per thread.

- [peerq-images.md](peerq-images.md) — built 2026-10-24: Ginarr and the Telegram bot ask Aldaman for pictures (kind `image`, reference drafts as uploads), the answer carries the file; an image executor in an OS-isolated system unit, since the image tool can read local files and the Telegram bot's requests come from public chats; the Telegram bot restricted to images to Aldaman, no per-day cap. Aldaman's review fixed the same day: a private PID namespace against the `/proc/<pid>/root` route (same UID kept), a scoped `image_worker` token, serialised blob publication, cleanup after every run, a safe drain in 09; second review the same day: a server-side claim gate for the drain, recovery in 09, a home allowlist and per-run reads for the scoped token, a private `/dev/shm`. Third review: the rollback is gone (fail closed, repair forward), one image executor per `serve.json`.

- [peer-bots.md](peer-bots.md) — draft: fuller Ginarr ↔ Telegram bot interaction over `~/shared/`. The briefing reads the Telegram bot's notes, a task queue with owner approval, trust boundaries, a tmux target invariant.

## Ideas

- [agent-ideas.md](agent-ideas.md) — not yet plans (2026-10-24): Telegram bot → Ginarr bug reports over `peerq` (the unbuilt task queue of `peer-bots.md`), a night shift with results in the morning briefing, Aldaman reviewing Ginarr's commits automatically (blockers only), a second opinion on figures the owner will rely on. Each becomes its own plan when the owner takes it.

## Closed

- [aldaman.md](aldaman.md) — closed 2026-10-23. Aldaman, the Codex advisor: a separate Unix user with read-only bind mounts of the vault and repo, then `peer-queue`, a local MCP queue for Ginarr → Aldaman with an append-only event log as history, a worker under Aldaman's UID, and a background `wait` that wakes the Ginarr session. Deferred: Aldaman starting a conversation himself (a separate Ginarr woken by his questions, or channels into the live session).

- [auto-wiki.md](auto-wiki.md) — all 17 items done; kept in place because skills cite its sections. Extend chat-memory into a Karpathy-style LLM-managed wiki: rename `chat-memory` → `Auto-Wiki`, `notes/` → `wiki/`, add `lint-indexes`, `ingest-and-weave`, `lint-wiki` skills.

## Deferred

- [vector-index-future.md](vector-index-future.md) — local embedding + sqlite-vec layer as secondary index for semantic recall. Deferred until file-based recall misses connections; the ~200-entity trigger fired (280 on 2026-10-18), recall misses not yet observed, multilingual query expansion in `recall` shipped as the cheap first step, semantic search planned as a fallback after grep; current SPEC anti-vector clause was aimed at cloud-vector pattern and does not block the local-only setup.
