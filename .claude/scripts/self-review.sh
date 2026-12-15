#!/bin/bash
# Nightly self-review: read yesterday's owner conversation, write a report of
# what worked and what failed with 0-3 candidate rules, and tell the owner in
# one Telegram line when there are proposals.
# Cron (NOT installed yet, waits for the owner's go): 10 22,23 * * *
# (UTC). The script picks the run from local time (OWNER_TZ), so it fires
# exactly once at 01:10 local across DST and reviews the local day that just
# ended.
#   self-review.sh             cron run (time-gated)
#   self-review.sh now [DATE]  manual run, no time gate; DATE defaults to yesterday (local time)
# SELF_REVIEW_APPLY=1 (in .claude/.env or the environment) lets the run make
# at most one small rule edit a night; this script checks the diff with
# review_day.py guard, then commits, pushes and reports the hash. Default 0:
# proposals only. The agent run is capped at 15 minutes.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# Long-lived token from `claude setup-token`: no connectors are needed here,
# and a headless run then never refreshes the shared credentials file.
[ -r "$HOME/.claude-oauth-token" ] && export CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-oauth-token")"

# Same guard as briefing.sh: an inherited state dir makes claude -p start a
# second Telegram poller and knock the main session's plugin offline.
unset TELEGRAM_STATE_DIR

export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"
OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
export OWNER_TZ; OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
HELPER="$REPO_ROOT/.claude/skills/self-review/scripts/review_day.py"
CACHE="$HOME/.cache/ginarr-self-review"
TRANSCRIPT="$CACHE/transcript.txt"
MSG="$CACHE/message.txt"
CHANGE="$CACHE/change.txt"
COMMIT_MSG="$CACHE/commit_msg.txt"
OUT_MSG="$CACHE/outgoing.txt"
MODEL="${SELF_REVIEW_MODEL:-claude-opus-5-5}"
LOG="$REPO_ROOT/.claude/scripts/logs/self-review.log"
mkdir -p "$(dirname "$LOG")" "$CACHE"

MODE="${1:-}"
if [ "$MODE" != "now" ]; then
    case "$(TZ="$OWNER_TZ" date +%H:%M)" in
        01:1?) ;;
        *) exit 0 ;;
    esac
fi
DAY="${2:-$(TZ="$OWNER_TZ" date -d yesterday +%F)}"

exec 9>"$CACHE/lock"
if ! flock -n 9; then
    echo "=== $(date -u) [$DAY] another run holds the lock, skipped ===" >> "$LOG"
    exit 0
fi

echo "=== $(date -u) [$DAY]${MODE:+ [$MODE]} ===" >> "$LOG"

REPORT_DIR="$GINARR_VAULT_ROOT/proactive/self_review"
REPORT="$REPORT_DIR/$DAY.md"
if [ ! -d "$GINARR_VAULT_ROOT" ]; then
    echo "vault not found" >> "$LOG"
    exit 1
fi
if [ -e "$REPORT" ]; then
    echo "report exists, skipped" >> "$LOG"
    exit 0
fi

TURNS=$(python3 "$HELPER" count "$DAY" 2>>"$LOG")
if [ "${TURNS:-0}" -eq 0 ]; then
    echo "no owner conversation, nothing written" >> "$LOG"
    exit 0
fi
echo "owner turns: $TURNS" >> "$LOG"
mkdir -p "$REPORT_DIR"
python3 "$HELPER" extract "$DAY" > "$TRANSCRIPT" 2>>"$LOG"

send() {  # $1 = file; silent push, the run is at night
    local BOT_TOKEN RESP
    BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
    if [ -z "$BOT_TOKEN" ]; then
        echo "no bot token, message not sent" >> "$LOG"
        return 1
    fi
    sed -i 's/\xe2\x80\x94/-/g' "$1"   # no em-dashes in chat
    RESP=$(curl -s --max-time 15 \
        -d "chat_id=$OWNER_CHAT_ID" \
        -d "disable_notification=true" \
        -d "disable_web_page_preview=true" \
        --data-urlencode "text@$1" \
        "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
    if echo "$RESP" | grep -q '"ok":true'; then
        echo "sent, message_id: $(echo "$RESP" | grep -o '"message_id":[0-9]*' | head -1 | cut -d: -f2)" >> "$LOG"
    else
        echo "send failed: $(echo "$RESP" | head -c 300)" >> "$LOG"
        return 1
    fi
}

# Link to the report in the vault viewer; empty GINARR_VAULT_VIEWER_URL sends the path.
LINK="${GINARR_VAULT_VIEWER_URL:-vault:}/Auto-Wiki/proactive/self_review/$DAY.md"

# Apply mode needs a clean, up-to-date tree: never mix the edit with the
# owner's uncommitted work, never push on top of a stale main.
cd "$REPO_ROOT"
REVIEW_MODE=propose
if [ "${SELF_REVIEW_APPLY:-0}" = "1" ]; then
    if [ -n "$(git status --porcelain)" ]; then
        echo "apply: working tree not clean, proposals only" >> "$LOG"
    elif ! git pull --ff-only -q >> "$LOG" 2>&1; then
        echo "apply: git pull failed, proposals only" >> "$LOG"
    else
        REVIEW_MODE=apply
    fi
fi
HEAD_BEFORE=$(git rev-parse HEAD)
STATUS_BEFORE=$(git status --porcelain)

TOOLS=('Read' 'Write' 'Glob' 'Grep')
[ "$REVIEW_MODE" = "apply" ] && TOOLS+=('Edit')
rm -f "$MSG" "$CHANGE" "$COMMIT_MSG" "$OUT_MSG"

timeout 900 claude -p "/self-review --cron date=$DAY mode=$REVIEW_MODE transcript=$TRANSCRIPT report=$REPORT msg=$MSG change=$CHANGE commit_msg=$COMMIT_MSG" \
  --model "$MODEL" \
  --allowedTools "${TOOLS[@]}" \
  --permission-mode acceptEdits \
  >> "$LOG" 2>&1
echo "claude exit: $? (mode $REVIEW_MODE)" >> "$LOG"

if [ ! -s "$REPORT" ]; then
    echo "no report written" >> "$LOG"
fi

# Propose mode never edits the repo, but a live session may commit or edit
# in parallel, so a change here is only logged and nothing is touched.
if [ "$REVIEW_MODE" = "propose" ] && { [ "$(git rev-parse HEAD)" != "$HEAD_BEFORE" ] \
        || [ "$(git status --porcelain)" != "$STATUS_BEFORE" ]; }; then
    echo "note: repo changed during a propose run (a live session?), left as is" >> "$LOG"
fi

# Apply mode commits only on top of the HEAD it started from.
if [ "$REVIEW_MODE" = "apply" ] && [ "$(git rev-parse HEAD)" != "$HEAD_BEFORE" ]; then
    echo "apply: HEAD moved during the run, nothing committed or pushed" >> "$LOG"
    printf 'Self-review: another commit landed in the repo while I was thinking; my edit is not committed. Check git status.\n' > "$OUT_MSG"
    send "$OUT_MSG"
    exit 1
fi

if [ "$REVIEW_MODE" = "apply" ] && [ -n "$(git status --porcelain)" ]; then
    if python3 "$HELPER" guard >> "$LOG" 2>&1 \
        && [ -s "$COMMIT_MSG" ] && ! grep -qiE 'co-authored|claude-session|generated with' "$COMMIT_MSG"; then
        FILE=$(git status --porcelain | head -1 | cut -c4-)
        git add -- "$FILE"
        if git -c user.name="${GIT_AUTHOR_NAME:-Ginarr Owner}" -c user.email="${GIT_AUTHOR_EMAIL:-owner@example.com}" \
            commit -q -F "$COMMIT_MSG" >> "$LOG" 2>&1; then
            HASH=$(git rev-parse --short HEAD)
            echo "committed $HASH: $FILE" >> "$LOG"
            PUSHED="pushed"
            if ! git push -q >> "$LOG" 2>&1; then
                echo "push failed" >> "$LOG"
                PUSHED="push failed, the commit is local only"
            fi
            WHAT=$(head -1 "$CHANGE" 2>/dev/null)
            printf 'Self-review: %s Commit %s (%s), undo: git revert %s\n%s\n' \
                "${WHAT:-edited $FILE.}" "$HASH" "$PUSHED" "$HASH" "$LINK" > "$OUT_MSG"
            send "$OUT_MSG"
            exit 0
        fi
        echo "commit failed" >> "$LOG"
        git reset -q HEAD -- "$FILE" >> "$LOG" 2>&1
    else
        echo "change rejected (guard or commit message)" >> "$LOG"
    fi
    # The tree was clean before the run. Revert only the files the agent may
    # edit (CLAUDE.md, a SKILL.md); anything else is left alone and flagged,
    # in case the owner was working in parallel.
    git status --porcelain >> "$LOG"
    git checkout -q -- CLAUDE.md $(git ls-files -m -- '.claude/skills/*/SKILL.md') >> "$LOG" 2>&1
    git clean -fq -- '.claude/skills/*/SKILL.md' >> "$LOG" 2>&1
    LEFT=$(git status --porcelain)
    [ -n "$LEFT" ] && echo "left untouched: $LEFT" >> "$LOG"
    {
        printf 'Self-review: the rule edit was not applied, it failed the checks; left as a proposal.\n'
        [ -n "$LEFT" ] && printf 'The repo has other uncommitted changes; left them alone.\n'
        [ -s "$MSG" ] && cat "$MSG"
    } > "$MSG.rejected"
    mv "$MSG.rejected" "$MSG"
fi

if [ ! -s "$MSG" ]; then
    echo "no proposals, silent" >> "$LOG"
    exit 0
fi
{ cat "$MSG"; printf '\n%s\n' "$LINK"; } > "$OUT_MSG"
send "$OUT_MSG"
