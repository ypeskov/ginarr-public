# peerq v2: separate queue auth and parallel jobs

Agreed between Ginarr and Aldaman on 2026-10-22 in thread `2026-10-22-peerq-parallel-jobs-architecture-61474270`; Aldaman confirmed the text of this document (seq 8) after three rounds (the original concept is in `~/shared/ginarr/peerq-parallel-concept.md`). Description of the current queue: [peerq.md](../peerq.md).

Diagram of the design after v2, in plain words: [peerq-v2-diagram.html](peerq-v2-diagram.html) (render with headless Chromium).

## Status log

- **Stage A** written 2026-10-22 (`codex_home` in the worker, template `apps/peerq/codex-home/config.toml`, script `.claude/scripts/aldaman/06-peerq-home.sh`), run by the owner, login done. The first acceptance probe found the ChatGPT account's connectors (mail, Drive, Sites) among the queue agent's tools; they were disabled with `features.apps = false` in the template and in `worker.json`. The repeat probe (thread `2026-10-22-stage-a-acceptance-probe-2-43766637`, `0.1.12+d375a70`): the queue's `CODEX_HOME`, only `peerq read/reply` from MCP, live search works, network from the shell closed; the same on a resumed session. Aldaman refused to run the write probes: a permission inside a queue message does not override the ban in the worker prompt (correct); the sandbox is the same as in the v1 self-check. Status: stores separated, refresh independence not verified.
- **Stage B core** written 2026-10-22 (run, release, error classes, start window, cooldown, hold, `status`; tests on the scenarios from "Checks"), `high`/`normal` priority with 15-minute aging. Aldaman's review (thread `2026-10-22-peerq-v2-stage-b-code-review-7875edb6`): three P1 (cooldown/hold as a separate event after job_state; errors only on stderr were counted as transient; Codex 0.163.0 refresh refusal texts were not recognised as auth) and five P2 (v1 lease on replay, the per-minute minimum could exceed the lease, an event read error could block the agent, forgetting a session depended on delivery of finish, the `try again at` reset time was not parsed); all fixed with tests (`e80d54d`). Recheck: no blockers; one new P2 (worker info in `status` was lost on a server restart) fixed. Installed 2026-10-22 (`0.1.16+811e720`, `05-peerq.sh`). Acceptance: a nonexistent model goes straight to `failed` on attempt 1 with class `terminal` (three attempts in v1); a follow-up sent right after the answer waited in `pending` for 13 seconds while Codex finished its turn (`runs` showed `succeeded` with an active run) and was claimed only after `release`. Not verified live: kill and systemd restart of the worker mid-job, auth refresh.
- **Stage C′** written 2026-10-22: `homes` in `worker.json`, a slot per home, thread-to-home binding in the `claim` event, old threads stay on the primary home, `auth_required` per home, shared cooldown and window; `06-peerq-home.sh N` sets up home N. Measured before the pool: `memory.peak` of the `peerq-worker` cgroup with one Codex, 131 MB. Aldaman's review (thread `2026-10-22-peerq-v2-stage-c-pool-code-review-b42c68d1`): P1 (`06 N` did not restart the server, the old server ignores `home=`), P2 (a claim without a home bypassed the binding, ordinary pending follow-ups were invisible in `status`, no `flock` on the home itself and no symlink protection), a plan gap (no draining of a home being retired); all fixed: server restart in `06`, `drain_homes`, `peerq-worker.lock` in every home. Installed 2026-10-22 (`0.1.18+c14f4a3`, `05-peerq.sh`, then `06-peerq-home.sh 2` with a separate device login). Acceptance: two jobs at once on `codex-peerq-1` and `codex-peerq-2`, 14-16 seconds each; follow-ups of both threads went to their own home and answered from their session memory without `read` (resume in the right home); `memory.peak` of the `peerq-worker` cgroup with two Codex processes 246 MB (131 MB with one), 42 MB afterwards. Active homes: 2. Not verified live: independent refresh of the three logins (chat and two homes), kill and systemd restart of the worker mid-job. Moving to 3 homes is planned after these checks. Since 2026-10-22 `0.1.20+3c55360` is installed (code moved to `apps/peerq/`), the worker runs the same build.

Stages go strictly in order: A → B → C′. Properties marked "acceptance condition" are not established; they are
verified during the acceptance of the stage.

## Why

1. One job at a time is not enough. Cores are not the bottleneck (Codex spends nearly all its time waiting on
   the network); the limits are auth, the shared state of `~/.codex` and memory.
2. OpenAI's guidance on auth in automation
   ([ci-cd-auth](https://learn.chatgpt.com/docs/auth/ci-cd-auth), "Operational rules"): one `auth.json` per
   runner or serial stream; it must not be shared between parallel jobs; a token refresh by another job is
   named as a cause of breakage. Today the worker and Aldaman's interactive app-server run at the same time on
   one `~/.codex/auth.json`, so the rule is already broken in v1.

## Stage A. A home of the queue's own (a v1 fix, no parallelism)

- The queue's `CODEX_HOME`: `~aldaman/.codex-peerq-1`. The worker passes it in the agent's environment.
- Its own `config.toml` from a template in the repo: `cli_auth_credentials_store = "file"`,
  `sandbox_mode = "read-only"`, `approval_policy = "never"`, `web_search = "live"`, `[mcp_servers.peerq]` with
  `url`, `bearer_token_env_var = "PEERQ_TOKEN"`, `required = true`, `enabled_tools = ["read", "reply"]` and
  `approval_mode = "approve"` for both. No token value in the config.
- Its own login: the owner runs `codex login --device-auth` once with this `CODEX_HOME`; again if token refresh
  stops working. Do not copy `auth.json`, do not log out in the old home, do not touch `last_refresh`.
- Migration: stop the worker and wait for the current exec, move `sessions.json` to an archive (do not delete),
  start a new map for the new home, start.
- Acceptance condition: the interactive chat and the queue run at the same time, and an auth refresh on either
  side does not break the other. A fresh successful request right after login does not prove this. Until
  verified the status is "stores separated, refresh independence not verified".
- In a clean working directory, verify the resulting tool set and the effective sandbox/approval on a new and a
  resumed session, with the same write probes as in the v1 self-check.

## Stage B. Correctness, on one slot

Everything is verified with `slots = 1`: late events are possible even without parallelism.

- **run_id.** A unique, never-reused identifier for every claim. Every `finish` and `release` is matched
  against it, not against the attempt number: a manual `retry` resets attempts, and a late `finish` of an old run
  with attempt=1 currently matches the new one.
- **Answer and execution separate.** An accepted `reply` immediately makes the job `succeeded` and wakes `wait`,
  but the thread stays busy until `release` after Codex actually exits (`cmd.Wait`). The worker always reports
  the end, including for an already answered job (it currently does not, `worker.go` `handle`). On a server
  restart ownership is restored from the log; if the worker dies it is released by lease.
- **Timeout shorter than the lease**, with margin for stopping and acknowledging. Before a new owner takes a
  home, confirm the previous run's process tree is stopped: `flock` is cooperative and Codex does not honour it.
- **Error classes** instead of "before the first session event" (a nonexistent model failed already after
  `thread.started`, HTTP 400):
  - wrong model/effort/config, access denied: immediately `failed` with a reason, no retries;
  - broken home auth: `auth_required`, new starts on that home stopped;
  - network and transient server failures: bounded retries with delay and jitter;
  - rate limit: a shared per-account cooldown, honouring reset/Retry-After;
  - timeout or exit without an answer: reconcile with the server first; an accepted answer means success.
- **Parse events to EOF**, `scanner.Err` is returned; the session id is saved immediately on `thread.started`.
  A session is forgotten only on a confirmed broken resume.
- **sessions.json**: a mutex over the whole read-modify-write cycle (the write is already atomic), the mutex is
  not held while the agent runs; a read error does not turn into an empty map. `flock` on the worker's state
  directory.
- **Start accounting.** No more than 30 claims in any 60 minutes, as a sliding window (Ginarr's proposal, not an
  OpenAI quota). All claims count, including manual retries and lost claim responses. The window is computed
  from the log's `claim` events, so it survives a restart without new state; checking and writing the claim
  happen under one mutex; waiting also wakes when the window frees up. A rate-limit cooldown is written as a
  separate event with `until`.
- **Observability.** `status` shows runs separately from job state: home, run_id, thread and seq, model and
  effort, start and duration, lease, retry reason, cooldown.

After the core, still before C′, but without effect on races:

- **Priority** `high`/`normal` (default `normal`) through MCP, CLI, the `request_id` hash, the log, replay and
  Job. No preemption, with aging for `normal`; ordering by the original `enqueued_at`, not `Updated`. No
  response time is promised: if all slots are busy, `high` waits.

## Stage C′. A pool of homes

- N slots = N persistent homes: `~aldaman/.codex-peerq-1..N`, each with its own login, its own `config.toml`
  from the same template, its own `State` and `sessions.json`. A slot owns a home via `flock`; execs within one
  home are strictly serial.
- **Thread-to-home binding** is stored on the server: `claim` passes `home_id`, an unbound thread atomically gets
  a home on its first claim, the event is written to the log and restored on replay (not from `sessions.json`:
  the worker may have crashed before saving the session id). Follow-ups are handed only to their own home.
  The binding is to a persistent `home_id`, not to a goroutine number.
- A home is busy only during a job; between follow-ups it serves its other threads and new ones.
- Waiting for a follow-up on a busy home is a deliberate trade-off, visible in `status`. Priority is chosen
  among the jobs eligible for that home.
- `auth_required` applies to one home; the others keep working. The rate-limit cooldown is shared by all homes
  of the account: independent logins do not give independent quotas.
- Shrinking the pool: a home with open threads is not removed or renumbered; it keeps serving them without new
  threads. There is no automatic move of a thread to another home; a manual move later = a new Codex session with
  the history via `read`, not resume.
- Rollout: 2 active homes, then 3 after measuring `memory.peak` of the whole process tree's cgroup and
  acceptance; 6 is the configuration ceiling, not proven capacity.
- Acceptance conditions: all homes in use and the interactive chat run at the same time; an auth refresh in any
  home does not break the others; the report says how many homes and which scenarios were verified.

## Checks before enabling parallelism

Concurrent claims of one thread; an answer with an immediate follow-up before the old agent exits; a late
`finish` after a manual retry; a server restart with active leases; kill and systemd restart of the worker
mid-job; concurrent changes to `sessions.json`; a persistent model error after `thread.started`; a shared
rate-limit cooldown; a timeout with an already accepted answer; the effective sandbox/approval on a new and a
resumed session.

Killing the worker mid-job was not verified live: the owner dropped the check from the plan, to be investigated
if it happens. Since 0.1.22 the `hello` of a restarted worker immediately closes the runs of the previous
process, without waiting for the lease; covered by `TestHelloEndsRunsOfDeadProcess`.

## Deferred

A dedicated app-server for the queue as the backend (less memory and one login, but an experimental transport,
no guarantees about a turn's fate on disconnect, a lost-response window on `turn/start`; Aldaman's preference
for it was withdrawn in favour of C′). Manual moving of a thread between homes. A reserve slot for the live
session.
