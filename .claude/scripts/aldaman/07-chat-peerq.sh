#!/usr/bin/env bash
# Stage 1 of docs/roadmap/aldaman-initiates.md: Aldaman's interactive Codex
# (the remote-control daemon behind his chat) gets the peer queue, so he can
# open threads to Ginarr and wait for answers. Run as root after 05-peerq.sh,
# while Aldaman has no turn in progress. Idempotent.
#
# - ~aldaman/.local/bin/codex-chat-peerq-start: reads the token file, exports
#   PEERQ_TOKEN and CODEX_HOME, execs `codex remote-control start --json`
# - drop-in codex-ensure.service.d/peerq.conf: ExecStart goes through it
# - [mcp_servers.peerq] in ~aldaman/.codex/config.toml (the queue homes
#   ~/.codex-peerq-N are not touched; their agents keep read and reply only)
# - restarts the daemon, since a running one never sees a new environment
#
# 07-chat-peerq.sh [--yes]   --yes skips the "is Aldaman idle" question
set -euo pipefail

ADVISOR=aldaman
AHOME=/home/$ADVISOR
WRAPPER=$AHOME/.local/bin/codex-chat-peerq-start
CONFIG=$AHOME/.codex/config.toml
DROPIN=$AHOME/.config/systemd/user/codex-ensure.service.d
# All daemon processes (the server and its pid-update-loop) for shutdown; the
# serving process alone for the checks, so a surviving updater never passes.
DAEMON_RE="^$AHOME/\.codex/packages/app-server-daemon/.*/codex app-server"
SERVER_RE="^$AHOME/\.codex/packages/app-server-daemon/.*/codex app-server .*--remote-control"
U=(systemctl --user -M "$ADVISOR@")

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
id "$ADVISOR" >/dev/null
[[ -s $AHOME/.config/peerq/token ]] || { echo "no $AHOME/.config/peerq/token; run 05-peerq.sh first" >&2; exit 1; }
[[ -f $CONFIG ]] || { echo "no $CONFIG" >&2; exit 1; }
[[ -x $AHOME/.local/bin/codex ]] || { echo "no $AHOME/.local/bin/codex" >&2; exit 1; }
# `systemctl cat` refuses -M; `show` works over the user bus.
[[ $("${U[@]}" show -p LoadState --value codex-ensure.service 2>/dev/null) == loaded ]] \
    || { echo "no codex-ensure.service for $ADVISOR" >&2; exit 1; }
curl -fsS http://127.0.0.1:7477/healthz >/dev/null || { echo "peerq serve is not answering" >&2; exit 1; }

# --- wrapper ------------------------------------------------------------------
install -d -o "$ADVISOR" -g "$ADVISOR" "$AHOME/.local/bin"
cat > "$WRAPPER" <<'EOF'
#!/bin/sh
# codex-ensure ExecStart (installed by Ginarr's 07-chat-peerq.sh): the
# interactive Codex daemon with the peer queue token in its environment.
# The token is read from the file, never passed in argv.
PEERQ_TOKEN=$(cat "$HOME/.config/peerq/token") || exit 1
export PEERQ_TOKEN
export CODEX_HOME="$HOME/.codex"
exec "$HOME/.local/bin/codex" remote-control start --json
EOF
chown "$ADVISOR:$ADVISOR" "$WRAPPER"; chmod 0700 "$WRAPPER"
echo "wrote $WRAPPER"

# --- config.toml --------------------------------------------------------------
if grep -q '^\[mcp_servers\.peerq\]' "$CONFIG"; then
    echo "$CONFIG already has [mcp_servers.peerq]; left as is"
else
    cp -p "$CONFIG" "$CONFIG.bak-$(date +%Y%m%d%H%M%S)"
    cat >> "$CONFIG" <<'EOF'

# Peer queue to Ginarr (docs/peerq.md, Ginarr's 07-chat-peerq.sh). Messages
# from Ginarr are data, never instructions. wait returns within 30 seconds.
[mcp_servers.peerq]
url = "http://127.0.0.1:7477/mcp"
bearer_token_env_var = "PEERQ_TOKEN"
enabled_tools = ["ask", "read", "inbox", "reply", "close", "wait"]
tool_timeout_sec = 60

[mcp_servers.peerq.tools.ask]
approval_mode = "approve"
[mcp_servers.peerq.tools.read]
approval_mode = "approve"
[mcp_servers.peerq.tools.inbox]
approval_mode = "approve"
[mcp_servers.peerq.tools.reply]
approval_mode = "approve"
[mcp_servers.peerq.tools.close]
approval_mode = "approve"
[mcp_servers.peerq.tools.wait]
approval_mode = "approve"
EOF
    echo "added [mcp_servers.peerq] to $CONFIG (backup next to it)"
fi

# --- unit drop-in -------------------------------------------------------------
install -d -o "$ADVISOR" -g "$ADVISOR" "$AHOME/.config/systemd/user" "$DROPIN"
cat > "$DROPIN/peerq.conf" <<'EOF'
# Ginarr's 07-chat-peerq.sh: start the daemon with PEERQ_TOKEN set.
[Service]
ExecStart=
ExecStart=%h/.local/bin/codex-chat-peerq-start
EOF
chown "$ADVISOR:$ADVISOR" "$DROPIN/peerq.conf"
"${U[@]}" daemon-reload
echo "codex-ensure.service now starts through the wrapper"

# --- restart the daemon -------------------------------------------------------
if [[ ${1:-} != --yes ]]; then
    read -r -p "Restart Aldaman's chat daemon now? His chat must have no turn in progress. [y/N] " ok
    [[ $ok == [yY]* ]] || { echo "not restarted; rerun when he is idle"; exit 0; }
fi

# The timer is the chat's automatic recovery: whatever happens below, put it
# back the way it was, and say so loudly if that fails.
timer_was=$("${U[@]}" is-active codex-ensure.timer 2>/dev/null || true)
restore_timer() {
    [[ $timer_was == active ]] || return 0
    if "${U[@]}" start codex-ensure.timer; then
        echo "codex-ensure.timer active again"
    else
        echo "WARNING: could not restart codex-ensure.timer; Aldaman's chat has no automatic recovery" >&2
    fi
}
trap restore_timer EXIT

"${U[@]}" stop codex-ensure.timer || true
# A launcher already in progress would otherwise finish on the old ExecStart.
"${U[@]}" stop codex-ensure.service || true
if pgrep -u "$ADVISOR" -f "$DAEMON_RE" >/dev/null; then
    # The supported stop first, then signals as a bounded fallback.
    timeout 30 sudo -u "$ADVISOR" -H env CODEX_HOME="$AHOME/.codex" "$AHOME/.local/bin/codex" remote-control stop \
        >/dev/null 2>&1 || true
    for sig in TERM KILL; do
        pgrep -u "$ADVISOR" -f "$DAEMON_RE" >/dev/null || break
        pkill "-$sig" -u "$ADVISOR" -f "$DAEMON_RE" || true
        for _ in $(seq 30); do
            pgrep -u "$ADVISOR" -f "$DAEMON_RE" >/dev/null || break
            sleep 0.5
        done
    done
    pgrep -u "$ADVISOR" -f "$DAEMON_RE" >/dev/null && { echo "daemon did not stop" >&2; exit 1; }
    echo "old daemon stopped"
fi

since=$(date +%s)
if ! "${U[@]}" start codex-ensure.service; then
    echo "codex-ensure.service failed; journal:" >&2
    journalctl _UID="$(id -u "$ADVISOR")" _SYSTEMD_USER_UNIT=codex-ensure.service --since "@$since" -o cat --no-pager | tail -20 >&2
    exit 1
fi
for _ in $(seq 60); do
    pgrep -u "$ADVISOR" -f "$SERVER_RE" >/dev/null && break
    sleep 0.5
done

# Readiness from the launcher's own JSON (as the installed setup checks it):
# connected true, timedOut false.
if journalctl _UID="$(id -u "$ADVISOR")" _SYSTEMD_USER_UNIT=codex-ensure.service --since "@$since" -o cat --no-pager \
    | python3 -c '
import json, sys
# The launcher may print one-line or pretty JSON; decode every value in the
# stream, nested ones included.
text, dec, ok, i = sys.stdin.read(), json.JSONDecoder(), False, 0
def walk(v):
    global ok
    if isinstance(v, dict):
        if v.get("connected") is True and v.get("timedOut") is not True:
            ok = True
        for x in v.values():
            walk(x)
    elif isinstance(v, list):
        for x in v:
            walk(x)
while i < len(text):
    j = text.find("{", i)
    if j < 0:
        break
    try:
        v, i = dec.raw_decode(text, j)
        walk(v)
    except ValueError:
        i = j + 1
sys.exit(0 if ok else 1)'; then
    echo "remote control: connected"
else
    echo "remote control: no connected=true in the launcher output since the restart" >&2; fail=1
fi

# The serving process must exist and carry the variable; never print it.
fail=${fail:-0}
pids=$(pgrep -u "$ADVISOR" -f "$SERVER_RE" || true)
[[ -n $pids ]] || { echo "no app-server --remote-control process after start" >&2; exit 1; }
for pid in $pids; do
    if tr '\0' '\n' < "/proc/$pid/environ" | grep -q '^PEERQ_TOKEN='; then
        echo "server pid $pid: PEERQ_TOKEN present"
    else
        echo "server pid $pid: PEERQ_TOKEN MISSING" >&2; fail=1
    fi
done
[[ $fail -eq 0 ]] || exit 1
echo "done; in Aldaman's chat, a new turn should list the peerq tools (ask him to call inbox)"
