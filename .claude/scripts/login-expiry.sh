#!/bin/bash
# Claude login expiry reminder: keeps the nags `claude_login` (this server) and,
# optionally, `claude_login_remote` (another host running Claude Code sessions,
# GINARR_LOGIN_REMOTE_HOST) in sync with the end of the claude.ai sign-in. Here it
# backs the connector-dependent cron jobs (watch.sh, briefing.sh) and the Remote
# Control bridge; on the remote host it backs Remote Control of the sessions
# there, which come up "Not logged in" after a reboot once the sign-in has lapsed.
# The long-lived `claude setup-token` token cannot replace it: it does not see
# claude.ai connectors and does not carry Remote Control.
# Cron: 50 6 * * * (UTC), once a day. No agent: reads
# `claude auth status` here, and, when GINARR_LOGIN_REMOTE_HOST (an SSH alias)
# is set, over ssh the file /var/tmp/claude-login-status.json that a 06:40 UTC
# cron line of the account running Claude there writes ({loggedIn,
# loginExpiresAt, checkedAt} only). After a manual sign-in, run it by hand to
# drop the nag.
#
# `loginExpiresAt` is the latest end; the CLI warns that the sign-in may end up
# to three days earlier ("ends between 12-05 and 12-08"). The owner wants the
# reminder three days before the earliest end, so the nag starts LEAD_DAYS=6 days
# before `loginExpiresAt`. Once he signs in again the date moves forward and
# the next run deletes the nag. If he answers "done" without signing in,
# `nag.sh done` deletes the file and this script writes it again.
# Manual run: login-expiry.sh show — prints the dates, changes nothing.

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"
export PATH="$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin:$PATH"
export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"

LEAD_DAYS=6
STALE_DAYS=3
NAG_DIR="$GINARR_VAULT_ROOT/proactive/nag"
LOG="$REPO_ROOT/.claude/scripts/logs/login-expiry.log"
REMOTE_HOST="${GINARR_LOGIN_REMOTE_HOST:-}"
REMOTE_FILE=/var/tmp/claude-login-status.json
mkdir -p "$(dirname "$LOG")" "$NAG_DIR"

# Never inherit a token: the status must describe the shared sign-in.
unset CLAUDE_CODE_OAUTH_TOKEN ANTHROPIC_API_KEY

# parse <json> -> "LATEST EARLIEST START LOGGED AGE_DAYS"
# AGE_DAYS: age of the `checkedAt` field (remote file), 0 when absent.
parse() {
    printf '%s' "$1" | python3 -c "
import json, sys, datetime as d
now = d.datetime.now(d.timezone.utc)
try:
    s = json.load(sys.stdin)
except ValueError:
    print('- - - no 0'); sys.exit()
age = 0
c = s.get('checkedAt')
if c:
    try:
        age = (now - d.datetime.fromisoformat(c.replace('Z', '+00:00'))).days
    except ValueError:
        age = 99
e = s.get('loginExpiresAt')
if not s.get('loggedIn') or not e:
    print('- - - no', age); sys.exit()
t = d.datetime.fromisoformat(e.replace('Z', '+00:00')).astimezone(d.timezone.utc)
f = lambda x: x.strftime('%d.%m')
print(f(t), f(t - d.timedelta(days=3)), int((t - d.timedelta(days=$LEAD_DAYS)).timestamp()), 'yes', age)
"
}

# check <label> <nag-id> <json> <where> <how>
check() {
    local label=$1 nag="$NAG_DIR/$2.txt" json=$3 where=$4 how=$5
    local LATEST EARLIEST START LOGGED AGE
    read -r LATEST EARLIEST START LOGGED AGE < <(parse "$json")

    if [ "$SHOW" = 1 ]; then
        echo "$label: logged in: $LOGGED; ends between $EARLIEST and $LATEST; nag from $(date -u -d "@$START" +%F 2>/dev/null); status age ${AGE}d"
        return
    fi

    local text=""
    if [ -z "$json" ]; then
        text="No Claude sign-in status file $where: the cron line that writes it has never run (or the server is down). Check that it is in the crontab of the account running Claude there."
    elif [ "${AGE:-0}" -ge "$STALE_DAYS" ]; then
        text="The Claude sign-in status $where is ${STALE_DAYS}+ days old: the cron line that writes it is not running or the server is down. Check that it is alive."
    elif [ "$LOGGED" != "yes" ]; then
        text="The Claude sign-in $where is gone; Remote Control does not work there. $how"
    elif [ "$(date -u +%s)" -ge "$START" ]; then
        text="The Claude sign-in $where ends between $EARLIEST and $LATEST. $how"
    fi

    if [ -n "$text" ]; then
        if [ ! -e "$nag" ]; then
            printf 'hours: 9,13,19\ndays: 1-7\n%s\n' "$text" > "$nag"
            echo "=== $(date -u) $label: nag written: $text" >> "$LOG"
        fi
    elif [ -e "$nag" ]; then
        rm -f "$nag"
        echo "=== $(date -u) $label: signed in, ends $EARLIEST..$LATEST, nag removed" >> "$LOG"
    fi
}

SHOW=0
[ "${1:-}" = "show" ] && SHOW=1

check home claude_login "$(claude auth status 2>>"$LOG")" "on the Ginarr server" \
    "Open the Ginarr session and type ! claude auth login, or the cron jobs that use mail and calendar connectors and the Remote Control bridge will stop working."

if [ -n "$REMOTE_HOST" ]; then
    check remote claude_login_remote "$(timeout 20 ssh -o BatchMode=yes "$REMOTE_HOST" cat "$REMOTE_FILE" 2>>"$LOG")" "on $REMOTE_HOST" \
        "Log in to $REMOTE_HOST as the account running Claude, run claude auth login and restart the sessions there, or Remote Control to them will drop."
fi
