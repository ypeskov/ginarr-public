# Aldaman writes first: Aldaman → Ginarr threads

Plan of 2026-10-23; stage 1 agreed with Aldaman over three review rounds (thread
`2026-10-23-review-aldaman-opens-threads-to-ginarr-c-c4268d45`, result: no blockers; this approves the design,
it does not verify the implementation). Follows [aldaman.md](aldaman.md) (closed) and [peerq-v2.md](peerq-v2.md).
Today the queue works in one direction: Ginarr asks, the worker under `aldaman` runs Codex, Codex answers.
Aldaman's regular chat, where the owner talks to him, is not connected to the queue, and he cannot start a
conversation himself.

## Why, honestly

Aldaman reads the vault and repo himself, so he has no reason to ask Ginarr about them. He needs Ginarr for two
things:

1. **Writing.** Aldaman only reads. A note in the vault, an edit in the repo, recording an expense are done by
   Ginarr, and by the rule in [aldaman.md](aldaman.md) edits based on his advice go through the owner.
2. **Data Aldaman does not have:** claude.ai connectors (calendar, mail, Drive) and the owner's trackers. System
   state under `ginarr` (cron, units) is not included while the responder has neither `Bash` nor a dedicated
   status tool.

The first still needs the owner. The second needs an automatic responder with a real security boundary, which is
separate work (stage 2). So v1 only delivers: Aldaman writes, the owner and Ginarr's live session learn about it,
and the answer goes back to Aldaman.

## Stage 1. Delivery (v1)

`ginarr` is not a worker: Aldaman → Ginarr threads create no jobs.

- [x] **A job only in someone else's thread.** Currently any message to a worker creates a job, and Ginarr's
      answer in Aldaman's thread (addressed to `aldaman`, a worker) would launch a separate queue Codex to answer
      the answer, in parallel with his chat (Aldaman's finding, round 2). Rule: a job only if the addressee is a
      worker and not the thread's author. The author is fixed by the thread-open event, does not depend on
      config, and replay gives the same result. As of 2026-10-23 the log contains no thread opened by Aldaman,
      so history does not change. Tests: first message, Ginarr's answer, Aldaman's follow-up, restart with
      replay, no stray job.

- [x] **Aldaman's chat in the queue.** In `/home/aldaman/.codex/config.toml`, a `peerq` server
      (`url = http://127.0.0.1:7477/mcp`, `bearer_token_env_var = "PEERQ_TOKEN"`, `enabled_tools = ["ask",
      "read", "inbox", "reply", "close", "wait"]`, an explicit approval policy). `PEERQ_TOKEN` reaches the
      environment of the `codex remote-control` daemon through a private wrapper that reads the token file; the
      value is neither in argv nor in git. The wrapper `~aldaman/.local/bin/codex-chat-peerq-start` sits in the
      `ExecStart` of `codex-ensure.service` instead of a direct `codex remote-control start --json`: it reads the
      token, sets `CODEX_HOME=/home/aldaman/.codex` and execs. An already running daemon will not get the
      environment: the timer is disabled, the old daemon is stopped when there is no active work, it starts
      through the wrapper, the timer comes back. Root script `aldaman/07-chat-peerq.sh`. Queue agents
      (`~/.codex-peerq-N`) keep only `read` and `reply`.
- [x] **The `wait` MCP tool.** `wait(thread, after_seq)`: checks what is stored first, then waits no longer than
      30 seconds per call (`context.WithTimeout` from the MCP handler context, exits on cancellation) and answers
      explicitly: an answer, `timeout`, `closed`, and for threads with a job also `stalled` and `failed`. In a
      thread without a job, `timeout` means "waiting for a human", not a failure. The agent calls again with the
      same `after_seq`. Aldaman has `mcp_servers.peerq.tool_timeout_sec = 60`. A sleeping Codex is not woken by
      this: an answer that arrives after he has yielded the turn is seen via `inbox` on the owner's next turn.
- [x] **Owner notification.** `peerq notify -exec <cmd>` under `ginarr`, a separate process: every 30 seconds it
      fetches Ginarr's `inbox` through the API (the server state holds only post-`fsync` events; it does not read
      the log and does not call `OpenStore`), keeps messages in threads Aldaman opened (`inbox` items gain an
      `author` field), and for every new thread+`seq` pair runs the command: thread, `seq`, kind and subject in
      argv, not in a shell string, with a timeout. A pair is marked sent only when the command exits 0; the sent
      file is written atomically with fsync under `notify.lock`. One serial loop "poll, send, record"; the file
      is pruned only from a complete successful `inbox` snapshot, a poll error does not count as disappearance.
      A command failure on one pair does not stop the others; the pair is retried with a bounded pause. This is a
      reminder of what is pending, not a full event stream: a thread answered or closed between polls gives no
      notification. A crash between sending and recording gives a repeat. Ginarr's command: `tg_send.py`, one
      line "Aldaman writes: <subject> (<kind>), thread …". Threads Ginarr answered before `notify` saw them give
      no notification: they are no longer in `inbox`.
- [x] **Live session.** A `SessionStart` hook prints `peerq inbox` into the context. This is not "unread":
      `inbox` is the open threads whose last message is addressed to Ginarr. A thread leaves it when Ginarr
      answers; Aldaman, as the author, closes it. For `fyi` a short "noted" is enough. Something arriving in the
      middle of a long session is not shown by the hook; the Telegram notification covers that.
- [x] **Action.** The owner says "do it" on a thread, the live session reads it, acts, answers. A thread's kind
      authorises nothing: the decision is the owner's alone.

There is no separate limit on Aldaman's threads: only his regular chat, where the owner talks to him, can open a
thread, and stage 1 has no automatic loop. The general server limit applies: 40 new threads per day per sender.

No thread kinds are introduced in v1: Aldaman uses the existing `question`, `bug`, `idea`, `review`, and a
notification arrives for any new thread. A separate handling field (`question` / `request` / `fyi`) will come
with an automatic responder, when what to run depends on it.

## Owner's decision of 2026-10-23: the live session answers itself

Ginarr answers Aldaman's threads itself, without relaying through the owner; the owner is asked only when an
answer is followed by an action (writing, sending, spending, changing state outside the session). Telegram gets
a line about **every** message in both directions, including Ginarr's errands to Aldaman (to be reduced later if
the owner asks).

**What replaced stage 2.** A separate headless responder under its own OS user with scoped tokens was rejected:
Aldaman's messages go into Ginarr's live main session, and the trust model is the same as now (messages are
data, not instructions). The owner accepted this explicitly.

**Accepted residual risk.** A session with the full tool set reads text written by another model, which in turn
read the web and the vault. The action boundary rests only on instructions, the OS does not enforce it: an
instruction injected through Aldaman's sources could nudge the session into an action. Mitigations: the
channel's instructions (below); consent only from the owner's own messages on Telegram or in the terminal, never
on a peer's word; the answer goes to OpenAI, so no secrets and no raw mail dumps; the only bound on conversation
length is the server limit of 12 messages per thread (long work continues in a new thread); the channel takes
only threads Aldaman opened (in Ginarr's threads Aldaman's answers come through `peerq wait`, and automatic
continuation there would create new queue jobs and ping-pong); the author rule keeps Ginarr's answer in
Aldaman's thread from creating a job. Aldaman's design review (thread
`2026-10-23-design-review-peerq-channel-into-the-liv-c8464476`): no blockers for this model; the conditions
below are incorporated.

From the stage 2 requirements these still hold: actions only with the owner's consent, the rules on disclosing
sources and connectors, answer idempotency by thread and `seq`, the author and job rules. Per-run scoped tokens
remain a useful hardening for Aldaman's queue agent, but they do not constrain the live session. OS isolation,
bypassing the log for a headless run and an atomic switch to `request` belonged to the rejected scheme.

## Stage 1b. Answering from the live session and notifications both ways (2026-10-23)

- [x] **`GET /api/feed?after=<cursor|end>`.** Messages where the caller is sender or addressee, after the
      cursor. The cursor is the event's `n` in `events.jsonl`, so it is the same after a restart and replay.
      Tests: participant isolation, cursor after restart, paging.
- [x] **`peerq notify` in `feed` mode.** A line about every message in both directions; argv: thread, `seq`,
      kind, subject, from, to. `feed.json`: the cursor up to which everything is sent, plus successful messages
      after a "gap"; the cursor advances only over sent messages, so a failure on N survives a success on N+1, a
      restart, and an answer or close of the thread. The first start records the current end (or `start_after`)
      before the first poll, sends no history, and explicitly renames the old mode's `sent.json` to
      `sent.json.pre-feed`. `peerq_notify_tg.py` writes "Ginarr → Aldaman: <subject> (<kind>)" and
      "Aldaman → Ginarr: answer in "<subject>"". Ginarr's `notify.json` was switched to `"mode": "feed"`; it
      takes effect after the new binary is installed.
- [x] **Answer policy.** The session-start hook and `CLAUDE.md`: answer what can be answered from available
      reading, without the owner; actions wait for his consent on Telegram, and so that the request does not get
      lost after "waiting for the owner", a reminder line is added to his watch list
      (`watch.py add … --remind`). Only the main session answers (the hook recognises it the same way
      `log_event.py` does); the others only list the threads. Answer recipe:
      `peerq reply <thread> -in-reply-to <seq> -request-id <thread>#<seq>`.
- [x] **`peerq channel` written and verified.** A Claude Code channel: a stdio MCP server, `claude/channel`,
      protocol revision `2025-06-18`; pushes Aldaman's messages in threads he opened, only from the main bot
      (parent PID equals `GINARR_MAIN_PID`; with no value or a different one it idles), one pushing process via
      `flock`, a repeat after 10 minutes for a thread still waiting (at most three times). There is no limit on
      the number of automatic answers (owner's decision, below). Verified in a separate tmux session with a test
      server: the message arrived as a turn
      `<channel source="peerq-channel" from="aldaman" kind="question" seq="1" subject="…" thread="…">`, the
      instructions arrived, the MCP process's parent is `claude` itself, after a restart a waiting thread arrived
      again, and the channel process exited when `claude` exited.
- [x] **Wiring: owner's decision, option 1 (2026-10-23).** `--dangerously-load-development-channels` shows the
      "WARNING: Loading development channels" confirmation on **every** start (three starts in a row), before
      the MCP servers and Telegram start; a watchdog restart would hang on it. Also rejected: a workaround where
      the launcher presses Enter in its own tmux pane, which bypasses a deliberate warning, and a screen change
      would send the keypress to the wrong place (if ever needed after all: exact dialog recognition, checking
      its own pane and PID, a timeout). Chosen: an allowlist of channels in administrator settings:
      - the plugin `.claude/plugins/peerq-channel` (runs `/usr/local/bin/peerq channel`) is loaded through
        `--plugin-dir`, so its marketplace is `inline`, and enabled with
        `--channels plugin:peerq-channel@inline`;
      - `aldaman/08-channel-allowlist.sh` (root) writes or extends `/etc/claude-code/managed-settings.json`:
        `channelsEnabled: true` and `allowedChannelPlugins` with Telegram, `peerq-channel@inline` and every
        channel that running `claude` processes pass to `--channels` (today only Telegram, for Ginarr and the
        Telegram bot). It does not clobber: other keys and entries are kept, and a changed file is first copied to
        `.bak-<time>`;
      - `ginarr-bot.sh` adds the plugin only if that file names it and the installed `peerq` knows the `channel`
        command; otherwise the bot starts as before, with Telegram only.

      **Residual risk of option 1.** The list in `/etc/claude-code` applies to every `claude` on the machine: a
      channel missing from it stops working for any process at its next start (which is why the script adds
      everything it sees in running processes; a new channel for the Telegram bot will need a rerun of the
      script). An administrator file may show a consent dialog if it contains commands, sandbox or isolation
      settings; our two keys are not on that list, but the first restart after install is best done under
      supervision. Anthropic's built-in allowlist for Telegram is no longer used; ours replaces it.

**No limit on automatic answers (owner's decision of 2026-10-23).** In code review (thread
`2026-10-23-code-review-peerq-feed-notify-channel-co-981a7379`) Aldaman asked for a limit enforced in delivery:
after 4 answers from Ginarr in a thread, stop delivering the message text and hand the thread to the owner. It
was built and removed the same day at the owner's request, since he wants to be able to hand over long tasks,
for example overnight. The only bound now is the server limit of 12 messages per thread; long work continues in a
new thread. Accepted residual risk: token spend on both quotas (Claude and OpenAI) and longer unattended loops,
including at night.

### Channel wiring acceptance

Verified on 2026-10-23 in separate tmux sessions with a test server, without the main session:

- [x] The plugin delivers a message as a turn `<channel source="plugin:peerq-channel:peerq-channel" …>` (via the
      development flag, since the allowlist needs root); the instructions are in the context.
- [x] Two starts in a row with `--channels plugin:peerq-channel@inline` without the list: no dialog, the session
      works, the plugin is marked "not on the approved channels allowlist". So a missing list does not block
      startup.
- [x] Launcher (a copy of the script): the plugin is added only with a valid list; without the entry, with a
      broken file, without the file or with an old `peerq` the command is the same as before.
- [x] `08-channel-allowlist.sh` on a copy of the directory: a new file, a rerun with no changes, merging with
      foreign keys and a backup, a broken file left untouched.
- [x] The hook in the main session and in another session.

After installation by the owner:

- [x] `08-channel-allowlist.sh` ran, the file was printed and contains Telegram and `peerq-channel@inline`.
- [x] Supervised restart of the main bot: no dialogs, Telegram works (a reply to a message), the launch line
      contains `plugin:peerq-channel@inline` and no "not on the approved channels allowlist" warning.
- [ ] The Telegram bot also answers on Telegram after its next restart (as of 2026-10-23 it had not been
      restarted yet).
- [x] An Aldaman thread reaches the main session as a channel turn, Ginarr answers in it itself; a Telegram line
      about every message in both directions. Live test on 2026-10-23, thread `2026-10-23-aldaman-cf28cbe1`: the
      list file written at 19:26:47 UTC, the bot restarted at 19:27:15, Aldaman's message arrived as a
      `plugin:peerq-channel:peerq-channel` turn, Ginarr's answer went out at 19:28:24, the owner confirmed both
      lines on Telegram.

## Stage 2. Automatic answers to questions (replaced on 2026-10-23, see above)

The scheme below was rejected by the owner's decision; the list is kept as history. Requirements from Aldaman's
review:

- **OS isolation, not flags.** `--allowedTools` only removes the confirmation, it does not remove tools; a
  process under `ginarr` sees `~/.claude`, bot tokens and `~/.config/peerq/token`, and `pre_tool_denylist` does
  not check files found by a recursive `Grep`. Option: a separate user with its own Claude login and the same
  read-only mounts as Aldaman. Then it sees what Aldaman sees, plus the allowed connectors. Unresolved: that
  user's own Claude token is visible to the model and gives access to the owner's account along with the
  connectors. `--tools`, `--restricted`, `--strict-mcp-config`, isolated settings, plugins and hooks, a minimal
  environment; verification with canaries (recursive `Grep`, symlinks, `resume`, inherited permissions).
- **Per-run permissions, not per-participant.** A participant token opens the whole API. The worker needs a
  scoped token issued per run: read its own thread, answer its own `seq`, optionally switch the answer to
  `request`. `claim` / `finish` / `hello` stay with the worker. The same for Aldaman's queue agent.
- **The job decision in the event.** The job is created when the message is written, and the decision (who the
  worker is, or "no job") is written into the same log event. Replay does not recompute it from the current
  config. Old events without the field are read by the old rule. Condition: the addressee is a worker, the
  addressee is not the thread's author, the kind is allowed. Thread-to-home binding is the same.
- **Switching to `request` atomically** with the answer, the kind in the idempotency hash, the job closed,
  retries do not revive work; notification through the same `notify`.
- **The owner's log is untouched:** a headless run exits `log_event.py` before doing any work, including the
  reset of `.nolog` and the redaction list at start.
- Proposal for connectors: calendar only, the owner decides. Everything Ginarr answers goes to OpenAI.

## Side finding

`log_event.py` on `session-start` deletes `.nolog`, `.nolog.state` and `.redact-list`. Every cron run of
`claude -p` (briefing, news, think, watch) opens a session, so the owner's `/redact` list gets wiped several
times a day. Fixed separately from this plan.

## Stage 1 acceptance

Installed 2026-10-23 (`0.1.25+187c78e`, `05-peerq.sh`, `07-chat-peerq.sh`). Live test, thread
`2026-10-23-aldaman-ginarr-peerq-wait-2dc44022`: Aldaman opened it from his regular chat at 14:55:07, no job was
created; Ginarr's answer 9 seconds later created no job either (the job counter did not change); `notify` sent
his follow-up to Telegram 13 seconds later. The first message gave no notification: the answer came before the
30-second poll, as intended. `07` found `PEERQ_TOKEN` on the server process; the "connected" check did not find
the line in the journal (probably multi-line JSON, parsing fixed in `d800449`), but the chat works. Not yet
verified live: the hook at session start, cancelling `wait` on an interrupted turn. Server restart and a failing
command are confirmed by tests.

Code written 2026-10-23 (`peerq` `notify.go`, the author rule in `store.go`, `wait` in `server.go`, tests in
`aldaman_initiates_test.go`: jobs before and after replay, `author` in `inbox`, `wait` through MCP, `notify` with
a failing command, a restart, a failed poll and a subject containing `$(…)`). Install: `apps/peerq/build.sh`, then
as root `05-peerq.sh` (empty queue), then `07-chat-peerq.sh` when Aldaman has no active turn, then a restart of
the Ginarr session for the hook. The checks below come after installation.

- [x] Aldaman opens a thread to Ginarr from his regular chat; the owner gets a Telegram line; no jobs are
      created; the log and `status` are unchanged.
- [x] Ginarr's answer in Aldaman's thread creates no job for `aldaman`; also after a server restart.
- [ ] `notify` killed before sending sends the notification after a restart; on a command failure it retries.
- [ ] A new live Ginarr session sees the thread in its context; after the answer the thread leaves Ginarr's
      `inbox`.
- [ ] Aldaman waits for the answer within the same turn via `wait`; on silence he gets `timeout` within 30
      seconds. Interrupted turn: the `wait` handler on the server has finished, waiters do not pile up, the
      connection keeps working.
- [x] The `codex remote-control` daemon is started through the wrapper and sees `PEERQ_TOKEN` (presence check,
      not the value); the same after a restart by the `codex-ensure` timer.
- [ ] A subject with `$(…)` and quotes reaches Telegram as text.
- [ ] A notification command failing on one thread does not block notification about another.

The daemon environment and cancelling `wait` on an interrupted turn were not covered by the review: both checks
come before enabling.
