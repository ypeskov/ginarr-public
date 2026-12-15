# ginarr-watchdog.sh

Per-minute cron job that keeps the `ginarr` tmux session alive and the Telegram plugin healthy.

## Cron

```cron
* * * * * <repo>/.claude/scripts/ginarr-watchdog.sh
```

## Checks each tick

1. **`ginarr` session exists.** `tmux has-session -t =ginarr` — if absent, recreate via `ginarr-bot.sh` and exit early (next tick will check the rest).
2. **`obsidian-sync` is no longer nannied** (since 2026-11-21, when rclone bisync from cron replaced `ob sync`; see [vault-gdrive-sync.md](vault-gdrive-sync.md)). The heartbeat field `obsidian_sync_alive` stays and reports whether such a session exists, normally `0`.
3. **Plugin process alive.** Walks `pgrep -f "bun server.ts"` and keeps the one whose `/proc/<pid>/environ` contains `TELEGRAM_STATE_DIR=$STATE_DIR`. This isolates "our" bun from any sibling bots' bun on the same machine.
4. **Telegram API reachable.** `curl .../getMe` with the bot token. Recorded in the diagnostic log but does not drive restarts directly.
5. **Footer signal.** Captures the tmux pane tail and looks for `"N MCP server(s) failed"` — the visible marker that the plugin crashed.
6. **Remote-control bridge.** Identifies "our" `claude` PID by the same `TELEGRAM_STATE_DIR` env trick, then reads `~/.claude/sessions/<pid>.json` and looks at `bridgeSessionId`. Four states:
   - `up` — `"session_..."` value: the bridge to claude.ai is connected.
   - `down` — `null`: the bridge dropped mid-life and the CLI did not reconnect; web and mobile remote are dead until restart.
   - `missing` — the key is absent and the process is older than 180 s (`startedAt` in the same JSON). The CLI registers the bridge only at startup; a process that started while the claude.ai login was expired never gets the key, and a later `/login` does not register it retroactively. Observed 2026-09-15: after a reboot on an expired login the session ran 20 h with a valid login and no bridge, and the old watchdog treated the absent key as "unknown" and did nothing.
   - `starting` — key absent but the process is younger than 180 s; registration may still be in flight, not a failure.

### Exact session names

Every tmux target in the watchdog carries the `=` prefix (`=ginarr`, `=ginarr:` for pane commands). Without it, tmux falls back to prefix matching when no session has the exact name, so with the main session gone `ginarr` resolves to `ginarr-spare-N`. Found 2026-10-15: the main session was terminated during an upgrade, and three ticks later `tmux kill-session -t ginarr` killed `ginarr-spare-1`, the session that was driving the upgrade. The same fallback made `has-session -t ginarr` report a dead main session as alive while any spare ran. [spawn-spare.sh](spawn-spare.md) uses exact targets for the same reason.

## Restart policy

A failure (bun gone OR MCP-failure string in the footer OR remote-control bridge `down`/`missing`) increments a counter in `logs/mcp-fail-state`. After **3 consecutive failures** (three cron ticks in a row), the watchdog kills the `ginarr` tmux session; the next tick recreates it via `ginarr-bot.sh`, which starts a fresh conversation with a fresh bridge (no resume since 2026-11-25, see [ginarr-bot.md](ginarr-bot.md)). Recovery clears the counter. The `obsidian-sync` session has no plugin-health logic — it's just respawned if the tmux session is gone.

### Bridge restart backoff

A restart cannot fix an expired claude.ai login — only the owner running `/login` inside the `ginarr` tmux session can. To avoid restarting into the same dead login every 4 minutes, a bridge-triggered kill touches `logs/bridge-restart-marker`. While that marker is younger than **30 minutes**, further bridge failures do not kill the session; instead the watchdog sends one Telegram DM to the owner (deduplicated for 1 hour via `logs/bridge-alert-marker`):

```
[ginarr] remote-control bridge missing and a restart did not fix it. claude.ai login is probably expired: run /login in tmux session ginarr, the watchdog will then restart the session to re-register the bridge.
```

Once the owner has logged in, the next 3-tick failure window (after the backoff expires, or immediately if it already has) restarts the session, and the fresh process registers the bridge. Both markers are removed the first tick the bridge reads `up`. Bun-gone and MCP-footer failures are not subject to the backoff.

### Restart loop with the plugin never starting

A restart also cannot help when Claude Code itself skips the Telegram plugin at startup. CC records a plugin server that failed to start in the machine-wide `~/.claude/mcp-needs-auth-cache.json` and leaves it out of every `claude` started shortly afterwards. The session then comes up healthy except for the plugin, the bun check fails three ticks in a row, and the watchdog restarts into the same skip. The symptom is `plugin dead (bun process gone)` cycles with no new file under `~/.cache/claude-cli-nodejs/<project>/mcp-logs-plugin-telegram-telegram/` after each restart. The fix is to remove the `plugin:telegram:telegram` key from that file; the next restart loads the plugin. Seen on the sibling Telegram bot on 2026-10-15, poisoned by a spare whose plugin failed for lack of a token; spares now disable the plugin instead (see [spawn-spare.md](spawn-spare.md)). Any manual `claude` run with an empty `TELEGRAM_STATE_DIR`, including `claude mcp list`, poisons the cache the same way.

Test runs belong in a scratch directory, never in this repo or the sibling bot's directory. A `claude` started there writes a transcript to that project, and a launcher that falls back to the newest transcript (the sibling bot's `--continue`; compare step 2 of [ginarr-bot.sh](ginarr-bot.md)) resumes the empty test session instead of the bot's conversation. That also happened on 2026-10-15.

## Shared heartbeat (cross-bot liveness)

Each tick the watchdog also publishes Ginarr's liveness to `~/shared/ginarr/last-seen.txt` so the sibling bot (an OpenClaw-based Telegram bot) can detect a silent peer and alert the owner. Format is plain `key=value` lines, written atomically via `*.tmp` + `mv`:

```
ts_utc=2026-05-12T06:03:24Z
tmux_session=ginarr
tmux_alive=1
obsidian_sync_alive=1
note=
```

The `note=` field is a controlled enum so the peer can react contextually. Currently emitted values:

- *(empty)* — normal operation.
- `ingest_running` — `ingest-and-weave.sh` is running; vault writes may race a peer's read.
- `restarting_ginarr` — `ginarr` tmux session was just respawned this tick; the next tick will reflect the recovered state.

Reserved for future emission (declared in the cross-bot contract but not yet detected): `consolidation_run`, `obsidian_sync_lag=N`.

### Peer-down alert

After publishing its own heartbeat, the watchdog reads `~/shared/openclaw/last-seen.txt`. If the peer's `ts_utc` is older than **10 minutes**, it sends one Telegram DM to the owner via Ginarr's own bot token:

```
[ginarr] peer openclaw down for Xm. Last seen <ts>.
```

A marker file at `~/shared/ginarr/alerted-about-openclaw.txt` suppresses repeats within 1 hour. The marker is cleared the moment the peer's heartbeat freshens. If the peer file has **never existed**, no alert is sent — the channel is still bootstrapping and a "never seen" state is not the same as a "previously alive, now silent" state.

The owner's chat_id is hardcoded as the single entry from `.claude/channels/telegram/access.json`'s `allowFrom` list — the bot only ever talks to its one owner.

## Logs

- `.claude/scripts/logs/watchdog.log` — human-readable history of decisions (now also records peer-down alerts and recoveries).
- `.claude/scripts/logs/watchdog-diag.log` — single-line diagnostic snapshot, overwritten every tick. The `bridge=` field shows `up`, `down`, `missing`, `starting`, or `unknown` (no session JSON found).
- `.claude/scripts/logs/bridge-restart-marker`, `.claude/scripts/logs/bridge-alert-marker` — backoff and alert-dedup markers, see "Bridge restart backoff".

Both paths are gitignored. `~/shared/` lives outside the repo and is not version-controlled.
