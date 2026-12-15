#!/bin/bash
# Hourly nag: one Telegram reminder per active nag, weekdays 09:00-18:00
# local time by default, until the owner says it is done.
# Cron: 0,30 * * * * (UTC). The script gates on local time (OWNER_TZ), so DST
# changes need no crontab edit.
# Active nags are plain text files in $GINARR_VAULT_ROOT/proactive/nag/<id>.txt
# (in the vault, so the nightly vault backup keeps them; _parked/ is ignored); the file
# body is the reminder text. The bot session runs "nag.sh done <id>" when the owner
# replies "done", and the next run sends nothing for it (see "repeat" below).
# Each new reminder deletes the previous one of the same nag, so the chat
# keeps a single message while the fresh send still makes the phone ping.
# Calendar popups are not used for this: the phone showed far fewer alerts
# than were set on the event, so "every hour" became twice a day.
# A nag file may start with a line "hours: 7-18" to override the default
# 09:00-18:00 window for that nag, or "hours: 7-18 every 30" to also send it
# on the half hour; the line is not sent. Without "every 30" a nag goes out
# only on the run at the top of the hour. "hours: 8,18" sends it only at the
# listed full hours.
# A header line "days: 7" (ISO weekdays, "1-5" or "6,7") overrides the default
# Monday-Friday. A header line "repeat: weekly" makes the nag recurring:
# "done" silences it for the rest of that local day only, and the file stays
# for the next matching day. "repeat: monthly" is the same by month: it nags
# from the 1st on every matching day, and "done" silences it until the 1st of
# the next month. A header line "months: 4" or "months: 4,11" (month numbers)
# limits a nag to those months, so "repeat: monthly" plus "months: 4" is a
# yearly nag that starts on 1 April and is silenced until next April by "done".
# Header lines may come in any order before the body.
# Manual run: nag.sh now — skips the time check.
# Close: nag.sh done <id> — deletes a one-shot nag, or stamps a recurring one
# as done for today (weekly) or for this month (monthly).
# Snooze: nag.sh snooze <id> HH:MM — no reminder until that local time today;
# the first run at or after it sends one even outside the nag's hours, then
# the usual schedule resumes.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
NAG_DIR="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}/proactive/nag"
CACHE="$HOME/.cache/ginarr-nag"
LOG="$REPO_ROOT/.claude/scripts/logs/nag.log"
mkdir -p "$(dirname "$LOG")" "$CACHE" "$NAG_DIR"

HOUR=$(TZ="$OWNER_TZ" date +%-H)
DOW=$(TZ="$OWNER_TZ" date +%u)
MINUTE=$(TZ="$OWNER_TZ" date +%-M)
TODAY=$(TZ="$OWNER_TZ" date +%F)
MONTH=$(TZ="$OWNER_TZ" date +%Y-%m)
MON=$(TZ="$OWNER_TZ" date +%-m)

# True when weekday $1 is in a "days:" spec such as "1-5", "7" or "6,7".
day_in() {
    local d=$1 part
    IFS=, read -ra PARTS <<< "$2"
    for part in "${PARTS[@]}"; do
        if [[ "$part" =~ ^([0-9])-([0-9])$ ]]; then
            [ "$d" -ge "${BASH_REMATCH[1]}" ] && [ "$d" -le "${BASH_REMATCH[2]}" ] && return 0
        elif [ "$part" = "$d" ]; then
            return 0
        fi
    done
    return 1
}

if [ "${1:-}" = "done" ]; then
    NAG="$NAG_DIR/${2:?usage: nag.sh done <id>}.txt"
    [ -f "$NAG" ] || { echo "no such nag: $2" >&2; exit 1; }
    if grep -qE '^repeat: *monthly *$' <(sed -n '1,4p' "$NAG"); then
        echo "$MONTH" > "$CACHE/$2.done"
        echo "=== $(date -u) done $2 for $MONTH (recurring monthly)" >> "$LOG"
    elif grep -qE '^repeat: *weekly *$' <(sed -n '1,4p' "$NAG"); then
        echo "$TODAY" > "$CACHE/$2.done"
        echo "=== $(date -u) done $2 for $TODAY (recurring)" >> "$LOG"
    else
        rm -f "$NAG"
        echo "=== $(date -u) done $2 (closed)" >> "$LOG"
    fi
    exit 0
fi

if [ "${1:-}" = "snooze" ]; then
    ID=${2:?usage: nag.sh snooze <id> HH:MM}
    [ -f "$NAG_DIR/$ID.txt" ] || { echo "no such nag: $ID" >&2; exit 1; }
    UNTIL=$(TZ="$OWNER_TZ" date -d "$TODAY ${3:?usage: nag.sh snooze <id> HH:MM}" +%s) || exit 1
    echo "$UNTIL" > "$CACHE/$ID.snooze"
    echo "=== $(date -u) snoozed $ID until $3 local" >> "$LOG"
    exit 0
fi

shopt -s nullglob
NAGS=("$NAG_DIR"/*.txt)
# Forget the last message id of nags that were closed.
for LAST in "$CACHE"/*.last "$CACHE"/*.done "$CACHE"/*.snooze; do
    ID=$(basename "$LAST"); ID=${ID%.*}
    [ -f "$NAG_DIR/$ID.txt" ] || rm -f "$LAST"
done
[ ${#NAGS[@]} -eq 0 ] && exit 0

BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
if [ -z "$BOT_TOKEN" ]; then
    echo "=== $(date -u) no bot token, reminders not sent" >> "$LOG"
    exit 1
fi

for NAG in "${NAGS[@]}"; do
    ID=$(basename "$NAG" .txt)
    LAST="$CACHE/$ID.last"
    FROM=9
    TO=18
    EVERY=60
    AT=""
    DAYS="1-5"
    MONTHS=""
    BODY="$(cat "$NAG")"
    while :; do
        HEAD="$(head -1 <<< "$BODY")"
        if [[ "$HEAD" =~ ^hours:\ *([0-9]+(,[0-9]+)*)\ *$ ]]; then
            AT=",${BASH_REMATCH[1]},"
        elif [[ "$HEAD" =~ ^hours:\ *([0-9]+)-([0-9]+)(\ +every\ +30)? ]]; then
            FROM=${BASH_REMATCH[1]}
            TO=${BASH_REMATCH[2]}
            [ -n "${BASH_REMATCH[3]}" ] && EVERY=30
        elif [[ "$HEAD" =~ ^days:\ *([0-9,-]+)\ *$ ]]; then
            DAYS=${BASH_REMATCH[1]}
        elif [[ "$HEAD" =~ ^months:\ *([0-9,]+)\ *$ ]]; then
            MONTHS=${BASH_REMATCH[1]}
        elif [[ ! "$HEAD" =~ ^repeat:\ *(weekly|monthly)\ *$ ]]; then
            break
        fi
        BODY="$(tail -n +2 <<< "$BODY")"
    done
    if [ "${1:-}" != "now" ]; then
        day_in "$DOW" "$DAYS" || continue
        [ -z "$MONTHS" ] || day_in "$MON" "$MONTHS" || continue
        DONE="$(cat "$CACHE/$ID.done" 2>/dev/null)"
        [ "$DONE" = "$TODAY" ] || [ "$DONE" = "$MONTH" ] && continue
    fi
    WOKE=""
    if [ -s "$CACHE/$ID.snooze" ]; then
        [ "$(date +%s)" -lt "$(cat "$CACHE/$ID.snooze")" ] && [ "${1:-}" != "now" ] && continue
        rm -f "$CACHE/$ID.snooze"
        WOKE=1
    fi
    if [ -n "$WOKE" ]; then
        :
    elif [ -n "$AT" ]; then
        if [ "${1:-}" != "now" ] && { [[ "$AT" != *",$HOUR,"* ]] || [ "$MINUTE" -ge 30 ]; }; then
            continue
        fi
    elif [ "${1:-}" != "now" ] && { [ "$HOUR" -lt "$FROM" ] || [ "$HOUR" -gt "$TO" ] \
        || { [ "$EVERY" -eq 60 ] && [ "$MINUTE" -ge 30 ]; }; }; then
        continue
    fi
    if [ -s "$LAST" ]; then
        curl -s --max-time 15 -d "chat_id=$OWNER_CHAT_ID" -d "message_id=$(cat "$LAST")" \
            "https://api.telegram.org/bot${BOT_TOKEN}/deleteMessage" > /dev/null
    fi
    TEXT="$BODY

Reply \"done\" and I will stop."
    RESP=$(curl -s --max-time 15 \
        -d "chat_id=$OWNER_CHAT_ID" \
        --data-urlencode "text=$TEXT" \
        "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
    if echo "$RESP" | grep -q '"ok":true'; then
        MSG=$(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)
        echo "$MSG" > "$LAST"
        echo "=== $(date -u) sent $ID ($MSG)" >> "$LOG"
    else
        echo "=== $(date -u) send failed for $ID: $(echo "$RESP" | head -c 300)" >> "$LOG"
    fi
done
