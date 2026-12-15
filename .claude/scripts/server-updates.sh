#!/bin/bash
# Daily Ubuntu updates on the owner's servers through ginarr-apt, report on Telegram.
# Cron: 30 3,4 * * * (UTC). Gates on 06:30 local time (OWNER_TZ), so DST needs no crontab edit.
# No agent: per host it runs `check`, then `upgrade` when something is pending,
# then `check` again to see what is left. Leftovers (phased updates, held packages)
# go to the log only, they are expected. Sends one message every run, a quiet day
# included, so the owner sees the job is alive. Never reboots:
# the owner answers "reboot X" and the bot session runs `ginarr-apt reboot`.
# Hosts come from GINARR_APT_HOSTS (environment or .claude/.env): space-separated
# SSH aliases, `local` for this machine; e.g. "apt-host-1 apt-host-2 local".
# Aliases not in the SSH config yet are skipped silently.
# Also reports a root filesystem at DISK_WARN% or more (plain `df`, no sudo), once on
# crossing and again only after DISK_STEP more points, so a full disk does not nag daily.
# A host may carry its own post-upgrade hook (installed there by the owner, see
# ginarr-apt); `upgrade` reports its result as a `POST_UPGRADE rc=N` line.
# Manual runs: `server-updates.sh now` (skip the time gate),
#              `server-updates.sh check` (check only, print, send nothing).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"
export PATH="$HOME/.local/bin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:$PATH"

OWNER_CHAT_ID="${OWNER_CHAT_ID:-$(grep -E '^OWNER_CHAT_ID=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"
OWNER_TZ="${OWNER_TZ:-$(grep -E '^OWNER_TZ=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2-)}"; OWNER_TZ="${OWNER_TZ:-Europe/Berlin}"
STATE_DIR="$REPO_ROOT/.claude/channels/telegram"
LOG="$REPO_ROOT/.claude/scripts/logs/server-updates.log"
mkdir -p "$(dirname "$LOG")"
WRAPPER=/usr/local/sbin/ginarr-apt
DISK_STATE="$HOME/.cache/ginarr-server-updates"
DISK_WARN=75
DISK_STEP=5
mkdir -p "$DISK_STATE"

# Space-separated SSH aliases; `local` is this machine. Remote first, own host last.
GINARR_APT_HOSTS="${GINARR_APT_HOSTS:-$(grep -E '^GINARR_APT_HOSTS=' "$REPO_ROOT/.claude/.env" 2>/dev/null | cut -d= -f2- | tr -d '"')}"
read -r -a HOSTS <<< "${GINARR_APT_HOSTS:-apt-host-1 apt-host-2 local}"

MODE="${1:-}"
if [ -z "$MODE" ] && [ "$(TZ="$OWNER_TZ" date +%H)" != "06" ]; then
    exit 0
fi

log() { echo "$(date -u +%FT%TZ) $*" >> "$LOG"; }

configured() {
    [ "$1" = local ] && return 0
    local hn
    hn=$(ssh -G "$1" 2>/dev/null | awk '/^hostname /{print $2}')
    [ -n "$hn" ] && [ "$hn" != "$1" ]
}

run() {  # run <alias> <action> <timeout-seconds>
    if [ "$1" = local ]; then
        timeout "$3" sudo -n "$WRAPPER" "$2"
    else
        timeout "$3" ssh -n -o BatchMode=yes -o ConnectTimeout=20 "$1" sudo -n "$WRAPPER" "$2"
    fi
}

disk() {  # disk <alias> -> "<use%> <avail-GB>" of /
    local out
    if [ "$1" = local ]; then
        out=$(df -P / 2>/dev/null | tail -1)
    else
        out=$(timeout 60 ssh -n -o BatchMode=yes -o ConnectTimeout=20 "$1" df -P / 2>/dev/null | tail -1)
    fi
    echo "$out" | awk '{gsub("%","",$5); if ($5 ~ /^[0-9]+$/) printf "%d %.1f\n", $5, $4/1048576}'
}

disk_line() {  # disk_line <alias> <label> -> report line or nothing; keeps per-host state
    local d pct avail last f="$DISK_STATE/disk_$1"
    d=$(disk "$1"); [ -z "$d" ] && { log "$1: disk check failed"; return; }
    pct=${d%% *}; avail=${d#* }
    log "$1: disk ${pct}% free ${avail}G"
    if [ "$pct" -lt "$DISK_WARN" ]; then rm -f "$f"; return; fi
    last=$(cat "$f" 2>/dev/null)
    [ -n "$last" ] && [ "$pct" -lt $((last + DISK_STEP)) ] && return
    echo "$pct" > "$f"
    echo "💾 $2: disk ${pct}% used, ${avail} GB free"
}

pending() { grep 'upgradable from' | cut -d/ -f1 | sort -u; }

short() {  # first 8 names, then "and N more"
    local n
    n=$(echo "$1" | grep -c .)
    if [ "$n" -le 8 ]; then
        echo "$1" | paste -sd, - | sed 's/,/, /g'
    else
        echo "$(echo "$1" | head -8 | paste -sd, - | sed 's/,/, /g') and $((n - 8)) more"
    fi
}

REPORT=""
SEND=0
log "run start mode=${MODE:-cron}"

for alias in "${HOSTS[@]}"; do
    label="$alias"; [ "$alias" = local ] && label="this host"
    if ! configured "$alias"; then
        log "$alias: not configured, skipped"
        continue
    fi

    BEFORE=$(run "$alias" check 300 2>>"$LOG"); rc=$?
    if [ $rc -ne 0 ]; then
        log "$alias: check failed rc=$rc"
        REPORT+="❌ $label: check failed (code $rc)"$'\n'
        SEND=1
        continue
    fi
    BEFORE_PKGS=$(echo "$BEFORE" | pending)

    if [ "$MODE" = check ]; then
        REPORT+="$label: pending $(echo "$BEFORE_PKGS" | grep -c .)"
        [ -n "$BEFORE_PKGS" ] && REPORT+=" ($(short "$BEFORE_PKGS"))"
        echo "$BEFORE" | grep -q REBOOT_REQUIRED && REPORT+=", reboot needed"
        REPORT+=", disk $(disk "$alias" | awk '{print $1"%, "$2" GB free"}')"
        REPORT+=$'\n'
        continue
    fi

    LINE=""
    AFTER="$BEFORE"
    if [ -n "$BEFORE_PKGS" ]; then
        UP=$(run "$alias" upgrade 3600 2>&1); rc=$?
        echo "$UP" >> "$LOG"
        if [ $rc -ne 0 ]; then
            log "$alias: upgrade failed rc=$rc"
            LINE="❌ $label: upgrade failed (code $rc), see server-updates.log"
            SEND=1
        fi
        HOOK_RC=$(echo "$UP" | sed -n 's/^POST_UPGRADE rc=\([0-9]*\)$/\1/p' | tail -1)
        AFTER=$(run "$alias" check 300 2>>"$LOG") || AFTER="$BEFORE"
        AFTER_PKGS=$(echo "$AFTER" | pending)
        DONE=$(comm -23 <(echo "$BEFORE_PKGS") <(echo "$AFTER_PKGS") | grep .)
        if [ -z "$LINE" ] && [ -n "$DONE" ]; then
            LINE="✅ $label: upgraded $(echo "$DONE" | grep -c .) ($(short "$DONE"))"
            SEND=1
        fi
        log "$alias: before=$(echo "$BEFORE_PKGS" | grep -c .) done=$(echo "$DONE" | grep -c .) left=$(echo "$AFTER_PKGS" | grep -c .)"
    else
        log "$alias: nothing pending"
    fi

    if [ -n "${HOOK_RC:-}" ] && [ "$HOOK_RC" != 0 ]; then
        H="❌ post-upgrade hook failed (code $HOOK_RC), see /var/log/ginarr-apt.log on the host"
        if [ -n "$LINE" ]; then LINE+="; $H"; else LINE="$label: $H"; fi
        SEND=1
    fi
    HOOK_RC=""

    if echo "$AFTER" | grep -q REBOOT_REQUIRED; then
        WHY=$(echo "$AFTER" | sed -n '/REBOOT_REQUIRED/,$p' | tail -n +2 | grep . | sort -u)
        R="🔁 reboot needed"
        [ -n "$WHY" ] && R+=" ($(short "$WHY"))"
        if [ -n "$LINE" ]; then LINE+="; $R"; else LINE="$label: $R"; fi
        SEND=1
    fi
    [ -z "$LINE" ] && LINE="✔️ $label: no updates"
    REPORT+="$LINE"$'\n'

    DLINE=$(disk_line "$alias" "$label")
    if [ -n "$DLINE" ]; then
        REPORT+="$DLINE"$'\n'
        SEND=1
    fi
done

if [ "$MODE" = check ]; then
    printf '%s' "$REPORT"
    exit 0
fi

log "run done changes=$SEND"

TEXT="Servers: updates and disk

${REPORT}"
if echo "$REPORT" | grep -q 'reboot needed'; then
    TEXT+="
I never reboot on my own. Reply \"reboot <server>\" when it suits you."
fi

BOT_TOKEN=$(grep -E '^TELEGRAM_BOT_TOKEN=' "$STATE_DIR/.env" 2>/dev/null | cut -d= -f2-)
if [ -z "$BOT_TOKEN" ]; then
    log "no bot token, report not sent"
    exit 1
fi
RESP=$(curl -s --max-time 15 -d "chat_id=$OWNER_CHAT_ID" --data-urlencode "text=$TEXT" \
    "https://api.telegram.org/bot${BOT_TOKEN}/sendMessage")
if echo "$RESP" | grep -q '"ok":true'; then
    log "report sent"
else
    log "send failed: $(echo "$RESP" | head -c 300)"
    exit 1
fi
