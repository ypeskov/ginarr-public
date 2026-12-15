# ginarr-bot.sh

Entrypoint for the Ginarr Claude Code process. Launched into a tmux session named `ginarr`.

## Behaviour

1. Sets `HOME`, `PATH`, and `TELEGRAM_STATE_DIR` (`…/Ginarr/.claude/channels/telegram` — project-local, so Ginarr can coexist with other bots that have their own state dir and bot token).
2. Sources `.claude/.env` with `set -a`, so any variables defined there (notably `GINARR_VAULT_ROOT`) are exported and inherited by the child Claude Code process and its hooks.
3. Exports `PEERQ_TOKEN` from `~/.config/peerq/token` when the file exists, for the `peerq` MCP server in `.mcp.json` ([peerq.md](../peerq.md)).
4. `cd` into the project directory.
5. Execs Claude Code with `--permission-mode bypassPermissions --dangerously-skip-permissions`, `--channels plugin:telegram@claude-plugins-official --name Ginarr --remote-control Ginarr`, and no `--resume` / `--continue`; `--plugin-dir` and `plugin:peerq-channel@inline` are added when the channel allowlist permits it (see "Peer-queue channel").

## Always a fresh conversation

Since 2026-11-25 every start is a new conversation (owner's decision). The launcher used to resume the main session (`--resume` of an id the watchdog pinned in `logs/main.sid`, then the newest non-spare transcript, then `--continue`), and that machinery is gone. Why:

- The owner runs `/clear` many times a day (nine new main session ids on 2026-11-25 by 10:42 UTC), while real restarts are rare, so a resume almost never rescued a live conversation and usually brought back context from the last `/clear`, often stale.
- The transcript records the Remote Control session (`bridge-session` line), and `--resume` carried it over: from 2026-10-21 to 2026-11-22 the main session stayed attached to one remote session through 102 transcripts and about 139k events, and Claude Desktop sometimes showed a month-old part of that history until reloaded with Cmd+R. The one-shot `logs/fresh-start` flag that worked around it is gone too. `/clear` still keeps the remote session within one process lifetime.
- Plain `--continue` picks the newest transcript in the project, which can be a spare's ([spawn-spare.sh](spawn-spare.md) shares the directory): on 2026-10-09 a watchdog restart resumed a spare's chat as the main session and looped.

Earlier context comes from the vault on request: [recent-context.py](recent-context.md) prints the last turns of the main session from the day logs, and the `recall` skill runs it when the owner asks to pick up the conversation. The display name is passed on the command line (`--name Ginarr --remote-control Ginarr`) because a `/rename` lives only in the transcript; it reached Claude Desktop on a fresh start (observed 2026-11-22).

Before `exec claude` the launcher exports `GINARR_MAIN_PID=$$`; after `exec` that is the bot's own PID, which `log_event.py` uses to reset `/nolog` and the `/redact` list on the bot's start only (see [log_event.md](log_event.md)). The `peerq channel` server uses the same value: it pushes Aldaman's threads only when its parent PID equals it ([peerq.md](../peerq.md) → "Threads Aldaman opens").

## Peer-queue channel

The `peerq-channel` plugin ([`.claude/plugins/peerq-channel`](../../.claude/plugins/peerq-channel), it runs `/usr/local/bin/peerq channel`) pushes Aldaman's threads into this session ([peerq.md](../peerq.md) → "Threads Aldaman opens"). The launcher adds `--plugin-dir <repo>/.claude/plugins/peerq-channel` and `plugin:peerq-channel@inline` next to Telegram in `--channels` only when both hold:

- `/usr/local/bin/peerq channel </dev/null` exits 0 (the installed binary has the command; an older one prints usage and exits 2);
- `/etc/claude-code/managed-settings.json` (`GINARR_MANAGED_SETTINGS` overrides the path, for tests) parses, has `channelsEnabled: true` and lists `{"marketplace": "inline", "plugin": "peerq-channel"}` in `allowedChannelPlugins`, as [`08-channel-allowlist.sh`](aldaman-setup.md) writes it.

Otherwise the exec line is the old one, Telegram only. Why the gate: Claude Code allows a channel plugin outside Anthropic's built-in list only through that root-owned allowlist; `--dangerously-load-development-channels` asks for confirmation at every start (seen three times in a row, 2026-10-23) and would hang a watchdog restart. An unlisted plugin in `--channels` does not block startup either (two starts in a throwaway session: a warning line, no dialog, the session runs), so the gate only keeps a channel that cannot deliver from polling for nothing. Checked on a copy of the script: the plugin is added with a valid allowlist and left out with an allowlist without it, a broken or missing file, or the old `peerq`.

## Why `.env` sourcing lives here

All scripts invoked from the bot (write-path hooks in particular) need `GINARR_VAULT_ROOT`. Loading `.env` once at process start centralises the config; no wrapper or hook has to read the file itself.

## Invocation

Not run by the user directly. Normally invoked by `ginarr-watchdog.sh`:

```bash
tmux new-session -d -s ginarr "$SCRIPT_DIR/ginarr-bot.sh"
```

For a manual restart without waiting for the watchdog (from any terminal):

```bash
tmux kill-session -t ginarr 2>/dev/null
tmux new-session -d -s ginarr ~/Ginarr/.claude/scripts/ginarr-bot.sh
```
