#!/bin/bash
# Pantry messages: Friday-night shopping list + week plan, Sunday nudge, evening menu.
# Cron: 0 * * * * (UTC). The script picks the mode from local time (OWNER_TZ),
# so it fires exactly once at 09:00 / 20:00 local across DST and any timezone.
# Friday 20:00 runs weekly instead of tomorrow: Saturday is both tomorrow's menu
# and the first day of the new plan, so the two never disagree.
# The agent writes the message to last_message.md; this script sends it to the
# owner through the Bot API (claude -p cannot reliably resolve the chat id).
# The weekly shopping list and the evening menu also go to the owner's mailbox
# (pantry.py email); the weekly tables reach Telegram as images (pantry.py tg-images).
# Manual run: pantry.sh <weekly|sunday|tomorrow> — skips the time check and the pause.
# A `paused` file in the pantry data folder stops the cron runs.
# pantry.sh <mode> --send-only — resend the existing last_message.md as that
# mode would, without running the agent.
# pantry.sh delete <message_id>... — delete superseded messages (ids in the log).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# Long-lived token from `claude setup-token`: a headless run then never refreshes
# the shared ~/.claude/.credentials.json, which interactive sessions rely on.
# This run needs no claude.ai connectors (orgfin and Kkal Tracker are read by
# pantry.py over HTTP), so the connector-less token is fine here.
[ -r "$HOME/.claude-oauth-token" ] && export CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-oauth-token")"

export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"
export OBSIDIAN_VAULT="${OBSIDIAN_VAULT:-$HOME/vault}"

# Same guard as briefing.sh: an inherited state dir makes claude -p start a
# second Telegram poller and knock the main session's plugin offline.
unset TELEGRAM_STATE_DIR

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$ENV_FILE" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$ENV_FILE" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
export OWNER_TZ
# Saturday grocery spend (tracker currency) at or above which the Sunday nudge is skipped.
SUNDAY_MIN="${PANTRY_SUNDAY_MIN:-25}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
PANTRY_DIR="$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry"
# PANTRY_MSG_FILE lets the weekly run send its Saturday menu through this same
# path (see below); unset, it is the usual last_message.md.
MSG_FILE="${PANTRY_MSG_FILE:-$PANTRY_DIR/last_message.md}"
DAY_MSG_FILE="$PANTRY_DIR/day_message.md"
SKILL_DIR="$REPO_ROOT/.claude/skills/pantry"
LOG="$REPO_ROOT/.claude/scripts/logs/pantry.log"
mkdir -p "$(dirname "$LOG")" "$PANTRY_DIR"

HOUR=$(TZ="$OWNER_TZ" date +%H)
DOW=$(TZ="$OWNER_TZ" date +%u)   # 5 = Friday, 7 = Sunday
MODE="${1:-}"
SEND_ONLY=""
[ "${2:-}" = "--send-only" ] && SEND_ONLY=1
if [ -z "$MODE" ]; then
    case "$HOUR:$DOW" in
        20:5) MODE=weekly ;;
        09:7) MODE=sunday ;;
        20:*) MODE=tomorrow ;;
        *) exit 0 ;;
    esac
fi

echo "=== $(date -u) mode=$MODE ===" >> "$LOG"

# Owner's pause: a `paused` file in the pantry data folder stops cron runs; explicit modes still work.
if [ -z "${1:-}" ] && [ -e "$PANTRY_DIR/paused" ]; then
    echo "paused, nothing run" >> "$LOG"
    exit 0
fi

# pantry.sh delete <message_id>... removes superseded messages (ids are in the log).
if [ "$MODE" = "delete" ]; then
    shift
    DEL_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
    for id in "$@"; do
        R=$(curl -s --max-time 15 -d "chat_id=$OWNER_CHAT_ID" -d "message_id=$id" \
            "https://api.telegram.org/bot${DEL_TOKEN}/deleteMessage")
        echo "delete $id: $(echo "$R" | head -c 120)" | tee -a "$LOG"
    done
    exit 0
fi

# Sunday nudge only if Saturday had no real grocery run.
if [ "$MODE" = "sunday" ] && [ -z "$SEND_ONLY" ]; then
    SAT=$(TZ="$OWNER_TZ" date -d yesterday +%F)
    TOTAL=$(cd "$SKILL_DIR" && python3 scripts/pantry.py grocery-total --date "$SAT" 2>>"$LOG")
    if [ -n "$TOTAL" ] && python3 -c "import sys; sys.exit(0 if float(sys.argv[1]) >= float(sys.argv[2]) else 1)" "$TOTAL" "$SUNDAY_MIN"; then
        echo "Saturday groceries $TOTAL, Sunday nudge skipped" >> "$LOG"
        exit 0
    fi
fi

# A session that is editing the plan right now wins the race: wait until the
# pins and the week plan have been quiet for 3 minutes (at most 15) before the
# agent reads them, so a decision made a minute before the run is not overwritten.
if [ -z "$SEND_ONLY" ] && [ -z "${1:-}" ]; then
    PLAN_FILE="$OBSIDIAN_VAULT/_Dashboard/Week menu.md"
    for _ in $(seq 1 15); do
        NEWEST=$(stat -c %Y "$PANTRY_DIR/pins.json" "$PLAN_FILE" 2>/dev/null | sort -n | tail -1)
        [ -z "$NEWEST" ] || [ $(( $(date +%s) - NEWEST )) -ge 180 ] && break
        echo "plan touched $(( $(date +%s) - NEWEST ))s ago, waiting" >> "$LOG"
        sleep 60
    done
fi

if [ -z "$SEND_ONLY" ]; then
    rm -f "$MSG_FILE"
    [ "$MODE" = "weekly" ] && rm -f "$DAY_MSG_FILE"
    cd "$REPO_ROOT"
    claude -p "/pantry $MODE --cron" \
      --allowedTools 'Bash' 'Read' 'Write' 'Glob' \
      --permission-mode acceptEdits \
      >> "$LOG" 2>&1
    echo "claude exit: $?" >> "$LOG"
    # Friday 20:00: the weekly run also wrote Saturday's menu as a tomorrow-style
    # message; send it first, the same way a tomorrow run would (email + Telegram).
    if [ "$MODE" = "weekly" ] && [ -s "$DAY_MSG_FILE" ]; then
        PANTRY_MSG_FILE="$DAY_MSG_FILE" "$0" tomorrow --send-only
    fi
fi

if [ ! -s "$MSG_FILE" ]; then
    echo "no message written, nothing sent" >> "$LOG"
    exit 0
fi

# Email first and independently: a Telegram failure must not cost the letter.
if { [ "$MODE" = "weekly" ] || [ "$MODE" = "tomorrow" ]; } && [ -z "${PANTRY_NO_EMAIL:-}" ]; then
    if (cd "$SKILL_DIR" && python3 scripts/pantry.py email "$MSG_FILE") >> "$LOG" 2>&1; then
        echo "email sent" >> "$LOG"
    else
        echo "email failed" >> "$LOG"
    fi
fi

BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
if [ -z "$BOT_TOKEN" ]; then
    echo "no bot token, message not sent" >> "$LOG"
    exit 1
fi
# Table fences go out as an album of PNGs drawn from the email HTML, the plain
# text as the caption. A message without cached tables (the Sunday nudge), a
# render failure or a failed upload falls through to the text send below.
# PANTRY_TG_TEXT=1 forces text.
if [ -z "${PANTRY_TG_TEXT:-}" ]; then
    IMG_DIR="$HOME/.cache/ginarr-pantry"
    N=$(cd "$SKILL_DIR" && python3 scripts/pantry.py tg-images "$MSG_FILE" "$IMG_DIR" 2>>"$LOG")
    if [ -n "$N" ] && [ "$N" -gt 0 ]; then
        MEDIA=$(python3 -c '
import json, sys
n, cap = int(sys.argv[1]), open(sys.argv[2], encoding="utf-8").read()
print(json.dumps([dict(type="photo", media=f"attach://p{i}", **({"caption": cap} if i == 1 and cap else {}))
                  for i in range(1, n + 1)], ensure_ascii=False))' "$N" "$IMG_DIR/caption.txt")
        FILES=()
        for i in $(seq 1 "$N"); do FILES+=(-F "p$i=@$IMG_DIR/$i.png"); done
        # --form-string, not -F: with -F curl cuts the media JSON at the first ';' of the caption.
        RESP=$(curl -s --max-time 60 -F "chat_id=$OWNER_CHAT_ID" --form-string "media=$MEDIA" "${FILES[@]}" \
            "https://api.telegram.org/bot${BOT_TOKEN}/sendMediaGroup")
        if echo "$RESP" | grep -q '"ok":true'; then
            echo "sent as $N images, message_ids: $(echo "$RESP" | grep -o '"message_id":[0-9]*' | cut -d: -f2 | tr '\n' ' ')" >> "$LOG"
            exit 0
        fi
        echo "image send failed, falling back to text: $(echo "$RESP" | head -c 300)" >> "$LOG"
    fi
fi

# ``` fenced blocks (the menu table) go out as <pre> so the columns line up;
# if Telegram rejects the HTML, fall back to plain text.
HTML_FILE="$MSG_FILE.html"
(cd "$SKILL_DIR" && python3 scripts/pantry.py tg-html "$MSG_FILE") > "$HTML_FILE" 2>>"$LOG"
RESP=$(curl -s --max-time 15 \
    -d "chat_id=$OWNER_CHAT_ID" \
    -d "parse_mode=HTML" \
    --data-urlencode "text@$HTML_FILE" \
    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
if ! echo "$RESP" | grep -q '"ok":true'; then
    echo "html send failed, retrying plain: $(echo "$RESP" | head -c 300)" >> "$LOG"
    RESP=$(curl -s --max-time 15 \
        -d "chat_id=$OWNER_CHAT_ID" \
        --data-urlencode "text@$MSG_FILE" \
        "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
fi
rm -f "$HTML_FILE"
if echo "$RESP" | grep -q '"ok":true'; then
    echo "sent, message_id: $(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)" >> "$LOG"
else
    echo "send failed: $(echo "$RESP" | head -c 300)" >> "$LOG"
    exit 1
fi
