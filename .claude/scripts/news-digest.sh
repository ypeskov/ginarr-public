#!/bin/bash
# News digest: configurable sections (default AI and IT), summarised by an agent.
# Cron: 55 3,4 * * * and 10 15,16 * * * (UTC). The script picks the slot from
# local time (OWNER_TZ), so it fires exactly once at 06:55 / 18:10 local
# across DST (for a zone at UTC+2/+3; adjust the cron hours for another zone).
# The agent saves the message; this script sends it through the Bot API and,
# once sent, archives it in the vault, where the next run reads it to skip
# stories already delivered.
#
# Runs on a small model (Haiku). With more than one entry in MODELS the same
# input goes to every model in parallel and each variant is sent with its
# model's name on top, for comparing models.
#
# Manual run: news-digest.sh <morning|evening> — skips the time check.
# news-digest.sh <slot> --send-only — resend the existing messages without the agents.
#
# Settings (environment or .claude/.env): OWNER_CHAT_ID, OWNER_TZ (default
# Europe/Berlin), GINARR_VAULT_ROOT, NEWS_DIGEST_FEEDS (JSON file of sections
# and feeds, see fetch_news.py), NEWS_DIGEST_LANG (digest language, default
# English).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi
export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"
OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
export OWNER_CHAT_ID OWNER_TZ
export NEWS_DIGEST_LANG="${NEWS_DIGEST_LANG:-English}"
[ -n "${NEWS_DIGEST_FEEDS:-}" ] && export NEWS_DIGEST_FEEDS

# A claude -p that inherits the bot's state dir starts a second Telegram poller
# and knocks the main session's plugin offline. Never pass it on.
unset TELEGRAM_STATE_DIR

CACHE="$HOME/.cache/ginarr-news-digest"
export NEWS_DIGEST_ARCHIVE="$GINARR_VAULT_ROOT/logs/digests"
LOG="$REPO_ROOT/.claude/scripts/logs/news-digest.log"
mkdir -p "$(dirname "$LOG")" "$CACHE"

# name:model-id:label. One entry = plain single digest, no label.
MODELS=(
    "haiku:claude-haiku-5-5:Haiku 5.5"
)

HM=$(TZ="$OWNER_TZ" date +%H:%M)
SLOT="${1:-}"
SEND_ONLY=""
[ "${2:-}" = "--send-only" ] && SEND_ONLY=1
if [ -z "$SLOT" ]; then
    case "$HM" in
        06:5?) SLOT=morning ;;
        18:1?) SLOT=evening ;;
        *) exit 0 ;;
    esac
fi

echo "=== $(date -u) slot=$SLOT ===" >> "$LOG"
cd "$REPO_ROOT"

if [ -z "$SEND_ONLY" ]; then
    # Fetch once for all variants: identical input, and no variant sees
    # another's stories as already sent.
    INPUT="$CACHE/news-input.json"
    rm -f "$INPUT"
    if python3 .claude/skills/news-digest/scripts/fetch_news.py --seen-dir "$NEWS_DIGEST_ARCHIVE" > "$INPUT.tmp" 2>> "$LOG"; then
        mv "$INPUT.tmp" "$INPUT"
        export NEWS_DIGEST_INPUT="$INPUT"
    else
        echo "fetch failed; each agent fetches on its own" >> "$LOG"
        rm -f "$INPUT.tmp"
    fi

    for entry in "${MODELS[@]}"; do
        IFS=: read -r NAME MODEL _ <<< "$entry"
        rm -f "$CACHE/last_message-$NAME.txt"
        (
            NEWS_DIGEST_MSG="$CACHE/last_message-$NAME.txt" \
            claude -p "/news-digest $SLOT --cron" --model "$MODEL" \
              --allowedTools 'Bash' 'Read' 'Write' \
              --permission-mode acceptEdits \
              > "$CACHE/run-$NAME.log" 2>&1
            echo "claude exit: $?" >> "$CACHE/run-$NAME.log"
        ) &
        # Staggered starts: the runs share one /login credentials file, and
        # simultaneous token refreshes can clobber each other.
        [ "${#MODELS[@]}" -gt 1 ] && sleep 20
    done
    wait
    for entry in "${MODELS[@]}"; do
        IFS=: read -r NAME _ _ <<< "$entry"
        { echo "--- $NAME"; cat "$CACHE/run-$NAME.log"; } >> "$LOG"
    done
fi

DAY=$(TZ="$OWNER_TZ" date +%Y-%m-%d)
DIR="$NEWS_DIGEST_ARCHIVE/${DAY:0:4}/${DAY:5:2}"
FAILED=0
for entry in "${MODELS[@]}"; do
    IFS=: read -r NAME _ LABEL <<< "$entry"
    MSG="$CACHE/last_message-$NAME.txt"
    if [ ! -s "$MSG" ]; then
        echo "$NAME: no message written, nothing sent" >> "$LOG"
        continue
    fi
    OUT="$MSG"
    SUFFIX=""
    if [ "${#MODELS[@]}" -gt 1 ]; then
        OUT="$CACHE/send-$NAME.txt"
        { echo "🧪 $LABEL"; echo; cat "$MSG"; } > "$OUT"
        SUFFIX="-$NAME"
    fi
    python3 "$REPO_ROOT/.claude/scripts/tg_send.py" "$OUT" >> "$LOG" 2>&1
    RC=$?
    echo "$NAME send exit: $RC" >> "$LOG"
    if [ "$RC" -ne 0 ]; then
        FAILED=1
        continue
    fi
    # Archive only what reached the owner: an unsent story stays eligible next
    # run. A rerun in the same slot gets -2, -3 so both sets of links stay
    # visible to the dedupe.
    mkdir -p "$DIR"
    DEST="$DIR/$DAY-$SLOT$SUFFIX.md"
    N=2
    while [ -e "$DEST" ]; do
        DEST="$DIR/$DAY-$SLOT$SUFFIX-$N.md"
        N=$((N + 1))
    done
    cp "$OUT" "$DEST" && echo "archived: $DEST" >> "$LOG"
done
exit $FAILED
