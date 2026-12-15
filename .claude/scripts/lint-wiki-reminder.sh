#!/bin/bash
# Weekly nudge to run /lint-wiki manually. Does NOT run the skill itself —
# auto-running lint-wiki would either flood wiki/_health/ with redundant
# reports or require auto-resolution, neither of which is desired.
# The message is static, so no Claude run: tg_send.py delivers it through the
# Bot API to the owner's DM (an earlier claude -p version had no chat id and
# its delivery was never checked).
# Cron: 0 9 * * 0 (Sunday 09:00 UTC ~ midday local).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="/usr/local/bin:/usr/bin:/bin:$PATH"

LOG="$REPO_ROOT/.claude/scripts/logs/lint-wiki-reminder.log"
MSG="$HOME/.cache/ginarr-lint-wiki-reminder/message.txt"
mkdir -p "$(dirname "$LOG")" "$(dirname "$MSG")"

echo "=== $(date -u) ===" >> "$LOG"
printf '%s\n' 'Time to run /lint-wiki - the weekly wiki check' > "$MSG"

python3 "$REPO_ROOT/.claude/scripts/tg_send.py" "$MSG" >> "$LOG" 2>&1
RC=$?
echo "send exit: $RC" >> "$LOG"
if [ "$RC" -ne 0 ]; then
    echo "send failed: reminder not delivered" >> "$LOG"
    exit 1
fi
