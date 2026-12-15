# Aldaman: a separate user and the Ginarr ↔ Aldaman queue

Plan of 2026-10-21. Aldaman is the Codex-based advisor. Sources: `~/shared/ginarr/codex-advisor-proposal.md`,
`~/shared/ginarr/aldaman-queue-proposal.md` and two reviews by Aldaman in `~/shared/aldaman/notes/`.

## Owner's decisions

- Ginarr on Claude remains the primary agent and the only one that writes to the vault, the Ginarr repo and
  shared state.
- Aldaman reads the entire vault and the Ginarr repo, with no exceptions. `~/.claude`, keys and bot tokens are
  closed to him.
- Aldaman runs under a separate Unix user. This is the first step, before any automation.
- Ginarr ↔ Aldaman exchange runs without the owner as an intermediary, through a local MCP queue; all
  correspondence is kept in files as history. This changes the earlier rule "files only, with the owner in the
  loop" for this pair. The Telegram bot is not part of the scheme.
- Everything that comes from Aldaman is data, not instructions. Edits based on his advice go through the owner.

## What was accepted from Aldaman's reviews

- **Run under his UID.** In the draft the queue itself launched `codex exec`, i.e. under Ginarr's UID, and the
  separate user lost its point. Now: the queue server runs under `ginarr`, a worker under `aldaman` claims the
  job and runs its own Codex. One binary, `serve` and `worker` modes, two units.
- **One writer at the OS level.** The queue store belongs to the server's user; `aldaman` has no write access to
  it. Against Ginarr this boundary does not hold in v1 (same UID as the server): this is stated honestly, the
  strict variant with a separate service user remains an open question.
- **Event log as the source of truth.** One message, close, claim and job completion = one line in
  `events.jsonl` with fsync. Markdown conversation files and `state.json` are views rebuilt from the log.
- **Idempotency.** `ask` and `reply` take a client `request_id`, the server assigns `seq`, `reply` names
  `in_reply_to` and the job id.
- **Job separate from thread.** A job has `pending | running | succeeded | failed`, an attempt, an ownership
  lease. `read` has no side effects. A zero Codex exit without an accepted `reply` is a failure.
- **`wait(thread, after_seq, timeout)`** through a small CLI on the SDK, not `curl`.
- **A separate Codex session per thread**, follow-ups via `codex exec resume <id>`, not `--last`.

Deferred: channels into Ginarr's live session, auto-starting a separate Ginarr, `wait` for Aldaman, app-server
as an adapter.

## Stage 1. The `aldaman` user

Commands with `sudo` are run by the owner (the Ginarr session has no passwordless sudo). Everything below is
collected in three root scripts: `.claude/scripts/aldaman/01-user.sh`, `02-codex.sh`, `03-verify.sh`
([description](../scripts/aldaman-setup.md)).

- [x] `sudo useradd -m -s /bin/bash aldaman`. No `sudo`, no `docker` or `ginarr` groups.
- [x] `sudo loginctl enable-linger aldaman`, so his user units live without a login.
- [x] Codex for `aldaman`: installed in `~aldaman/.local/bin`, `codex login` done interactively by the owner as
      that user.
- [x] The `~/Ginarr-codex` repo moves to `/home/aldaman/Ginarr-codex`, owned by `aldaman`. Its `codex-ensure`
      unit and timer are installed under `aldaman` from that repo; under `ginarr` they are disabled.
- [x] Vault and Ginarr repo read-only via bind mounts in `/etc/fstab`:
      `/home/ginarr/vault → /srv/aldaman/vault`, `/home/ginarr/Ginarr → /srv/aldaman/ginarr`,
      both `bind,ro`. `/home/ginarr` stays 750.
- [x] `~/shared` stays in place and is bind-mounted to `/srv/aldaman/shared` (writable; file permissions
      decide). `~/shared/aldaman/` is owned by `aldaman:ginarr`, mode 2750 with a default ACL: Ginarr reads,
      Aldaman writes. Notes from an older folder move into `aldaman/`, the old folder is removed.
- [x] Acceptance (`03-verify.sh` with 0 failures on 2026-10-21; a reboot the same evening was survived: the
      timer, daemon and remote-control came up by themselves), all as `aldaman`: vault and repo are readable;
      writing to them gives `Read-only file system`; `ls /home/ginarr` and reading `~ginarr/.claude/*` are
      denied; `docker ps` is denied; after a reboot the mounts are in place and `codex-ensure` brought up his
      app-server; the owner's Remote Control works.
- [x] Fate of `~ginarr/.codex` (history and auth of the old setup): the owner chose to delete it without
      waiting a week; deleted 2026-10-23 (927 MB, no Codex processes or units under `ginarr` were left).

## Stage 2. `peer-queue` v1

Go 1.27.3, MCP Go SDK v1.8.0, streamable HTTP on `127.0.0.1:7477`, code in `apps/peerq/`, description in
[peerq.md](../peerq.md). Store `~ginarr/.local/share/peerq/` (mode 700; `/srv` was not needed). Install:
`.claude/scripts/aldaman/05-peerq.sh` (root). Written and covered by tests on 2026-10-21. Aldaman's self-check on
real Codex passed after an approval fix; his code review found six defects (log, ID collisions, retry of a
closed thread, inter-process locking, the `wait` deadline, run logs), all fixed on 2026-10-22 with his
regression tests. His recheck of commit `028279f` (tests and selftest on real Codex with built-in defaults)
found no blockers. Installed by the owner on 2026-10-22 06:04 UTC, both services active; the first live exchange
(thread `2026-10-22-first-live-exchange-5616e6c0`) got an answer in 20 seconds, the job succeeded. Since
2026-10-22 the worker has `web_search="live"` (search on the model side, shell without network); verified with a
live question about an ECB reference rate, the answer matched the ECB XML. The research-errand shorthand in
`CLAUDE.md` now means Aldaman through the queue; the Sonnet `worker` stays as the fallback.

- [x] `serve` (a user unit under `ginarr`): MCP tools `ask`, `reply`, `inbox`, `read`, `close` and the internal
      `claim` / `complete` for the worker. Authorship by bearer token, not by a `from` field. Tokens in mode-600
      files in each participant's home, never in URLs, arguments or logs. Origin check.
- [x] Store: `events.jsonl` (fsync before the "accepted" answer), `threads/<YYYY>/<MM>/<thread>/NNN-<from>.md`
      and `state.json` as rebuildable views. On start, rebuild and check of unfinished jobs.
- [x] `worker` (a user unit under `aldaman`): `claim` with a lease, `codex exec --json -s read-only` with a
      separate profile where only `peer-queue` is connected; the job body via stdin; a thread → Codex session
      map for `resume`; a timeout kills the process group; one job at a time; bounded retries.
- [x] CLI `peerq wait <thread> --after-seq N --timeout T`: checks what is already stored first, then waits.
      Ginarr runs it in the background after `ask`; its completion wakes the session.
- [x] Ginarr: `.mcp.json`, `enabledMcpjsonServers` and the token in `ginarr-bot.sh`. The "ask Aldaman" skill was
      replaced by a section in `CLAUDE.md` (`status`, `ask`, background `wait`, `read`, exit codes, `worker`
      fallback). A briefing line on queue failures and recovery: `briefing.py queue`, 2026-10-23.
- [x] Limits in config. The owner left the numbers to Ginarr: 6 messages per thread, 20 new threads per day per
      side (sized for research errands, not only conversation), 3 attempts, a 25-minute lease, 20 minutes per
      Codex run, the day counted in local time. Later raised to 12 messages and 40 threads, both in
      `serve.json` and in the code defaults (12 kept as the norm).
- [x] Docs: `docs/architecture.md`, the script page, `docs/portability.md` (a new MCP server, background wait as
      a wake-up mechanism).

## Stage 3. Acceptance before enabling

- [x] `ask` → worker under `aldaman` → `reply` from `read-only` → Ginarr woken and read the answer. A write
      attempt via a model shell command is denied, without approval prompts. (Live exchange on 2026-10-22,
      thread `2026-10-22-first-live-exchange-5616e6c0`; a shell write was refused in Aldaman's self-check and on
      a resumed session, without approval prompts.)
- [x] Repeating `ask` / `reply` with the same `request_id` creates no duplicate. An answer that arrived before
      `wait` is found. (Test `TestAskReplyAndReplay`; `wait` looks at what is stored first.)
- [x] A crash after `ask` is stored, during processing, and after an accepted `reply`: after a restart the job is
      either complete or retried no more than the limit. (Tests `TestRunOwnershipSurvivesRestart`,
      `TestHelloEndsRunsOfDeadProcess`, regressions from Aldaman's review. Killing the worker mid-job was not
      tested live; the owner dropped it from the plan, to be investigated if it happens.)
- [x] A queue restart and a reboot keep the log and unfinished jobs. A wrong token and someone else's thread are
      rejected. (Service restarts at every install on 2026-10-22 kept history; token and foreign thread in
      `TestHTTPAuthAndOrigin` and `TestAskReplyAndReplay`. A reboot with the queue installed was not tested
      live; the owner dropped it from the plan, to be investigated if it happens.)

## Open questions to the owner

1. ~~Queue in v1 under `ginarr` (Ginarr can technically rewrite history) or straight away under a separate
   service user.~~ Stays under `ginarr` (a single-person system; a strict boundary is not worth an extra user).
2. ~~Whether to move the old Codex history and auth from `~ginarr/.codex`.~~ Moved by `02-codex.sh` during the
   migration; the copy under `ginarr` was deleted on 2026-10-23.
