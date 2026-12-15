#!/bin/bash
# Watch list check: the owner's watch list note in the vault, morning and evening.
# Cron: 15 4,5 * * * and 45 17,18 * * * (UTC). The script picks the run from
# local time (OWNER_TZ), so it fires exactly once at 07:15 / 20:45 local
# across DST (after the 07:00 and 20:30 briefings). Silent unless an item
# fired: the agent saves a message only then, and this script sends it
# through the Bot API.
# Manual run: watch.sh now — skips the time check.
# Half-hourly run: watch.sh often (cron 13,43 * * * *) checks only items
# marked `often`, and does not start the agent when there are none.
# Morning and evening runs also call think.sh collect (the thinker, layers 2
# and 3 of proactivity) and send its item in the same message.
# Each agent run is capped at 15 minutes so a stuck check cannot pile up;
# a lock keeps the half-hourly and the morning/evening runs from overlapping.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# No long-lived token here: a `claude setup-token` token carries no claude.ai
# connectors, so Google Calendar / Gmail vanish. This run stays on
# the shared /login credentials; see docs/configuration.md.

# Same guard as briefing.sh: an inherited state dir makes claude -p start a
# second Telegram poller and knock the main session's plugin offline.
unset TELEGRAM_STATE_DIR

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
SKILL_DIR="$REPO_ROOT/.claude/skills/watch"
export WATCH_MSG="$HOME/.cache/ginarr-watch/last_message.txt"
LOG="$REPO_ROOT/.claude/scripts/logs/watch.log"
mkdir -p "$(dirname "$LOG")" "$(dirname "$WATCH_MSG")"

MODE="${1:-}"
HM=$(TZ="$OWNER_TZ" date +%H:%M)
if [ "$MODE" != "now" ] && [ "$MODE" != "often" ]; then
    case "$HM" in
        07:1?|20:4?) ;;
        *) exit 0 ;;
    esac
fi

exec 9>"$HOME/.cache/ginarr-watch/lock"
if ! flock -n 9; then
    echo "=== $(date -u) [$MODE] another run holds the lock, skipped ===" >> "$LOG"
    exit 0
fi

LIST_ARGS=()
PROMPT="/watch check --cron"
if [ "$MODE" = "often" ]; then
    LIST_ARGS=(--often)
    PROMPT="/watch check --cron --often"
fi

echo "=== $(date -u) ${MODE:+[$MODE]} ===" >> "$LOG"

# No active items: no watch agent run at all.
rm -f "$WATCH_MSG"
cd "$REPO_ROOT"
COUNT=$(python3 "$SKILL_DIR/scripts/watch.py" list "${LIST_ARGS[@]}" 2>>"$LOG" | grep -c '"id":')
if [ "${COUNT:-0}" -eq 0 ]; then
    echo "no active items" >> "$LOG"
else
    echo "active items: $COUNT" >> "$LOG"
    timeout 900 claude -p "$PROMPT" \
      --allowedTools 'Bash' 'Read' 'WebFetch' 'WebSearch' \
        'mcp__claude_ai_Gmail__search_threads' 'mcp__claude_ai_Gmail__get_thread' 'mcp__claude_ai_Gmail__get_message' \
        'mcp__claude_ai_Google_Calendar__list_events' \
        'mcp__chrome__new_page' 'mcp__chrome__navigate_page' 'mcp__chrome__take_snapshot' 'mcp__chrome__close_page' \
      --permission-mode acceptEdits \
      >> "$LOG" 2>&1
    echo "claude exit: $?" >> "$LOG"
fi

# Morning and evening also run the thinker (proactivity layers 2 and 3); its
# item, if any, rides in the same message after the watch report.
THINK_MSG="$HOME/.cache/ginarr-think/last_message.txt"
rm -f "$THINK_MSG"
if [ "$MODE" != "often" ]; then
    "$REPO_ROOT/.claude/scripts/think.sh" collect
    [ -s "$THINK_MSG" ] && echo "thinker: message ready" >> "$LOG" || echo "thinker: silent" >> "$LOG"
fi

OUT_MSG="$HOME/.cache/ginarr-watch/outgoing.txt"
: > "$OUT_MSG"
[ -s "$WATCH_MSG" ] && cat "$WATCH_MSG" >> "$OUT_MSG"
if [ -s "$THINK_MSG" ]; then
    [ -s "$OUT_MSG" ] && printf '\n' >> "$OUT_MSG"
    cat "$THINK_MSG" >> "$OUT_MSG"
fi

if [ ! -s "$OUT_MSG" ]; then
    echo "nothing fired, nothing sent" >> "$LOG"
    exit 0
fi

PROACTIVE="$REPO_ROOT/.claude/skills/think/scripts/proactive.py"
BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
if [ -z "$BOT_TOKEN" ]; then
    echo "no bot token, message not sent" >> "$LOG"
    [ -s "$THINK_MSG" ] && python3 "$PROACTIVE" undelivered "no bot token" >> "$LOG" 2>&1
    exit 1
fi
RESP=$(curl -s --max-time 15 \
    -d "chat_id=$OWNER_CHAT_ID" \
    --data-urlencode "text@$OUT_MSG" \
    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
if echo "$RESP" | grep -q '"ok":true'; then
    MID=$(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)
    echo "sent, message_id: $MID" >> "$LOG"
    [ -s "$THINK_MSG" ] && python3 "$PROACTIVE" delivered "$MID" >> "$LOG" 2>&1
else
    echo "send failed: $(echo "$RESP" | head -c 300)" >> "$LOG"
    [ -s "$THINK_MSG" ] && python3 "$PROACTIVE" undelivered "send failed" >> "$LOG" 2>&1
    exit 1
fi
