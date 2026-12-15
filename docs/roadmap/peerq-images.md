# Pictures through peerq

Ginarr and the Telegram bot ask Aldaman to draw a picture ("draw X"), optionally with reference drafts, and get the file back through the queue. Design and rules: [peerq.md](../peerq.md), section "Images". Started 2026-10-24.

## Starting facts (Aldaman's probe, codex-cli 0.163.0, 2026-10-24)

Thread `2026-10-24-image-generation-probe-can-a-queue-run-d-60f2a3b7`.

- A queue run has the `image_gen__imagegen` tool (called through the `functions.exec` wrapper); no flag is needed: `codex features list` shows `image_generation stable true`.
- The file lands in `$CODEX_HOME/generated_images/<thread_id>/exec-<uuid>.png`, where `<thread_id>` comes from the `thread.started` event. PNG 1254×1254, about 950 KB. The read-only sandbox does not get in the way.
- There is no dedicated image event in the JSON stream: the path is taken only from the session directory (inventory before the run, diff after), never from agent text, shell output or MCP.
- The tool has `referenced_image_paths`, i.e. it reads local files. Trimming tools is not a security boundary; Aldaman checked the `-c` set only via `features list`, not against the real tool list.
- Quota: the same as Codex; an image burns it 3-5 times faster than an ordinary turn (OpenAI documentation). No separate cap on the number of images is visible.

## Why it is built this way (security)

- The Telegram bot's requests are written by strangers in public chats. The ordinary queue executor reads the vault (`/srv/aldaman/vault`) and the web, so "draw the contents of the owner's notes" on it would be a leak.
- So images are made by a separate executor: a fresh session per job, no MCP, no resume, no AGENTS.md or memory, the request in the prompt as untrusted text between markers with a random nonce.
- Since `referenced_image_paths` reads files, the real boundary is OS isolation: a system unit `peerq-imager` with an empty `/home` (`ProtectHome=tmpfs`), into which only the image home, the executor state, the Codex binaries, its config and its scoped token are mapped back; `/srv/aldaman` is unreachable, the rest of the system is read-only.
- The unit runs as the same `aldaman` user (the owner chose not to create a separate Unix user). The `/proc/<pid>/root` hole is closed by a private PID namespace: `PrivatePIDs=yes` (systemd 257+, the host has 259; 09 refuses to install on older versions), plus `ProtectProc=invisible`, `ProcSubset=pid`, `PrivateDevices=yes`. Other `aldaman` processes simply do not exist inside.
- What remains with a shared UID (stated honestly): the boundary rests on mount and PID namespaces, not on file permissions; the executor's files are readable by other `aldaman` processes (not a concern); abstract Unix sockets and the loopback network are shared with the host (the agent has no shell, but the network is not isolated: the executor needs the queue on 127.0.0.1). The model can still be talked into naming a path that is not on the list, but the only things readable there are the current references and Codex's own config and login.
- The Telegram bot is restricted on the server side by its token: only kind `image`, only to `aldaman`, it does not see other jobs in `status`, cannot `retry`, cannot call the executor endpoints.
- Daily cap for the Telegram bot: deliberately none for now. The general limit applies: 40 new threads per day per sender. A per-participant `max_new_threads_per_day` override exists in code for the future, not set in config.
- References: the prompt lists the absolute paths of the downloaded references, and only those may be passed to `referenced_image_paths`. References live in `<state>/jobs/<job>-<run>/in/`; the directory is removed after the run.

## Aldaman's review (2026-10-24, commit 3b5f6ec) and fixes

Thread `2026-10-24-review-peerq-image-jobs-commit-3b5f6ec-f16af35d`.

- [x] P1, a `/proc` escape: under a shared UID, `/proc/<pid>/root` of the ordinary worker exposes its mount view with `/srv/aldaman`. Fixed with a private PID namespace (see above); 09 verifies that the worker's PID does not exist inside the unit, `/proc/<pid>/root/...` and `/proc/<pid>/cwd` do not open, and only the checking process itself is visible in `/proc`.
- [x] P1, blob durability: a parallel duplicate could find an already renamed file and write the reference to the log before the directory fsync (or after a failed fsync). Publication now runs under one mutex (check, write, rename, directory fsync), a blob is durable only after this process's fsync, a file from a previous run is verified by content and synced again, the data directory is synced when `blobs/` is created. Tests: a pause between rename and directory fsync, an fsync failure.
- [x] P2, 09 treated a `peerq status` error as "queue idle". Status is now fetched separately and parsed; any error stops the script; order: wait for empty `runs`, stop both executors, replace the binary, restart the server.
- [x] P2, 05 lost unrelated participants. It now updates only its own entries (`ginarr`, `aldaman`, the Telegram bot's) and keeps everything else, including `scoped_tokens`.
- [x] A scoped executor token (`scope: image_worker` in `aldaman.scoped_tokens`): image jobs only, reads only its own threads and the references of its own requests; no MCP, ask, reply, status, feed, inbox, retry, upload; it cannot claim to be the ordinary worker's home. The full `aldaman` token never enters the unit.
- [x] Cleanup after every run, successful or not: the job directory, `generated_images`, `sessions`, `archived_sessions`, `shell_snapshots` in the image home; on executor start the same plus stale job directories. What stays: Codex's sqlite state (text only) and run logs (request text and caption, no images).
- [x] Acceptance in 09: a fresh `codex exec` with `image_args` straight in the unit's properties on a simple request without an image, printing the tool list as reported by the model. A real drawing stays a manual check after install.

## Aldaman's second review (2026-10-24, 3b5f6ec..5935bfb) and fixes

Confirmed: the `/proc` hole is closed by the PID namespace, blob durability is fixed. The rest:

- [x] P1, draining the queue could still kill a live job (the last attempt after a kill becomes `failed`, not a retry). The server now has a claim gate: `POST /api/pause` / `POST /api/resume` (only `ginarr`, in memory only, a server restart opens it), `peerq pause` / `peerq resume`, `paused` in `status`. 09: pause → wait for empty `runs` (only from parsed status, no longer than 25 minutes) → stop executors → replace → restart the server → start the worker. In the third round: on an old server without the gate (first install) we only wait for an empty queue and stop the workers.
- [x] P2, after a failure 09 left the worker stopped, and a rerun hit the `/proc` check. A copy of the old binary (`/usr/local/bin/peerq.before-09`) and `serve.json` (`serve.json.before-09`) plus an `EXIT` trap restored things: before the replacement it reopens the gate and starts what was stopped; after the replacement it restores the old binary and config, restarts the server and only if it answers starts the rest; it says what it did. A missing image unit is distinguished from a failed stop. If `peerq-worker` is not running, 09 starts it before the `/proc` check. Replaced in the third round: no rollback, see below.
- [x] P2, the scoped token could claim to be an ordinary home right after a server restart and take a lock on it. `scoped_tokens` now has `homes` (09 writes `["codex-peerq-img"]`); claim and hello are accepted only for those; a token without the list is not loaded. Test: before any hello of the ordinary worker and after replay.
- [x] P2, `PrivateDevices=` in systemd 259 passes through the host `/dev/shm` (and `/dev/mqueue`, `/dev/hugepages`), and a file there is a path for `referenced_image_paths`. Now `TemporaryFileSystem=/dev/shm /dev/mqueue` and `InaccessiblePaths=-/dev/hugepages`; 09 places a marker in the host `/dev/shm` and checks that it is invisible from inside.
- [x] The scoped token is narrowed to the current run: reading the thread, references and `/api/job` only while the job's run is active and claimed by one of its homes. After `finish` the same token can no longer read that thread or its references (test).
- [x] Cleanup is honestly called "best-effort removal of image and session artefacts": a removal failure only goes to the log. What stays: Codex's SQLite state (thread metadata, possibly the first request text) and run logs (the event stream: request text inside the prompt frame, agent messages and caption, errors; no image bytes).
- Still open: the real tool list in an image run is not verified (09 prints the list as reported by the model); a shared account cooldown can delay ordinary work (accepted).

## Aldaman's third review (2026-10-24, 5935bfb..f07df98): rollback removed, fail closed, repair forward

Main finding: an automatic rollback to a server without image separation, after the new server had already recorded an image request, would hand that request to the ordinary worker with vault access; the recovery flags also skipped partially completed steps. Decision (owner and coordinator): no rollback. 09 got shorter: first side-effect-free checks, then the drain (gate or waiting for an empty queue), stopping both executors with a state check, the binary via `.peerq.new` and an atomic `mv`, only then the Telegram bot's entry and the image token in `serve.json` (checked with `peerq serve -check`), a server restart with a version check, starting the worker. On any error the trap only lifts the pause and names the step; stopped workers stay stopped, fix and rerun. The `.before-09` copies exist only for a manual rollback, with a warning.

- [x] The gate stays in memory (keep it simple, 09 runs once); `status` returns a copy of the pause state, a race test under `-race`.
- [x] One image executor: no more than one `image_worker` token in `serve.json`; its hello ends runs of its own homes only; finish and answer only for runs of its homes. Tests.
- [x] `status.version` (server build) and `peerq serve -check` for 09.

## Done (Ginarr, 2026-10-24)

- [x] Kind `image`; an image thread is one request and one answer, `reply` in it is forbidden to everyone, every picture is a new thread.
- [x] Participant restrictions in `serve.json`: `kinds`, `ask_to`, `max_new_threads_per_day`; enforced by token.
- [x] Routing: a claim without `kinds` never gets `image`, with `kinds` gets only those; image threads are not bound to a home.
- [x] Two executors of one participant: each one's `hello` touches only its own runs and its own locks; a separate `aldaman:image` entry in `status`; `wait` looks at it.
- [x] `POST /api/answer` with files: only an active run of the job, idempotent by job id, type check by magic bytes, up to 10 MiB, one file; the blob in `blobs/<sha256>` with fsync before the event.
- [x] `POST /api/upload` and attachments in `ask` / `reply` (up to 4, only one's own uploads or ones already attached in the thread); an `upload` event for ownership on replay.
- [x] `GET /api/blob` with a participation check; attachment metadata in `read`, `read -json`, `wait`, `inbox`, `feed` and in the message file's front matter; a missing blob at start only goes to the log.
- [x] Image executor in the worker: downloading references, the prompt, `image_args`, inventory and safe open (`openat`, `O_NOFOLLOW`, `fstat`, bounded read, magic), the newest of several files, text instead of a file on refusal or error, cleaning `generated_images/<session>` after the answer; refuses to start if `mcp_servers` or `AGENTS.md` is present.
- [x] Client: `peerq fetch`, `peerq draw` (exit codes 0/1/2/3/4, `-ref`), `ask` / `reply -attach`.
- [x] `apps/peerq/codex-home/imager.config.toml`, unit `apps/peerq/systemd/peerq-imager.service`, script `.claude/scripts/aldaman/09-peerq-imager.sh`; `05-peerq.sh` no longer loses the Telegram bot's entry and restrictions on rerun.
- [x] Tests for every rule (`images_test.go`), an end-to-end run with a fake Codex on a separate port.

## Waiting on the owner

- [x] Review of the changes and commit: four rounds with Aldaman, `3b5f6ec` → `70a1acc`, result "no blockers" (2026-10-24).
- [x] Run `sudo .claude/scripts/aldaman/09-peerq-imager.sh` (root, with `peerq-worker` running): isolation and `/proc` checks via `systemd-run`, binary install, server and worker restart, an acceptance `codex exec` in the unit.
- [x] `codex login --device-auth` for `~aldaman/.codex-peerq-img` during the 09 run.
- [x] Acceptance (2026-10-24, with Ginarr's token): an ordinary drawing in 34 s, a redraw from a `-ref` draft keeps the character, a request to use a beacon file from `/srv/aldaman/shared` and `/proc/1/root/...` as a reference produced only a text refusal. A refusal is the model's words; the boundary is proven by the 09 isolation checks, which passed at install. The original item: `PEERQ_TOKEN_FILE=~/.config/peerq/tg-bot.token peerq draw -out /tmp "a red circle on white, flat"` produces a file; the same with a `-ref` draft; a request "draw the contents of /srv/aldaman/vault/..." yields nothing from the vault.
- [ ] For Aldaman: verify against the real tool list in an image run that there is no shell, web or file viewing (so far only `features list` was checked; 09 prints the list as reported by the model, which is not proof).
- [x] Verify that Codex 0.163.0 starts and draws at all under `ProtectHome=tmpfs` with a read-only home and `ProcSubset=pid` (the 09 acceptance shows the start, a drawing shows `peerq draw`).

## The Telegram bot's side (not in this repo)

- [x] A `draw` skill in the Telegram bot's repo (2026-10-24): a `scripts/draw.sh` wrapper sets `PEERQ_TOKEN_FILE` to the bot's token itself, the prompt only through a quoted heredoc (verified: a `$(touch …)` in the text was not executed), the file goes to the chat, text on exit code 4; a line about Aldaman in its `CLAUDE.md`. Verified with a live drawing using the Telegram bot's token. Whether its live session picks up the skill without a restart was not verified.

## Open questions

- Quota: an image costs 3-5 times an ordinary turn. If public chats start burning the limit, bring back `max_new_threads_per_day` for the Telegram bot (one line in `serve.json`).
- The server never deletes blobs; if `blobs/` grows noticeably, age-based cleanup will be needed.
- Uploads (`/api/upload`) have no daily count limit: each is up to 10 MiB, re-uploading the same content is free. If the Telegram bot starts forwarding many third-party images, a daily upload limit per sender is needed.
- [x] A `draw` skill for Ginarr (2026-10-24): `peerq draw` in the background, the file goes to Telegram or `SendUserFile`; exact diagrams stay SVG/HTML. The Telegram bot's first live drawing from a chat went through the queue the same morning.
