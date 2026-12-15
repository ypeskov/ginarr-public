#!/bin/bash
# Morning email digest: unread mail from the configured IMAP mailboxes.
# Cron: 0 3,4 * * * (UTC). The script checks local time (OWNER_TZ), so it
# fires exactly once at 06:00 local across DST. The agent writes the message;
# this script sends it through the Bot API.
# Manual run: email-digest.sh now — skips the time check.
# email-digest.sh now --send-only — resend the existing message without the agent.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# Mail is read over IMAP by the skill's own script, no claude.ai connector is
# needed, so the run can use the long-lived token and leave the shared
# credentials file alone; see docs/configuration.md.
[ -r "$HOME/.claude-oauth-token" ] && export CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-oauth-token")"

# A claude -p that inherits the bot's state dir starts a second Telegram poller
# and knocks the main session's plugin offline. Never pass it on.
unset TELEGRAM_STATE_DIR

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
export EMAIL_DIGEST_MSG="$HOME/.cache/ginarr-email-digest/last_message.txt"
LOG="$REPO_ROOT/.claude/scripts/logs/email-digest.log"
mkdir -p "$(dirname "$LOG")" "$(dirname "$EMAIL_DIGEST_MSG")"

if [ "${1:-}" != "now" ] && [ "$(TZ="$OWNER_TZ" date +%H)" != "06" ]; then
    exit 0
fi
SEND_ONLY=""
[ "${2:-}" = "--send-only" ] && SEND_ONLY=1

echo "=== $(date -u) ===" >> "$LOG"

if [ -z "$SEND_ONLY" ]; then
    rm -f "$EMAIL_DIGEST_MSG"
    cd "$REPO_ROOT"
    claude -p "/email-digest --cron, write the message to $EMAIL_DIGEST_MSG" \
      --model claude-sonnet-5-5 \
      --allowedTools 'Bash(python3 *)' 'Read' 'Write' \
      --permission-mode acceptEdits \
      >> "$LOG" 2>&1
    echo "claude exit: $?" >> "$LOG"
fi

if [ ! -s "$EMAIL_DIGEST_MSG" ]; then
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
    --data-urlencode "text@$EMAIL_DIGEST_MSG" \
    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
if echo "$RESP" | grep -q '"ok":true'; then
    echo "sent, message_id: $(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)" >> "$LOG"
else
    echo "send failed: $(echo "$RESP" | head -c 300)" >> "$LOG"
    exit 1
fi
