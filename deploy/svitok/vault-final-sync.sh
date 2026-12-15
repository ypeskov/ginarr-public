#!/usr/bin/env bash
# Bring one vault tree up to date from another before / after the swap.
# Run as ginarr (the root swap script calls it):
#   vault-final-sync.sh <from> <to> [full]
# - full: the mirrored paths (Ginarr's own files) are copied with deletes,
#   as the every-minute mirror did;
# - always: Auto-Wiki/logs (never part of the Drive copy) and every file
#   that exists only in <from> or is newer there are copied. A file that is
#   newer in <to> is left alone.
# Then verifies: nothing is missing in <to>, and every file that still
# differs is newer in <to>.
set -euo pipefail

FROM=$1; TO=$2; MODE=${3:-}
REPO=/home/ginarr/Ginarr
RCLONE=/home/ginarr/.local/bin/rclone
FILTERS=$REPO/.claude/scripts/vault-gdrive-filters.txt
MIRROR=$REPO/.claude/scripts/vault-gdrive-mirror.txt

[ -f "$FROM/Auto-Wiki/index.md" ] || { echo "$FROM is not a vault"; exit 1; }
[ -f "$TO/Auto-Wiki/index.md" ]   || { echo "$TO is not a vault"; exit 1; }

if [ "$MODE" = full ]; then
    while IFS= read -r p; do
        case "$p" in ''|'#'*) continue ;; esac
        if [ "${p%/}" != "$p" ]; then
            "$RCLONE" sync "$FROM/$p" "$TO/$p" --exclude '/logs/**' --filter-from "$FILTERS" --max-delete 50
        elif [ -f "$FROM/$p" ]; then
            "$RCLONE" copyto "$FROM/$p" "$TO/$p"
        fi
    done < "$MIRROR"
fi

mkdir -p "$TO/Auto-Wiki/logs"
rsync -a --update "$FROM/Auto-Wiki/logs/" "$TO/Auto-Wiki/logs/"
"$RCLONE" copy --update "$FROM" "$TO" --filter-from "$FILTERS"

# Verify.
bad=0
while IFS= read -r line; do
    kind=${line:0:1}; path=${line:2}
    case "$kind" in
        +) echo "MISSING in $TO: $path"; bad=1 ;;
        '*') if [ "$FROM/$path" -nt "$TO/$path" ]; then echo "OLDER in $TO: $path"; bad=1; fi ;;
    esac
done < <("$RCLONE" check "$FROM" "$TO" --filter-from "$FILTERS" --one-way --combined - 2>/dev/null || true)
missing_logs=$(rsync -a --update --dry-run --itemize-changes "$FROM/Auto-Wiki/logs/" "$TO/Auto-Wiki/logs/" | grep -c '^>f' || true)
[ "$missing_logs" = 0 ] || { echo "logs not carried over: $missing_logs files"; bad=1; }
[ $bad = 0 ] || exit 1
echo "final sync $FROM -> $TO: ok ($(find "$TO/Auto-Wiki/logs" -type f | wc -l) log files in place)"
