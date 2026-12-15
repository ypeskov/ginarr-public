#!/bin/bash
# The thinker (proactivity layers 2 and 3): harvest loose ends from the day
# summaries, then run `/think --cron`, which decides whether one unprompted
# item is worth sending. It has no cron line of its own: watch.sh calls
# `think.sh collect` in its 07:15 / 20:45 local runs and sends the thinker's
# message together with the watch report, so the owner gets one message.
#   think.sh collect  - harvest + agent; leaves the message in $THINK_MSG, sends nothing
#   think.sh now      - the same, then sends it on its own (manual test)
# The agent run is capped at 15 minutes.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# No long-lived token: it carries no claude.ai connectors (Gmail, Calendar).
# Same guard as briefing.sh against a second Telegram poller.
unset TELEGRAM_STATE_DIR

export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"
export THINK_MSG="$HOME/.cache/ginarr-think/last_message.txt"
PROACTIVE="$REPO_ROOT/.claude/skills/think/scripts/proactive.py"
LOG="$REPO_ROOT/.claude/scripts/logs/think.log"
mkdir -p "$(dirname "$LOG")" "$(dirname "$THINK_MSG")"

MODE="${1:-}"
if [ "$MODE" != "collect" ] && [ "$MODE" != "now" ]; then
    echo "usage: think.sh collect|now" >&2
    exit 2
fi

echo "=== $(date -u) [$MODE] ===" >> "$LOG"
rm -f "$THINK_MSG"
python3 "$PROACTIVE" harvest >> "$LOG" 2>&1

cd "$REPO_ROOT"
timeout 900 claude -p "/think --cron" \
  --allowedTools 'Bash' 'Read' 'Glob' 'Grep' 'WebFetch' 'WebSearch' \
    'mcp__claude_ai_Gmail__search_threads' 'mcp__claude_ai_Gmail__get_thread' \
    'mcp__claude_ai_Google_Calendar__list_events' \
  --permission-mode acceptEdits \
  >> "$LOG" 2>&1
echo "claude exit: $?" >> "$LOG"

if [ ! -s "$THINK_MSG" ]; then
    echo "silent" >> "$LOG"
    exit 0
fi
echo "message ready" >> "$LOG"
[ "$MODE" = "collect" ] && exit 0

OUT=$(python3 "$REPO_ROOT/.claude/scripts/tg_send.py" "$THINK_MSG" 2>&1)
echo "$OUT" >> "$LOG"
MID=$(echo "$OUT" | grep -o 'message_id=[0-9]*' | head -1 | cut -d= -f2)
if [ -n "$MID" ]; then
    python3 "$PROACTIVE" delivered "$MID" >> "$LOG" 2>&1
else
    python3 "$PROACTIVE" undelivered "send failed" >> "$LOG" 2>&1
    exit 1
fi
