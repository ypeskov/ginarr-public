#!/bin/bash
# Day briefing: calendar + purchases, morning for today, evening for tomorrow.
# Cron: 0 4,5 * * * and 30 17,18 * * * (UTC). The script picks the mode from
# local time (OWNER_TZ), so it fires exactly once at 07:00 / 20:30 local
# across DST. The agent saves the message; this script sends it through the
# Bot API (claude -p cannot reliably resolve the chat id).
# Manual run: briefing.sh <morning|evening> — skips the time check.
# briefing.sh <mode> --send-only — resend the existing message without the agent.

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

# A claude -p that inherits the bot's state dir starts a second Telegram poller
# and knocks the main session's plugin offline. Never pass it on.
unset TELEGRAM_STATE_DIR

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
export BRIEFING_MSG="$HOME/.cache/ginarr-briefing/last_message.txt"
LOG="$REPO_ROOT/.claude/scripts/logs/briefing.log"
mkdir -p "$(dirname "$LOG")" "$(dirname "$BRIEFING_MSG")"

HM=$(TZ="$OWNER_TZ" date +%H:%M)
MODE="${1:-}"
SEND_ONLY=""
[ "${2:-}" = "--send-only" ] && SEND_ONLY=1
if [ -z "$MODE" ]; then
    case "$HM" in
        07:0?) MODE=morning ;;
        20:3?) MODE=evening ;;
        *) exit 0 ;;
    esac
fi

echo "=== $(date -u) mode=$MODE ===" >> "$LOG"

if [ -z "$SEND_ONLY" ]; then
    rm -f "$BRIEFING_MSG"
    cd "$REPO_ROOT"
    claude -p "/briefing $MODE --cron" \
      --allowedTools 'Bash' 'Read' 'mcp__claude_ai_Google_Calendar__list_calendars' 'mcp__claude_ai_Google_Calendar__list_events' \
      --permission-mode acceptEdits \
      >> "$LOG" 2>&1
    echo "claude exit: $?" >> "$LOG"
fi

if [ ! -s "$BRIEFING_MSG" ]; then
    echo "no message written, nothing sent" >> "$LOG"
    exit 0
fi

BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
if [ -z "$BOT_TOKEN" ]; then
    echo "no bot token, message not sent" >> "$LOG"
    exit 1
fi
RESP=$(curl -s --max-time 15 \
    -d "chat_id=$OWNER_CHAT_ID" \
    --data-urlencode "text@$BRIEFING_MSG" \
    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
if echo "$RESP" | grep -q '"ok":true'; then
    echo "sent, message_id: $(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)" >> "$LOG"
else
    echo "send failed: $(echo "$RESP" | head -c 300)" >> "$LOG"
    exit 1
fi
