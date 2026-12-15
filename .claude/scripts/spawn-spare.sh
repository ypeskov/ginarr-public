#!/bin/bash
# Spare Ginarr sessions — on-demand Claude Code sessions in this repo with
# Remote Control, so the owner can work with Ginarr from the claude.ai web or
# mobile app without interrupting the main `ginarr` session.
#
# Usage:
#   spawn-spare.sh spawn        start ginarr-spare-N (lowest free N), print its name
#   spawn-spare.sh list         list spare sessions with idle minutes and bridge state
#   spawn-spare.sh kill <name>  kill one spare session
#   spawn-spare.sh kill all     kill every spare session
#   spawn-spare.sh sync         record session ids changed by /clear, prune the lock (cron, */5)
#
# Spares are never killed automatically: when MAX_SPARES are running, spawn
# refuses and lists them by idle time, and the caller asks the owner which one
# to kill (an earlier hourly idle reaper killed them silently).
#
# Only touches tmux sessions named ginarr-spare-*; the main `ginarr` session is
# never affected. Spares get no --channels, and spare-settings.json disables
# the Telegram plugin, so its server never starts. Letting it start and fail
# without a token is not harmless: Claude Code then records it in the
# machine-wide ~/.claude/mcp-needs-auth-cache.json, and every claude started
# shortly after (the Telegram bot, the main session) skips the plugin and comes up
# without Telegram. TELEGRAM_STATE_DIR still points at an empty
# dir with no bot token, as a backstop against polling the real token; the
# value also differs from the main session's, which ginarr-watchdog.sh uses
# to identify its own processes.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"
export PATH="$HOME/.bun/bin:$HOME/.local/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

PREFIX="ginarr-spare-"
MAX_SPARES=3
BRIDGE_WAIT_S=45
PROJECT_DIR="$HOME/.claude/projects/$(echo "$REPO_ROOT" | tr '/' '-')"
LOG="$REPO_ROOT/.claude/scripts/logs/spare.log"
# One line per session id a running spare has used: "<sid>\t<name>\t<utc>",
# the time the id was first seen. /clear gives a spare a new id, so a spare can
# own several lines (see sync_sid). ginarr-bot.sh reads it so the main session
# never resumes a spare's transcript.
LOCK="$REPO_ROOT/.claude/scripts/logs/spare.lock"
NO_TELEGRAM_DIR="$REPO_ROOT/.claude/channels/spare-no-telegram"
SPARE_SETTINGS="$REPO_ROOT/.claude/scripts/spare-settings.json"
mkdir -p "$(dirname "$LOG")" "$NO_TELEGRAM_DIR"

log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*" >> "$LOG"; }

lock_add() { printf '%s\t%s\t%s\n' "$1" "$2" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$LOCK"; }

# Drop lines whose tmux session is gone.
lock_prune() {
    [ -f "$LOCK" ] || return 0
    local tmp="$LOCK.tmp" sid name ts
    : > "$tmp"
    while IFS=$'\t' read -r sid name ts; do
        [ -n "$sid" ] && tmux has-session -t "=$name" 2>/dev/null && printf '%s\t%s\t%s\n' "$sid" "$name" "$ts" >> "$tmp"
    done < "$LOCK"
    mv "$tmp" "$LOCK"
}

spares() { tmux ls -F '#{session_name}' 2>/dev/null | grep "^$PREFIX"; }

# The spare's current session id. /clear switches the process to a new id and
# a new transcript (2026-10-15), so the id given to --session-id at spawn goes
# stale; the live one is in ~/.claude/sessions/<pid>.json. Falls back to @sid.
live_sid() {
    local pid json sid
    pid=$(tmux display -p -t "=$1:" '#{pane_pid}')
    json="$HOME/.claude/sessions/$pid.json"
    [ -r "$json" ] && sid=$(grep -o '"sessionId":"[^"]*"' "$json" | head -1 | cut -d'"' -f4)
    [ -n "$sid" ] || sid=$(tmux show-options -t "=$1:" -v @sid 2>/dev/null)
    echo "$sid"
}

# Follow a changed session id: store it as @sid and add it to the lock. The
# old line stays, since the transcript before /clear is a spare's chat too.
sync_sid() {
    local name="$1" sid
    sid=$(live_sid "$name")
    [ -n "$sid" ] || return 0
    [ "$sid" = "$(tmux show-options -t "=$name:" -v @sid 2>/dev/null)" ] && return 0
    tmux set-option -t "=$name:" @sid "$sid" >/dev/null
    cut -f1 "$LOCK" 2>/dev/null | grep -qx "$sid" || lock_add "$sid" "$name"
    log "sid $name now $sid"
}

# Seconds since last activity: the timestamp of the last assistant message in
# the transcript, or the session creation time if nothing has been said yet.
# Not the transcript mtime: housekeeping entries (a /compact, bridge and mode
# records) rewrite the file without anyone talking and kept an idle spare
# alive (2026-10-11). Every real exchange, and every step of a long task,
# writes an assistant message, so this also keeps a busy spare alive.
idle_s() {
    local name="$1" sid created transcript last said
    sync_sid "$name"
    sid=$(tmux show-options -t "=$name:" -v @sid 2>/dev/null)
    created=$(tmux display -p -t "=$name:" '#{session_created}')
    transcript="$PROJECT_DIR/$sid.jsonl"
    last="$created"
    if [ -n "$sid" ] && [ -f "$transcript" ]; then
        said=$(tac "$transcript" | python3 -c '
import json, sys
from datetime import datetime
for line in sys.stdin:
    if "\"assistant\"" not in line:
        continue
    try:
        d = json.loads(line)
    except ValueError:
        continue
    if d.get("type") == "assistant" and d.get("timestamp"):
        ts = d["timestamp"].replace("Z", "+00:00")
        print(int(datetime.fromisoformat(ts).timestamp()))
        break
')
        [ -n "$said" ] && [ "$said" -gt "$last" ] && last="$said"
    fi
    echo $(( $(date +%s) - last ))
}

bridge_state() {
    local pid json
    pid=$(tmux display -p -t "=$1:" '#{pane_pid}')
    json="$HOME/.claude/sessions/$pid.json"
    if [ ! -r "$json" ]; then echo "no-session-file"
    elif grep -q '"bridgeSessionId":"session_' "$json"; then echo "up"
    elif grep -q '"bridgeSessionId":null' "$json"; then echo "down"
    else echo "starting"
    fi
}

cmd_spawn() {
    local count n name sid i state
    count=$(spares | wc -l)
    if [ "$count" -ge "$MAX_SPARES" ]; then
        echo "error: $count spare sessions already running (max $MAX_SPARES); kill one first" >&2
        cmd_list | sort -t '=' -k2 -rn >&2
        exit 1
    fi
    n=1
    while tmux has-session -t "=$PREFIX$n" 2>/dev/null; do n=$((n + 1)); done
    name="$PREFIX$n"
    sid=$(uuidgen)

    tmux new-session -d -s "$name" -c "$REPO_ROOT" \
        "env TELEGRAM_STATE_DIR=$NO_TELEGRAM_DIR bash -c 'set -a; [ -f .claude/.env ] && source .claude/.env; set +a; \
         exec claude --permission-mode bypassPermissions --dangerously-skip-permissions \
                     --settings $SPARE_SETTINGS --session-id $sid --remote-control $name'"
    tmux set-option -t "=$name:" @sid "$sid" >/dev/null
    lock_add "$sid" "$name"
    log "spawn $name sid=$sid"

    for ((i = 0; i < BRIDGE_WAIT_S; i += 3)); do
        sleep 3
        tmux has-session -t "=$name" 2>/dev/null || { echo "error: $name exited during startup" >&2; log "spawn $name died"; exit 1; }
        state=$(bridge_state "$name")
        [ "$state" = "up" ] && break
    done
    echo "$name bridge=$state"
    [ "$state" = "up" ] || exit 2
}

cmd_list() {
    local name
    lock_prune
    for name in $(spares); do
        echo "$name idle=$(( $(idle_s "$name") / 60 ))m bridge=$(bridge_state "$name")"
    done
}

cmd_kill() {
    local target="$1" name
    case "$target" in
        all) for name in $(spares); do tmux kill-session -t "=$name"; log "kill $name"; echo "killed $name"; done ;;
        "$PREFIX"*)
            if tmux kill-session -t "=$target" 2>/dev/null; then log "kill $target"; echo "killed $target"
            else echo "error: no session $target" >&2; exit 1; fi ;;
        *) echo "error: kill takes 'all' or a ${PREFIX}N name" >&2; exit 1 ;;
    esac
    lock_prune
}

cmd_sync() {
    local name
    for name in $(spares); do sync_sid "$name"; done
    lock_prune
}

case "$1" in
    spawn) cmd_spawn ;;
    list)  cmd_list ;;
    kill)  cmd_kill "$2" ;;
    sync)  cmd_sync ;;
    *) sed -n '6,11p' "$0" | sed 's/^# \{0,1\}//'; exit 1 ;;
esac
