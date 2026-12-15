# spawn-spare.sh

Starts, lists, and kills **spare Ginarr sessions**: on-demand Claude Code sessions in this repo with Remote Control enabled. They let the owner work with Ginarr (vault, project skills) from the claude.ai web or mobile app without interrupting the main `ginarr` session, and while the main session is busy or down.

The vault never leaves the server: a spare is a local process, and only the owner's Anthropic account can drive it over Remote Control. This was chosen over a remote MCP connector to the vault as the security-versus-convenience trade-off: the cost is that vault access exists only inside Ginarr sessions, not in arbitrary claude.ai chats.

## Usage

```bash
spawn-spare.sh spawn        # start ginarr-spare-N (lowest free N); prints "<name> bridge=up"
spawn-spare.sh list         # "<name> idle=<min>m bridge=<state>" per spare
spawn-spare.sh kill <name>  # kill one spare
spawn-spare.sh kill all     # kill every spare
spawn-spare.sh sync         # record ids changed by /clear, prune spare.lock (cron)
```

Exit codes for `spawn`: 0 bridge up, 1 refused (limit reached) or the session died during startup, 2 session running but the bridge did not come up within `BRIDGE_WAIT_S`.

## How a spare runs

- Detached tmux session `ginarr-spare-N` in the repo root, always addressed with an exact target (`=ginarr-spare-N`) so `ginarr-spare-1` never resolves to `ginarr-spare-10`; the tmux server, not the caller, is its parent, so the caller returns at once and may restart without affecting it.
- `claude --permission-mode bypassPermissions --dangerously-skip-permissions --settings .claude/scripts/spare-settings.json --session-id <uuid> --remote-control ginarr-spare-N`. No `--continue`: every spare starts with a fresh context. The repo's env file is sourced, as in [ginarr-bot.sh](ginarr-bot.md), so hooks see `GINARR_VAULT_ROOT`.
- **No Telegram.** No `--channels`, and [`spare-settings.json`](../../.claude/scripts/spare-settings.json) sets `enabledPlugins` → `telegram@claude-plugins-official: false`, so the plugin's server never starts in a spare. Until 2026-10-15 the plugin started and exited for lack of a token; that is not harmless: Claude Code records a failed plugin server in the machine-wide `~/.claude/mcp-needs-auth-cache.json` and skips it when any `claude` starts shortly afterwards. The sibling Telegram bot restarted six minutes after a spare was spawned and came up without Telegram, and the [watchdog](ginarr-watchdog.md) could not fix it by restarting. The cure was removing the `plugin:telegram:telegram` key from that file. `TELEGRAM_STATE_DIR` still points at the empty `.claude/channels/spare-no-telegram/` as a backstop: should the plugin start anyway, it finds no token instead of polling the main bot's. The distinct value also keeps [ginarr-watchdog.sh](ginarr-watchdog.md) from mistaking a spare for the main session, since it identifies its processes by `TELEGRAM_STATE_DIR`. Talking to a spare over Telegram would need a bot of its own: one bot token allows one poller, and the main session holds Ginarr's.
- The session UUID is stored as the tmux user option `@sid`, so the transcript `~/.claude/projects/<project>/<uuid>.jsonl` is known exactly. `/clear` switches the process to a new session id and a new transcript, so the spawn-time UUID goes stale (found 2026-10-15: a spare in active use showed as idle). `list` and `sync` therefore read the live id from `~/.claude/sessions/<pid>.json` (`sessionId`) first; when it differs from `@sid`, they update `@sid`, add the new id to `spare.lock`, and log `sid <name> now <uuid>`.

## Limits and cleanup

- `MAX_SPARES=3` concurrent spares; `spawn` refuses beyond that and prints the running spares to stderr, most idle first, so the caller can ask the owner which one to kill.
- **No automatic killing.** A spare lives until the owner (or a session acting on his explicit go-ahead) kills it. An earlier `reap` cron killed spares idle for an hour; it was dropped: a Claude process costs 350-500 MB, three spares fit comfortably in RAM, and being cut off from a context he meant to return to cost more than the memory.
- **Deleting a spare in the claude.ai client does not end it.** It only drops the bridge (the pane shows "Remote Control disconnected … code 4090", `list` shows `bridge=down`); the local process keeps its slot until killed. The owner ends a spare by telling it "kill your session" before deleting it in the client (two such zombies once filled the limit).
- **Idle time** shown by `list` is the age of the last assistant message in the transcript; before the first message the tmux creation time counts. The transcript mtime is not used: housekeeping entries such as a `/compact` or bridge records rewrite the file without any conversation (2026-10-11).
- **Id sync:** `sync` follows ids changed by `/clear` into `spare.lock` and prunes dead lines, so a restart of the main session never resumes a spare's transcript. It kills nothing. Runs from its own cron line, deliberately independent of the watchdog:

  ```
  */5 * * * * <repo>/.claude/scripts/spawn-spare.sh sync
  ```

- Spares are not supervised or restarted: a dead spare is simply spawned again.
- Bridge state comes from `~/.claude/sessions/<pid>.json` (`bridgeSessionId`), the same signal the watchdog uses for the main session.

## Callers

Anything running as the same user: the owner via the [`/ginarr-new`](../skills/ginarr-new.md) slash command or from a terminal, the main Ginarr session, or the sibling Telegram bot on request, so a spare can be started while Ginarr itself is busy.

## Logs

`.claude/scripts/logs/spare.log` (gitignored): one line per spawn, kill, and id change.

`.claude/scripts/logs/spare.lock` (gitignored): one line per session id a **running** spare has used, `<sid>\t<name>\t<first_seen_utc>`; a spare that ran `/clear` has several lines, and the old ones stay because the earlier transcript is a spare's chat too. Written on `spawn` and by the id sync in `list` / `sync`; lines whose tmux session is gone are pruned by `kill`, `sync`, and `list`. [ginarr-bot.sh](ginarr-bot.md) and [ginarr-watchdog.sh](ginarr-watchdog.md) read it so a spare's transcript is never resumed or pinned as the main conversation.
