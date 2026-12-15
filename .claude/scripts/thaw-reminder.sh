#!/bin/bash
# Freezer reminder: on days whose week plan has a `Thaw:` step, nag the
# owner on Telegram from 17:00 local every half hour until he confirms.
# Cron: 0,30 * * * * (UTC). The script gates on local time (OWNER_TZ,
# 17:00-23:30), so DST changes need no crontab edit.
# No agent: `pantry.py thaw` reads today's step from _Dashboard/Week menu.md
# and prints nothing once the bot session has run `pantry.py thaw-done`.
# Each new reminder deletes the previous one so the chat keeps a single
# message, while the fresh send still makes the phone ping.
# Manual run: thaw-reminder.sh now — skips the time check and the pause.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi
export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"
export OBSIDIAN_VAULT="${OBSIDIAN_VAULT:-$HOME/vault}"

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$ENV_FILE" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$ENV_FILE" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
export OWNER_TZ
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
SKILL_DIR="$REPO_ROOT/.claude/skills/pantry"
CACHE="$HOME/.cache/ginarr-thaw"
LOG="$REPO_ROOT/.claude/scripts/logs/thaw-reminder.log"
mkdir -p "$(dirname "$LOG")" "$CACHE"

HOUR=$(TZ="$OWNER_TZ" date +%H)
if [ "${1:-}" != "now" ] && { [ "$HOUR" -lt 17 ] || [ "$HOUR" -gt 23 ]; }; then
    exit 0
fi

# Owner's pause: the same flag that stops pantry.sh.
if [ "${1:-}" != "now" ] && [ -e "$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/paused" ]; then
    exit 0
fi

TODAY=$(TZ="$OWNER_TZ" date +%F)
WHAT=$(cd "$SKILL_DIR" && python3 scripts/pantry.py thaw 2>>"$LOG")
if [ -z "$WHAT" ]; then
    exit 0
fi

BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
if [ -z "$BOT_TOKEN" ]; then
    echo "=== $(date -u) no bot token, reminder not sent" >> "$LOG"
    exit 1
fi

# Same day: drop the previous reminder before sending the next one.
LAST="$CACHE/last_$TODAY"
if [ -s "$LAST" ]; then
    curl -s --max-time 15 -d "chat_id=$OWNER_CHAT_ID" -d "message_id=$(cat "$LAST")" \
        "https://api.telegram.org/bot${BOT_TOKEN}/deleteMessage" > /dev/null
fi
find "$CACHE" -name 'last_*' ! -name "last_$TODAY" -delete

TEXT="Take out of the freezer: $WHAT

Reply \"taken out\" and I will stop. If you took out only part of it, tell me what is left."
RESP=$(curl -s --max-time 15 \
    -d "chat_id=$OWNER_CHAT_ID" \
    --data-urlencode "text=$TEXT" \
    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
if echo "$RESP" | grep -q '"ok":true'; then
    ID=$(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)
    echo "$ID" > "$LAST"
    echo "=== $(date -u) sent $ID: $WHAT" >> "$LOG"
else
    echo "=== $(date -u) send failed: $(echo "$RESP" | head -c 300)" >> "$LOG"
    exit 1
fi
