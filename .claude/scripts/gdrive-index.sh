#!/bin/bash
# Nightly Google Drive index: rebuilds "GDrive Index/Google Drive tree.md"
# in the main vault from `rclone lsjson -R gdrive:`. Read-only on
# Drive; writes only its own note. Logic lives in gdrive_index.py.
#
# Cron: 40 1 * * * (UTC).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

LOG="$REPO_ROOT/.claude/scripts/logs/gdrive-index.log"
mkdir -p "$(dirname "$LOG")"

echo "=== $(date -u) ===" >> "$LOG"
python3 "$REPO_ROOT/.claude/scripts/gdrive_index.py" "$@" >> "$LOG" 2>&1
echo "exit: $?" >> "$LOG"
