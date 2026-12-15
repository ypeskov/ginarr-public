#!/usr/bin/env bash
# peerq v2 (docs/roadmap/peerq-v2.md): a CODEX_HOME of the queue with its own
# login. `06-peerq-home.sh` (N=1, stage A) gives the queue its first home, so
# the worker stops sharing auth.json with Aldaman's interactive chat;
# `06-peerq-home.sh N` (stage C′) adds home N to the pool in worker.json
# `homes`, one more agent at a time. Run as root after Ginarr has rebuilt
# apps/peerq/bin/peerq; the owner answers one `codex login --device-auth`
# per new home. Idempotent: an existing login is kept, sessions.json is
# archived only once.
#
# Never copies auth.json, never logs out of ~/.codex, never touches last_refresh.
set -euo pipefail

# The repo is the clone this script lives in (it sits at
# <repo>/.claude/scripts/aldaman/); OWNER is the Unix user that owns that
# clone, the account the bot and peerq-serve run as.
REPO=$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../../.." && pwd)
[[ -d $REPO/apps/peerq ]] || { echo "$REPO is not a Ginarr clone (no apps/peerq)" >&2; exit 1; }
OWNER=$(stat -c %U "$REPO")
ADVISOR=aldaman
AHOME=/home/$ADVISOR
N=${1:-1}
[[ $N =~ ^[1-6]$ ]] || { echo "home number 1..6" >&2; exit 1; }
QHOME=$AHOME/.codex-peerq-$N
CODEX=$AHOME/.local/bin/codex
SRC_BIN=$REPO/apps/peerq/bin/peerq
TEMPLATE=$REPO/apps/peerq/codex-home/config.toml
WCONF=$AHOME/.config/peerq/worker.json
STATE=$AHOME/.local/share/peerq-worker

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
[[ -x "$SRC_BIN" ]] || { echo "$SRC_BIN missing; Ginarr runs apps/peerq/build.sh first" >&2; exit 1; }
[[ -e "$WCONF" ]] || { echo "$WCONF missing; run 05-peerq.sh first" >&2; exit 1; }
(( N == 1 )) || grep -q '"codex_home"' "$WCONF" || { echo "set up home 1 first: $0" >&2; exit 1; }
as_adv() { sudo -u "$ADVISOR" -H "$@"; }
peerq_status() { sudo -u "$OWNER" PEERQ_TOKEN_FILE=/home/$OWNER/.config/peerq/token /usr/local/bin/peerq status; }
# Plain grep reads to EOF: with -q and pipefail an early exit reads as "idle".
job_running() { peerq_status | grep '"running"' >/dev/null; }

install -d -m 0700 -o "$ADVISOR" -g "$ADVISOR" "$QHOME"
install -m 0600 -o "$ADVISOR" -g "$ADVISOR" "$TEMPLATE" "$QHOME/config.toml"
# Aldaman's standing instructions stay one file: linked, not copied.
for f in AGENTS.md; do
    if [[ -e "$AHOME/.codex/$f" && ! -e "$QHOME/$f" ]]; then
        ln -s "$AHOME/.codex/$f" "$QHOME/$f"
        chown -h "$ADVISOR:$ADVISOR" "$QHOME/$f"
        echo "linked $f from ~/.codex"
    fi
done
# The launcher must work outside ~/.codex before the worker is touched.
as_adv env CODEX_HOME="$QHOME" "$CODEX" --version >/dev/null \
    || { echo "codex does not start with CODEX_HOME=$QHOME" >&2; exit 1; }

install -m 0755 -o root -g root "$SRC_BIN" /usr/local/bin/peerq
echo "installed /usr/local/bin/peerq $(/usr/local/bin/peerq version)"

# Let a running job finish instead of killing it (up to 25 minutes).
for i in $(seq 300); do
    job_running || break
    (( i == 1 )) && echo "waiting for the running job to finish..."
    sleep 5
done
job_running && { echo "a job is still running; try again later" >&2; exit 1; }
systemctl --user -M "$ADVISOR@" stop peerq-worker.service
echo "worker stopped"
# The server must run this build before the pool starts: an older one ignores
# home= on claims and would send follow-ups to the wrong home.
systemctl --user -M "$OWNER@" restart peerq-serve.service
for _ in $(seq 20); do
    curl -fsS http://127.0.0.1:7477/healthz >/dev/null 2>&1 && break
    sleep 0.5
done
curl -fsS http://127.0.0.1:7477/healthz >/dev/null || { echo "peerq serve is not answering; worker left stopped" >&2; exit 1; }
echo "server restarted on $(/usr/local/bin/peerq version)"

if [[ ! -s "$QHOME/auth.json" ]]; then
    echo
    echo "=== login for the queue home: open the link, enter the code ==="
    as_adv env CODEX_HOME="$QHOME" "$CODEX" login --device-auth
fi
as_adv env CODEX_HOME="$QHOME" "$CODEX" login status
[[ -s "$QHOME/auth.json" ]] || { echo "no auth.json in $QHOME after login" >&2; exit 1; }
chmod 0600 "$QHOME/auth.json"

# The old session map points at ~/.codex rollouts; keep it, start a new one.
if ! grep -q '"codex_home"' "$WCONF" && [[ -e "$STATE/sessions.json" ]]; then
    mv "$STATE/sessions.json" "$STATE/sessions.json.pre-home-$(date -u +%Y%m%dT%H%M%SZ)"
    echo "archived sessions.json"
fi
# codex_home, and connectors off in args written by an older 05-peerq.sh.
python3 - "$WCONF" "$QHOME" "$N" <<'EOF'
import json, os, sys
path, home, n = sys.argv[1:]
with open(path) as f:
    cfg = json.load(f)
if n == "1":
    cfg["codex_home"] = home
else:
    # The pool: the first home stays primary, it holds the older sessions.
    homes = cfg.get("homes") or [cfg["codex_home"]]
    if home not in homes:
        homes.append(home)
        print(f"worker.json: homes += {home}")
    cfg["homes"] = homes
for key in ("args", "resume_args"):
    args = cfg.get(key)
    if args and "features.apps=false" not in args:
        args += ["-c", "features.apps=false"]
        print(f"worker.json: {key} += features.apps=false")
tmp = path + ".tmp"
with open(tmp, "w") as f:
    json.dump(cfg, f, indent=2)
    f.write("\n")
os.chmod(tmp, 0o600)
os.replace(tmp, path)
EOF
chown "$ADVISOR:$ADVISOR" "$WCONF"
echo "worker.json: home $N = $QHOME"

systemctl --user -M "$ADVISOR@" start peerq-worker.service
sleep 2
echo "peerq-worker $(systemctl --user -M "$ADVISOR@" is-active peerq-worker.service)"
journalctl --user -M "$ADVISOR@" -u peerq-worker.service -n 3 --no-pager -o cat || true
echo "home $N in use; Ginarr runs the acceptance checks (status: stores split, refresh independence not verified)"
