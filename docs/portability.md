# Claude Code coupling

Inventory of everything in this repo that depends on Claude Code (CC) or on the claude.ai account, and what a different runtime would need to adapt. No migration is planned; this file exists so the coupling stays visible and does not grow by accident.

The data layer (the Auto-Wiki vault: Markdown + JSONL) has no runtime dependency and is out of scope here. So are the pure-Python scripts under `.claude/skills/*/scripts/` and `tools/`, which import no LLM SDK.

**Update rule.** When a change adds, removes, or changes a CC-specific dependency (a hook, a `claude` CLI call, an MCP tool name, a CC env var, an account-level skill or connector), update this file in the same commit.

## 1. Hooks: the memory write path

The most important coupling: if the hooks stop firing, nothing reaches `logs/`, and every downstream skill (summaries, entity pages) starves.

| What | Where | Adapt |
|---|---|---|
| Hook wiring (`UserPromptSubmit`, `Stop`, `SessionStart`, `SessionEnd`, `PreToolUse`) | `.claude/settings.json` | Map the new runtime's lifecycle events onto the same four write-path events and one pre-tool gate. |
| CC hook JSON on stdin (`prompt`, `last_assistant_message`, `transcript_path`, `session_id`, `tool_input`) | `log_event.py`, `pre_tool_denylist.py` | Write an input adapter; keep the output side unchanged. |
| `PreToolUse` matcher on CC tool names (`Read`, `Edit`, `Write`, `Bash`, `NotebookEdit`, `Grep`) and their `tool_input` fields (`file_path`, `notebook_path`, `command`, `path`, `glob`) | `.claude/settings.json`, `pre_tool_denylist.py` | Rename the matcher and field lookups to the new runtime's file-reading tools. |
| Transcript walk-back to recover earlier text blocks of a turn | `log_event.py`, see [hooks.md](hooks.md) §"Assistant text extraction" | CC-specific workaround. Not needed if the runtime hands over the full turn text. |
| Session tag `meta.session`: the closest process named `claude` above the hook, compared with `GINARR_MAIN_PID`, and its command line read for CC flags `-p` / `--print` (headless) and `--remote-control ginarr-spare-N` (spare) | `log_event.py`, see [scripts/log_event.md](scripts/log_event.md) §"Session tag" | Process name and CLI flags of the new runtime; the tag values and `recent-context.py` stay. |
| Telegram `<channel …>` wrapper rewriting | `log_event.py`, see [scripts/log_event.md](scripts/log_event.md) | Depends on the CC Telegram plugin's message format; redo for whatever transport replaces it. |

Runtime-neutral and reusable as is: the JSONL event schema, `redactor.py`, the `/nolog` pause file, POSIX append, the never-block error policy.

## 2. Bot process and transport

| What | Where | Adapt |
|---|---|---|
| Interactive bot is a `claude` session with `--permission-mode bypassPermissions --dangerously-skip-permissions` in tmux | `ginarr-bot.sh`, `spawn-spare.sh` | Replace the launch command. |
| Watchdog finds the bot by `pgrep -x claude` and checks the Telegram plugin's health | `ginarr-watchdog.sh` | Process name and health probe. |
| Telegram via the CC `telegram` plugin (channel state in `.claude/channels/telegram/`, access via the `telegram:access` skill) | `.claude/channels/`, plugin | Needs a different Telegram bridge. |
| Spares disable the Telegram plugin through a `--settings` file with CC's `enabledPlugins` key; a plugin server that fails at start lands in CC's machine-wide `~/.claude/mcp-needs-auth-cache.json` and is then skipped by every new `claude` for a while | `spawn-spare.sh`, `.claude/scripts/spare-settings.json` | Disable the Telegram bridge in spare sessions by the new runtime's means. |
| Telegram tool names `mcp__plugin_telegram_telegram__reply` / `__react` hard-coded in skill bodies and `allowed-tools` | `calendar-digest`, `capture`, `draw`, `email-digest`, `weather`, the `/review` command | Search-and-replace once the new bridge exists. |
| Live session state read from CC's undocumented `~/.claude/sessions/<pid>.json`: `sessionId` (spare id sync after `/clear`; main-session pinning was dropped 2026-11-25) and `bridgeSessionId` (Remote Control bridge state); transcripts at `~/.claude/projects/<project>/<sid>.jsonl` | `ginarr-watchdog.sh`, `spawn-spare.sh` | Find the runtime's equivalent of a per-process session id, its transcript path and a bridge-up signal. |
| Ginarr ↔ Aldaman queue: project MCP server `peerq` (HTTP, bearer header from `${PEERQ_TOKEN:-}`) declared in `.mcp.json` and pre-approved via `enabledMcpjsonServers`; the reply wakes the session through a background `peerq wait` whose exit CC reports back | `.mcp.json`, `settings.json`, `ginarr-bot.sh`, [peerq.md](peerq.md) | Register the MCP server by the runtime's means; the queue itself is runtime-neutral (any MCP client, or the `peerq` CLI). |
| Threads Aldaman opened reach a new session through a `SessionStart` command hook whose stdout CC adds to the context | `settings.json` → `peerq_inbox_hook.py` | Any session-start context injection; otherwise call `peerq inbox` at the start of a session by convention. |
| `peerq channel`: a stdio MCP server speaking CC's channel contract (`capabilities.experimental["claude/channel"]`, `notifications/claude/channel` with `content` and `meta`, `instructions` in the `initialize` result, a pre-2026-07-28 protocol revision so CC keeps the notification path), packaged as the CC plugin `.claude/plugins/peerq-channel` and loaded by `ginarr-bot.sh` with `--plugin-dir` and `--channels plugin:peerq-channel@inline`; it pushes only when its parent PID equals `GINARR_MAIN_PID`, which relies on CC spawning stdio servers directly and on `ginarr-bot.sh` exec'ing `claude`; the session-start hook finds the main bot the same way | `apps/peerq/channel.go`, `.claude/plugins/peerq-channel/`, `ginarr-bot.sh`, `peerq_inbox_hook.py`, [peerq.md](peerq.md) | Any push of a message into a live session: another runtime's equivalent, or the existing fallbacks (Telegram line, session-start hook). |
| CC's machine-wide managed settings `/etc/claude-code/managed-settings.json` (root): `channelsEnabled` and `allowedChannelPlugins`, the only prompt-free way to load a non-Anthropic channel plugin in CC 2.1.300 (`--dangerously-load-development-channels` prompts at every start). The list replaces Anthropic's built-in channel allowlist for every `claude` on the machine, the separate Telegram bot's channel included, so it must name every channel plugin in use | `aldaman/08-channel-allowlist.sh`, `ginarr-bot.sh` (reads it to decide whether to add the plugin) | Drop the file with the runtime; nothing else reads it. |
| `SendUserFile` (CC tool that puts a file in front of the owner on another device) named in a skill body and in the `CLAUDE.md` working rule "Hand files over, never paths" for terminal and Remote Control delivery | `draw`, `CLAUDE.md` | Any file hand-off of the runtime; Telegram `reply` with `files` already covers the bot. |
| Statusline | `settings.json` → `statusline.sh` / `statusline.py` | CC UI feature; drop or port. |

## 3. Scheduled headless runs

Cron wrappers call `claude -p "<prompt or /skill>"` and rely on CC auth (`CLAUDE_CODE_OAUTH_TOKEN` from `~/.claude-oauth-token`, or the shared `~/.claude/.credentials.json`; see [configuration.md](configuration.md)).

Wrappers: `briefing.sh`, `email-digest.sh`, `ingest-and-weave.sh`, `lint-indexes.sh`, `news-digest.sh`, `pantry.sh`, `summarize-day.sh`, `think.sh` (called by `watch.sh`), `watch.sh`, `self-review.sh` (cron line not installed yet).

`email-digest.sh` pins `claude-sonnet-5-5`; `news-digest.sh` pins `claude-haiku-5-5`; `self-review.sh` pins `claude-opus-5-5` (override `SELF_REVIEW_MODEL`), passes its inputs as `key=value` arguments after the `/self-review --cron` slash command because the run gets no Bash, and in apply mode lets the agent `Edit` `CLAUDE.md` or a `SKILL.md`, which the wrapper then commits and pushes.

`login-expiry.sh` calls `claude auth status` (no agent run) and reads its `loginExpiresAt` field to nag the owner before the claude.ai sign-in ends, here and, optionally, on one more host (from a file a cron line there writes with the same command); another runtime drops it or reads its own login expiry ([scripts/login-expiry.md](scripts/login-expiry.md)).

`lint-wiki-reminder.sh` no longer calls `claude` (2026-10-22): it sends a static text through `tg_send.py` and the Bot API, so it is runtime-neutral.

Adapt: swap the binary, flags and auth. The scheduling itself is system cron and stays.

## 4. claude.ai connectors

Hosted MCP connectors tied to the claude.ai account, not to CC; a `setup-token` session does not even see them. A new runtime gets none of these.

| Connector | Used by | Data actually needed |
|---|---|---|
| Google Calendar (`list_calendars`, `list_events`) | `briefing`, `calendar-digest`, `think`, `watch` | Events for a date range across all calendars. |
| Gmail (`search_threads`, `get_thread`, `get_message`) | `think`, `watch` | Search by sender / subject, read message bodies. |

Adapt: self-hosted MCP servers or direct API calls from Python (`email-digest` already reads mail over IMAP itself).

The Gmail connector is read-only for Ginarr: its send and reply tools rewrite links into `google.com/url` redirects, so outgoing mail goes through [`send_mail.py`](scripts/send_mail.md) over SMTP (2026-12-03), which is runtime-neutral already.

## 5. Skills and agents

| What | Where | Adapt |
|---|---|---|
| `SKILL.md` format | `.claude/skills/*/` | agentskills.io format; portable in principle. |
| `allowed-tools` with CC tool names (`Bash(...)`, `Read`, `WebFetch`, `WebSearch`, `mcp__…`) | most skills | Rewrite per runtime's permission model. |
| Skill bodies that call the `Agent` tool / `subagent_type: worker` / `Skill` | several skills | Rename to the runtime's delegation primitive. |
| `mcp__chrome__*` browser tools | `watch`, `web-research` | Any browser automation MCP. |
| Chrome DevTools endpoint on `127.0.0.1:9222` (the bridge), used directly over CDP without MCP | `cdp_type.mjs` (secrets from `pass` into browser fields) | Runtime-neutral already: plain Node; needs only the bridge. |
| `chrome` MCP server registered at CC local scope (`~/.claude.json`, not in the repo; `claude mcp add` command in [skills/ginarr-browser-remote.md](skills/ginarr-browser-remote.md), step 8 in [install.md](install.md)) | `~/.claude.json` | Register `chrome-devtools-mcp` in the new runtime's MCP config. |
| Slash commands `/nolog`, `/redact`, `/review`, `/ginarr-new` | `.claude/commands/` | Command format of the new runtime. |
| `worker` subagent (Sonnet model ID, `effort`) | `.claude/agents/worker.md`, [agents/worker.md](agents/worker.md) | Intent is "cheap model for routine work"; redefine with the runtime's models. |
| `CLAUDE_CODE_SUBAGENT_MODEL` | `settings.json` env | Runtime-specific default-model setting. |
| `autoCompactWindow` (1M, overrides a server-side 600k cap) | `settings.json` | Runtime-specific auto-compaction threshold; set the new runtime's equivalent or drop. |
| `$CLAUDE_PROJECT_DIR` in hook commands | `settings.json` | Scripts self-locate already; only the hook commands use it. |
| Account skills live on claude.ai and reach this machine only as a synced copy under `~/.claude/skills/synced/` or, when packed as an account plugin, `~/.claude/plugins/synced/`. The cloud copy is the one that runs. | see rows below | Pull each one out of its source before leaving CC. |
| `ginarr-browser-remote` | Source in `skills/` at the repo root, uploaded by hand; identical to the cloud copy (checked 2026-10-15). | Install locally in the new runtime's skill directory. |
| Generated account skills: `orgfin-finance` (generated by the orgfin app, synced as an account plugin) and `kkal-tracker-food-log` (Kkal Tracker) | Not kept in this repo. `budget_rename.py`, `weekly_budget_roll.py` and `pantry.py` shell out to the synced orgfin client (`ORGFIN_CLIENT` overrides the path); `pantry` calls `kkal-tracker-food-log` by name after a meal is logged and otherwise reads Kkal Tracker over plain HTTP with `KCAL_API_KEY`. | Re-download from each app; point `ORGFIN_CLIENT` at the client. |

## 6. Project instructions

`CLAUDE.md` is loaded by CC as project memory. Most runtimes have an equivalent (`AGENTS.md` and similar); the content itself is runtime-neutral except the subagent-routing section.
