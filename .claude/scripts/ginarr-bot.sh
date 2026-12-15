#!/bin/bash
# Ginarr Claude Code bot launcher — runs in tmux under the ginarr session.
# Points the Telegram plugin at the project-local state dir so Ginarr and
# OpenClaw can coexist with separate bot tokens.
#
# Linux + Telegram + claude.ai-subscription infra. Not used on macOS forks
# without a Telegram bridge or under API-key-only billing (remote-control
# requires claude.ai OAuth).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"
export TELEGRAM_STATE_DIR="$REPO_ROOT/.claude/channels/telegram"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [[ -f "$ENV_FILE" ]]; then
    set -a
    # shellcheck disable=SC1090
    source "$ENV_FILE"
    set +a
fi

# peer-queue bearer token for the `peerq` MCP server in .mcp.json and the
# `peerq` CLI (docs/peerq.md). Absent until 05-peerq.sh has run.
if [[ -z "${PEERQ_TOKEN:-}" && -r "$HOME/.config/peerq/token" ]]; then
    PEERQ_TOKEN=$(<"$HOME/.config/peerq/token")
    export PEERQ_TOKEN
fi

cd "$REPO_ROOT"

# Always a fresh conversation: no --resume / --continue.
# The owner runs /clear many times a day, so a resume brought back stale
# context, the Remote Control session recorded in the transcript (a month-old
# history in Claude Desktop), and once a spare's chat (2026-10-09). Earlier
# context comes from the vault log on request: recent-context.py.

# Peer-queue channel (docs/peerq.md, "Threads Aldaman opens"): the plugin in
# .claude/plugins/peerq-channel runs `peerq channel`, which pushes Aldaman's
# threads into this session. Claude Code loads a non-Anthropic channel
# plugin without a prompt only when root-owned managed settings allow it
# (aldaman/08-channel-allowlist.sh); --dangerously-load-development-channels
# would ask for confirmation at every start and hang a watchdog restart. So
# the plugin is added only when the allowlist names it and the installed
# peerq has the channel command; otherwise the bot starts as before.
MANAGED_SETTINGS="${GINARR_MANAGED_SETTINGS:-/etc/claude-code/managed-settings.json}"
CHANNELS=(plugin:telegram@claude-plugins-official)
PLUGIN_ARGS=()
if /usr/local/bin/peerq channel </dev/null >/dev/null 2>&1 &&
   python3 - "$MANAGED_SETTINGS" 2>/dev/null <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
want = {"marketplace": "inline", "plugin": "peerq-channel"}
sys.exit(0 if d.get("channelsEnabled") is True and want in (d.get("allowedChannelPlugins") or []) else 1)
PY
then
    CHANNELS+=(plugin:peerq-channel@inline)
    PLUGIN_ARGS=(--plugin-dir "$REPO_ROOT/.claude/plugins/peerq-channel")
fi

# The main bot is this very PID after exec. log_event.py resets /nolog and
# the /redact list only when this process starts, never on cron, spare or
# owner sessions, /clear or compaction (2026-10-23).
export GINARR_MAIN_PID=$$

# --plugin-dir: the peerq-channel plugin, when allowed (see above)
# --channels: Telegram (plugin reads TELEGRAM_STATE_DIR), plus peerq-channel when allowed
# --name / --remote-control Ginarr: a fixed display name in the picker and in
#   Claude Desktop. It used to come only from a /rename record inside the
#   resumed transcript, so a fresh start fell back to the default name.
exec claude --permission-mode bypassPermissions --dangerously-skip-permissions \
            "${PLUGIN_ARGS[@]}" --channels "${CHANNELS[@]}" \
            --name Ginarr --remote-control Ginarr
