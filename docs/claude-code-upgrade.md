# Upgrading Claude Code

How the `claude` binary on the server is upgraded and rolled back, and the traps met on the 2.1.280 → 2.1.300 upgrade (2026-10-15).

## Mechanics

- Auto-update is off on purpose: `DISABLE_AUTOUPDATER=1` in `~/.claude/settings.json` (user scope), so a version change never lands under a running bot unannounced.
- `claude update` downloads the new version into `~/.local/share/claude/versions/<version>` and repoints the symlink `~/.local/bin/claude` at it. Older versions stay on disk.
- Running processes keep the old version until they restart. The binary is shared by every `claude` of the bot's Linux user: the Ginarr main session, spares, the Telegram bot, and cron `claude -p` runs. The Telegram bot picks up the new version on its next restart whether or not it was restarted deliberately.
- **Rollback** is one command, no download: `ln -sfn ~/.local/share/claude/versions/<old> ~/.local/bin/claude`, then restart the affected sessions.

## Procedure

1. Run `claude update`, then restart the sessions one by one: the Telegram bot first (most fragile), then the Ginarr main session (`kill -TERM` its PID; the [watchdog](scripts/ginarr-watchdog.md) recreates it and `ginarr-bot.sh` starts a fresh conversation; say so before killing it mid-conversation), spares last (start a fresh one with `/ginarr-new`, kill the old one).
2. After each restart check: `version`, `sessionId` and `bridgeSessionId` in `~/.claude/sessions/<pid>.json`; a live bun Telegram process whose `TELEGRAM_STATE_DIR` is the bot's own; no `plugin:telegram:telegram` key in `~/.claude/mcp-needs-auth-cache.json` (see the watchdog's "Restart loop with the plugin never starting").
3. Before restarting a bot that starts with `--continue` (the Telegram bot), make sure the newest transcript in its project directory is its own conversation. Test `claude` runs in the bot's project directory leave empty transcripts that `--continue` then picks up; run tests only in a scratch directory.

## Driving the upgrade from a session

The session that runs the procedure must survive it. A spare is the natural driver, since the main session is restarted midway, but on 2026-10-15 the spare was killed by the watchdog: with the main session gone, `tmux kill-session -t ginarr` prefix-matched `ginarr-spare-1`. Fixed in commit `7073374` (exact `=` targets). Spares are still not supervised: if the driver dies, nothing brings it back, and the restarts after that point have to be finished by hand. Running the steps from a plain SSH shell avoids the question entirely.

## 2.1.325 → 2.1.335 (2026-12-03)

- Reason: skills served by MCP servers (public beta) need 2.1.331 or later. On 2.1.335 a claude.ai connector's skill shows in `/skills` as `claude_ai_<Connector>:<skill>` (source `mcp`) next to the account-synced copy. They do not load in `claude -p`, so cron runs never see them.
- The first interactive start on the new version opens a one-time "Autocompact now defaults to 400k tokens" dialog that waits for Enter or Esc. It was dismissed with Esc in a throwaway session in a scratch directory; if a bot restarted by the watchdog sits silent after an upgrade, look at its pane for a dialog like this.
- Only the binary was switched. The sessions running at that moment (main, spare, the Telegram bot) stayed on 2.1.325 until their next restart.
