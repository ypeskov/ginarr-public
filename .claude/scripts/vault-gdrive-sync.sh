#!/bin/bash
# One sync run of the vault with Google Drive:
# rclone bisync ~/vault <-> gdrive:Vault/main-1 (GD).
#
# This is the vault's only sync (it replaced Obsidian Sync and `ob sync`).
# The owner's laptop opens the Drive folder as its vault; a separate vault
# viewer (web UI) and Ginarr's crons write to ~/vault directly.
#
# Cron: * * * * *. No agent. Telegram only when a run fails (at most once an
# hour) and once when it works again.
# Manual: vault-gdrive-sync.sh [extra bisync flags], e.g. --resync or --force.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"
export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

VAULT="${GINARR_MAIN_VAULT:-$HOME/vault}"
REMOTE="${VAULT_GDRIVE_REMOTE:-gdrive:Vault/main-1 (GD)}"
REMOTE_BACKUP="${VAULT_GDRIVE_REMOTE_BACKUP:-gdrive:services/Obsidian/bisync-backup}"
STATE="$HOME/vault-sync"
FILTERS="$REPO_ROOT/.claude/scripts/vault-gdrive-filters.txt"
LOGDIR="$REPO_ROOT/.claude/scripts/logs"
RUNS="$LOGDIR/vault-gdrive-runs.log"
RLOG="$LOGDIR/vault-gdrive-rclone.log"
ALERT_STAMP="$STATE/alert.stamp"
mkdir -p "$STATE/backup" "$LOGDIR"

exec 9> "$STATE/lock"
flock -n 9 || exit 0   # previous run still going

notify() {
    local f
    f=$(mktemp)
    printf '%s\n' "$1" > "$f"
    python3 "$REPO_ROOT/.claude/scripts/tg_send.py" "$f" > /dev/null 2>&1
    rm -f "$f"
}

start=$(date -u +%FT%TZ)
result=ok
reason=""

# Guards: the vault must look like the vault, or a missing folder would
# propagate as a mass delete (bisync's own --check-access is the second net).
if [ ! -f "$VAULT/Auto-Wiki/index.md" ] || [ ! -f "$VAULT/.rclone-test" ]; then
    result=failed; reason="$VAULT does not look like the vault (no Auto-Wiki/index.md or .rclone-test)"
fi

if [ "$result" = ok ]; then
    log_before=$(wc -l < "$RLOG" 2>/dev/null || echo 0)
    rclone bisync "$VAULT" "$REMOTE" \
        --filters-file "$FILTERS" \
        --check-access --check-filename .rclone-test \
        --max-delete 5 \
        --resilient --recover --max-lock 2m \
        --conflict-resolve newer --conflict-loser delete \
        --backup-dir1 "$STATE/backup" \
        --backup-dir2 "$REMOTE_BACKUP" \
        --create-empty-src-dirs \
        --drive-skip-gdocs \
        --log-file "$RLOG" --log-level NOTICE \
        "$@"
    rc=$?
    if [ $rc -ne 0 ]; then
        result=failed
        last=$(tail -n +"$((log_before + 1))" "$RLOG")   # this run only
        if echo "$last" | grep -q 'Empty current Path2 listing'; then
            reason="folder $REMOTE on Drive is empty or gone (exit $rc)"
        elif echo "$last" | grep -q 'Empty current Path1 listing'; then
            reason="folder $VAULT is empty (exit $rc)"
        elif echo "$last" | grep -qi -- 'must run --resync'; then
            reason="bisync asks for --resync (exit $rc)"
        elif echo "$last" | grep -qi 'max-delete\|too many deletes'; then
            reason="bisync stopped at --max-delete (exit $rc)"
        elif echo "$last" | grep -q 'retryable without --resync'; then
            reason="bisync failed, the next run retries on its own (exit $rc)"
        else
            reason="bisync exit $rc"
        fi
    fi
fi

echo "$start $(date -u +%FT%TZ) $result${reason:+ $reason}" >> "$RUNS"

if [ "$result" = ok ]; then
    if [ -f "$ALERT_STAMP" ]; then
        rm -f "$ALERT_STAMP"
        notify "Vault sync with Google Drive works again."
    fi
    exit 0
fi

# Failed: alert at most once an hour.
if [ ! -f "$ALERT_STAMP" ] || [ -n "$(find "$ALERT_STAMP" -mmin +60)" ]; then
    touch "$ALERT_STAMP"
    notify "Vault sync with Google Drive failed: $reason. Log: .claude/scripts/logs/vault-gdrive-rclone.log"
fi
exit 1
