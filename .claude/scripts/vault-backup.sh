#!/bin/bash
# Nightly backup of the whole vault (~/vault, Auto-Wiki
# included) to Google Drive as one tar.gz, with 90-day rotation.
# No agent. Telegram only on failure or a suspicious shrink.
#
# Cron: 10 2 * * * (UTC) — after summarize-day / ingest-and-weave, so the
# previous day's summary and entity updates are in the archive.
# Manual run: vault-backup.sh  (same as cron; a second run the same day
# overwrites that day's archive).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

VAULT="${VAULT_BACKUP_SRC:-$HOME/vault}"
DEST="${VAULT_BACKUP_DEST:-gdrive:services/Obsidian/main-1}"
KEEP_DAYS="${VAULT_BACKUP_KEEP_DAYS:-90}"
OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
LOG="$REPO_ROOT/.claude/scripts/logs/vault-backup.log"
mkdir -p "$(dirname "$LOG")"

log() { echo "$*" >> "$LOG"; }

notify() {
    local token
    token=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
    if [ -z "$token" ]; then
        log "no bot token, alert not sent"
        return
    fi
    curl -s --max-time 15 -d "chat_id=$OWNER_CHAT_ID" --data-urlencode "text=$1" \
        "https://api.telegram.org/bot${token}/sendMessage" > /dev/null
}

fail() {
    log "FAIL: $1"
    log "exit: 1"
    notify "Vault backup to Google Drive failed: $1. Log: .claude/scripts/logs/vault-backup.log"
    exit 1
}

log "=== $(date -u) ==="

[ -d "$VAULT" ] || fail "no folder $VAULT"

NAME="vault-$(date -u +%F).tar.gz"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

# The vault sync may touch files while tar reads them; exit code 1
# ("file changed as we read it") is fine, 2 is a real error.
tar -czf "$TMP/$NAME" --warning=no-file-changed \
    -C "$(dirname "$VAULT")" "$(basename "$VAULT")" 2>> "$LOG"
[ $? -le 1 ] || fail "tar failed"

SIZE=$(stat -c %s "$TMP/$NAME")
FILES=$(tar -tzf "$TMP/$NAME" | grep -vc '/$')
log "archive: $NAME, $SIZE bytes, $FILES files"

# Shrink guard: compare with the newest archive already on Drive. A vault
# that suddenly lost half its weight (an accidental mass deletion, say) is
# still uploaded, because rotation never touches the older good copies for
# 90 days, but the owner hears about it the same night.
PREV_SIZE=$(rclone lsjson "$DEST" --files-only --include 'vault-*.tar.gz' 2>/dev/null \
    | python3 -c 'import json,sys; a=sorted(json.load(sys.stdin), key=lambda x: x["Name"]); print(a[-1]["Size"] if a else 0)' 2>/dev/null)
PREV_SIZE=${PREV_SIZE:-0}

rclone copyto "$TMP/$NAME" "$DEST/$NAME" >> "$LOG" 2>&1 || fail "rclone did not upload the archive"
log "uploaded: $DEST/$NAME"

if [ "$PREV_SIZE" -gt 0 ] && [ "$SIZE" -lt $((PREV_SIZE / 2)) ]; then
    log "WARN: shrink $PREV_SIZE -> $SIZE"
    notify "Vault backup uploaded, but it is half the size of the previous one: $((PREV_SIZE / 1048576)) MB -> $((SIZE / 1048576)) MB, $FILES files. Something may have gone missing from the vault. Older copies on Drive are in $DEST."
fi

# Rotation runs only after a successful upload, so a run of failed nights
# cannot rotate the last good archives away.
rclone delete "$DEST" --include 'vault-*.tar.gz' --min-age "${KEEP_DAYS}d" >> "$LOG" 2>&1 \
    || log "WARN: rotation failed"
log "kept: $(rclone lsf "$DEST" --files-only --include 'vault-*.tar.gz' 2>/dev/null | wc -l) archives"
log "exit: 0"
