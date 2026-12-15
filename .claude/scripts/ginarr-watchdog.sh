#!/bin/bash
# Watchdog — keeps the Ginarr claude tmux session alive and its Telegram plugin healthy.
# Identifies *its own* bun process by TELEGRAM_STATE_DIR in /proc/<pid>/environ, so it
# cannot be confused with OpenClaw's bun when both bots run in parallel.
# Cron: * * * * * (every minute)
#
# Linux-only: uses /proc/<pid>/environ. Telegram-specific infra; not used on
# macOS forks without a Telegram bridge.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

SESSION="ginarr"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
SCRIPT_DIR="$REPO_ROOT/.claude/scripts"
LOG="$SCRIPT_DIR/logs/watchdog.log"
DIAG_LOG="$SCRIPT_DIR/logs/watchdog-diag.log"
MCP_STATE="$SCRIPT_DIR/logs/mcp-fail-state"
# Bridge-restart backoff: touched when the session is killed because of the
# remote-control bridge. While younger than BRIDGE_BACKOFF_S the watchdog will
# not kill the session again for a bridge reason — a restart cannot fix an
# expired claude.ai login, only the owner running /login can.
BRIDGE_RESTART_MARKER="$SCRIPT_DIR/logs/bridge-restart-marker"
BRIDGE_ALERT_MARKER="$SCRIPT_DIR/logs/bridge-alert-marker"
BRIDGE_BACKOFF_S=1800
BRIDGE_ALERT_DEDUP_S=3600
BRIDGE_STARTUP_GRACE_S=180
mkdir -p "$(dirname "$LOG")"

# Cross-bot liveness channel (see docs/scripts/ginarr-watchdog.md "Shared heartbeat").
SHARED_SELF="$HOME/shared/ginarr"
SHARED_PEER="$HOME/shared/openclaw"
HEARTBEAT_FILE="$SHARED_SELF/last-seen.txt"
ALERT_MARKER="$SHARED_SELF/alerted-about-openclaw.txt"
PEER_NAME="openclaw"
OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
mkdir -p "$SHARED_SELF"

write_heartbeat() {
    local tmux_alive="$1" obs_alive="$2" note="$3"
    {
        echo "ts_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
        echo "tmux_session=$SESSION"
        echo "tmux_alive=$tmux_alive"
        echo "obsidian_sync_alive=$obs_alive"
        echo "note=$note"
    } > "$HEARTBEAT_FILE.tmp" && mv "$HEARTBEAT_FILE.tmp" "$HEARTBEAT_FILE"
}

# 1. Ensure tmux session exists
if ! tmux has-session -t "=$SESSION" 2>/dev/null; then
    echo "$(date -u) — $SESSION dead, restarting" >> "$LOG"
    tmux new-session -d -s "$SESSION" "$SCRIPT_DIR/ginarr-bot.sh"
    echo "$(date -u) — $SESSION created" >> "$LOG"
    rm -f "$MCP_STATE"
    OBS_ALIVE_FAST=0
    tmux has-session -t =obsidian-sync 2>/dev/null && OBS_ALIVE_FAST=1
    write_heartbeat 0 "$OBS_ALIVE_FAST" "restarting_ginarr"
    exit 0
fi

# 1b. The obsidian-sync session is no longer nannied: since 2026-11-21 the
# vault is synced with Google Drive by vault-gdrive-sync.sh (cron), and
# `ob sync` is retired. The heartbeat field stays, reporting 0.
OBS_ALIVE=0
tmux has-session -t =obsidian-sync 2>/dev/null && OBS_ALIVE=1

# 2. Find *our* bun process (the one whose env points at our STATE_DIR)
BUN_PID=""
for p in $(pgrep -f "bun server.ts" 2>/dev/null); do
    if [ -r "/proc/$p/environ" ] && \
       tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | grep -qx "TELEGRAM_STATE_DIR=$STATE_DIR"; then
        BUN_PID=$p
        break
    fi
done

BUN_ALIVE="no"
[ -n "$BUN_PID" ] && BUN_ALIVE="yes(pid=$BUN_PID)"

# 3. Check Telegram API reachability with our token
BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
API_OK="unknown"
if [ -n "$BOT_TOKEN" ]; then
    if curl -s --max-time 5 "https://api.telegram.org/bot${BOT_TOKEN}/getMe" | grep -q '"ok":true'; then
        API_OK="yes"
    else
        API_OK="no"
    fi
fi

# 4. Check tmux footer for a visible MCP-failure indicator
FOOTER=$(tmux capture-pane -t "=$SESSION:" -p 2>/dev/null | tail -3)
MCP_FAIL_VISIBLE="no"
if echo "$FOOTER" | grep -qE "[0-9]+ MCP server[s]? failed"; then
    MCP_FAIL_VISIBLE="yes"
fi

# 5. Check remote-control bridge to claude.ai. The session JSON at
# ~/.claude/sessions/<pid>.json carries "bridgeSessionId":"session_..." while
# the bridge is connected, and "bridgeSessionId":null after it drops. The CLI
# does not auto-reconnect, so a null here means the web/mobile remote is dead.
# If the key is absent altogether, the CLI never registered the bridge in this
# process — it started while the claude.ai login was expired, and a later
# /login does not register retroactively (observed 2026-09-15: 20 h with a
# valid login and no bridge). Absent key after the startup grace period counts
# as "missing" and is treated like "down".
CLAUDE_PID=""
for p in $(pgrep -x claude 2>/dev/null); do
    if [ -r "/proc/$p/environ" ] && \
       tr '\0' '\n' < "/proc/$p/environ" 2>/dev/null | grep -qx "TELEGRAM_STATE_DIR=$STATE_DIR"; then
        CLAUDE_PID=$p
        break
    fi
done

BRIDGE_STATE="unknown"
if [ -n "$CLAUDE_PID" ]; then
    SESSION_JSON="$HOME/.claude/sessions/${CLAUDE_PID}.json"
    if [ -r "$SESSION_JSON" ]; then
        if grep -q '"bridgeSessionId":"session_' "$SESSION_JSON"; then
            BRIDGE_STATE="up"
        elif grep -q '"bridgeSessionId":null' "$SESSION_JSON"; then
            BRIDGE_STATE="down"
        else
            STARTED_MS=$(grep -o '"startedAt":[0-9]*' "$SESSION_JSON" | head -1 | cut -d: -f2)
            PROC_AGE_S=$(( $(date -u +%s) - ${STARTED_MS:-0} / 1000 ))
            if [ -n "$STARTED_MS" ] && [ "$PROC_AGE_S" -lt "$BRIDGE_STARTUP_GRACE_S" ]; then
                BRIDGE_STATE="starting"
            else
                BRIDGE_STATE="missing"
            fi
        fi
    fi
fi

# Diagnostic snapshot (overwritten each run)
{
    echo "$(date -u) bun=$BUN_ALIVE api=$API_OK mcp_fail_visible=$MCP_FAIL_VISIBLE bridge=$BRIDGE_STATE claude_pid=${CLAUDE_PID:-none}"
    echo "  footer: $(echo "$FOOTER" | tr '\n' '|' | cut -c1-300)"
} > "$DIAG_LOG"

# 6. Decision logic — accumulate failures, restart after 3 minutes
PLUGIN_DEAD="no"
REASON=""
if [ "$BUN_ALIVE" = "no" ]; then
    PLUGIN_DEAD="yes"
    REASON="bun process gone"
elif [ "$MCP_FAIL_VISIBLE" = "yes" ]; then
    PLUGIN_DEAD="yes"
    REASON="MCP fail visible in footer"
elif [ "$BRIDGE_STATE" = "down" ] || [ "$BRIDGE_STATE" = "missing" ]; then
    PLUGIN_DEAD="yes"
    REASON="remote-control bridge $BRIDGE_STATE"
fi

if [ "$PLUGIN_DEAD" = "yes" ]; then
    if [ -f "$MCP_STATE" ]; then
        FAIL_COUNT=$(cat "$MCP_STATE")
        FAIL_COUNT=$((FAIL_COUNT + 1))
    else
        FAIL_COUNT=1
    fi
    echo "$FAIL_COUNT" > "$MCP_STATE"
    echo "$(date -u) — plugin dead ($REASON, $FAIL_COUNT/3)" >> "$LOG"

    if [ "$FAIL_COUNT" -ge 3 ]; then
        HOLD_OFF="no"
        case "$REASON" in
            "remote-control bridge"*)
                if [ -f "$BRIDGE_RESTART_MARKER" ]; then
                    MARKER_AGE=$(( $(date -u +%s) - $(stat -c %Y "$BRIDGE_RESTART_MARKER" 2>/dev/null || echo 0) ))
                    [ "$MARKER_AGE" -lt "$BRIDGE_BACKOFF_S" ] && HOLD_OFF="yes"
                fi
                ;;
        esac
        if [ "$HOLD_OFF" = "yes" ]; then
            # A bridge restart within the last BRIDGE_BACKOFF_S did not bring
            # the bridge back: the claude.ai login is almost certainly expired.
            # Restarting again is pointless — tell the owner instead.
            if [ "$FAIL_COUNT" -eq 3 ]; then
                echo "$(date -u) — $REASON after a recent bridge restart, holding off ${BRIDGE_BACKOFF_S}s; login probably expired" >> "$LOG"
            fi
            SEND=1
            if [ -f "$BRIDGE_ALERT_MARKER" ]; then
                ALERT_AGE=$(( $(date -u +%s) - $(stat -c %Y "$BRIDGE_ALERT_MARKER" 2>/dev/null || echo 0) ))
                [ "$ALERT_AGE" -lt "$BRIDGE_ALERT_DEDUP_S" ] && SEND=0
            fi
            if [ "$SEND" = "1" ] && [ -n "$BOT_TOKEN" ]; then
                MSG="[ginarr] $REASON and a restart did not fix it. claude.ai login is probably expired: run /login in tmux session $SESSION, the watchdog will then restart the session to re-register the bridge."
                curl -s --max-time 5 \
                    -d "chat_id=$OWNER_CHAT_ID" \
                    --data-urlencode "text=$MSG" \
                    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage" > /dev/null
                touch "$BRIDGE_ALERT_MARKER"
                echo "$(date -u) — alerted owner: $REASON, /login needed" >> "$LOG"
            fi
        else
            echo "$(date -u) — plugin dead for 3+ min ($REASON), restarting $SESSION session" >> "$LOG"
            case "$REASON" in
                "remote-control bridge"*) touch "$BRIDGE_RESTART_MARKER" ;;
            esac
            tmux kill-session -t "=$SESSION" 2>/dev/null
            rm -f "$MCP_STATE"
        fi
    fi
else
    if [ -f "$MCP_STATE" ]; then
        echo "$(date -u) — plugin recovered, clearing fail state" >> "$LOG"
        rm -f "$MCP_STATE"
    fi
    if [ "$BRIDGE_STATE" = "up" ] && { [ -f "$BRIDGE_RESTART_MARKER" ] || [ -f "$BRIDGE_ALERT_MARKER" ]; }; then
        rm -f "$BRIDGE_RESTART_MARKER" "$BRIDGE_ALERT_MARKER"
        echo "$(date -u) — remote-control bridge up, cleared bridge markers" >> "$LOG"
    fi
fi

# 7. Heartbeat — publish liveness for the peer bot to read.
NOTE=""
if pgrep -f "$SCRIPT_DIR/ingest-and-weave.sh" >/dev/null 2>&1; then
    NOTE="ingest_running"
fi
write_heartbeat 1 "$OBS_ALIVE" "$NOTE"

# 8. Peer-down check — alert owner via Telegram if OpenClaw has been silent
# for > 10 minutes. Dedup via $ALERT_MARKER (no repeat within 1 hour).
# Guard: if peer file never existed at all, do not alert — channel is still
# bootstrapping. Only alert on a previously-seen peer going silent.
PEER_FILE="$SHARED_PEER/last-seen.txt"
if [ -f "$PEER_FILE" ]; then
    PEER_TS=$(grep -E '^ts_utc=' "$PEER_FILE" | head -1 | cut -d= -f2-)
    if [ -n "$PEER_TS" ]; then
        PEER_EPOCH=$(date -d "$PEER_TS" +%s 2>/dev/null || echo 0)
        NOW_EPOCH=$(date -u +%s)
        AGE=$(( NOW_EPOCH - PEER_EPOCH ))
        if [ "$AGE" -gt 600 ]; then
            SEND=1
            if [ -f "$ALERT_MARKER" ]; then
                MARKER_EPOCH=$(stat -c %Y "$ALERT_MARKER" 2>/dev/null || echo 0)
                MARKER_AGE=$(( NOW_EPOCH - MARKER_EPOCH ))
                [ "$MARKER_AGE" -lt 3600 ] && SEND=0
            fi
            if [ "$SEND" = "1" ] && [ -n "$BOT_TOKEN" ]; then
                AGE_MIN=$(( AGE / 60 ))
                MSG="[ginarr] peer $PEER_NAME down for ${AGE_MIN}m. Last seen $PEER_TS."
                curl -s --max-time 5 \
                    -d "chat_id=$OWNER_CHAT_ID" \
                    --data-urlencode "text=$MSG" \
                    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage" > /dev/null
                touch "$ALERT_MARKER"
                echo "$(date -u) — alerted owner: $PEER_NAME down ${AGE_MIN}m" >> "$LOG"
            fi
        elif [ -f "$ALERT_MARKER" ]; then
            rm -f "$ALERT_MARKER"
            echo "$(date -u) — $PEER_NAME recovered, cleared alert marker" >> "$LOG"
        fi
    fi
fi
