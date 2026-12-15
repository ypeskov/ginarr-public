#!/bin/bash
# Upload one binary attachment (scan, photo, PDF, zip) to the Drive DAM
# folder at the path it would have had inside the vault, verify it by MD5,
# and print its Drive link for the note.
#
# Usage: dam-put.sh <local-file> <vault-relative-path>
#   dam-put.sh /tmp/scan.jpg "Projects/House/_attachments/floor-plan.jpg"
# Prints: https://drive.google.com/file/d/<id>/view
# The local file is left in place; the caller deletes it once the note links
# to the printed URL. An existing file at the same Drive path is overwritten.

set -euo pipefail

: "${HOME:=$(eval echo "~$(whoami)")}"
export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

DAM="${GINARR_DAM_ROOT:-gdrive:Obsidian/main-1/DAM}"

if [ $# -ne 2 ] || [ ! -f "$1" ]; then
    echo "usage: dam-put.sh <local-file> <vault-relative-path>" >&2
    exit 2
fi
SRC="$1"
REL="${2#/}"

rclone copyto "$SRC" "$DAM/$REL"

META=$(rclone lsjson --stat --hash "$DAM/$REL")
REMOTE_MD5=$(printf '%s' "$META" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("Hashes",{}).get("md5",""))')
LOCAL_MD5=$(md5sum "$SRC" | cut -d' ' -f1)
if [ "$REMOTE_MD5" != "$LOCAL_MD5" ]; then
    echo "MD5 mismatch for $REL: local $LOCAL_MD5, Drive $REMOTE_MD5" >&2
    exit 1
fi

ID=$(printf '%s' "$META" | python3 -c 'import json,sys; print(json.load(sys.stdin)["ID"])')
echo "https://drive.google.com/file/d/$ID/view"
