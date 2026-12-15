#!/usr/bin/env bash
# Step 2 of the Aldaman plan: install peer-queue (docs/peerq.md). Run as root
# after Ginarr has built apps/peerq/bin/peerq. Idempotent: tokens are made
# once, configs that exist are kept (serve.json participants are re-derived
# from the token files so they always match; other participants and every
# other key of an entry, e.g. what 09-peerq-imager.sh adds, are kept).
#
# - /usr/local/bin/peerq
# - OWNER (ginarr): ~/.config/peerq/{token,serve.json,notify.json}, user units
#   peerq-serve and peerq-notify
# - aldaman:  ~/.config/peerq/{token,worker.json}, user unit peerq-worker
set -euo pipefail

# The repo is the clone this script lives in (it sits at
# <repo>/.claude/scripts/aldaman/); OWNER is the Unix user that owns that
# clone, the account the bot and peerq-serve run as.
REPO=$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../../.." && pwd)
[[ -d $REPO/apps/peerq ]] || { echo "$REPO is not a Ginarr clone (no apps/peerq)" >&2; exit 1; }
OWNER=$(stat -c %U "$REPO")
ADVISOR=aldaman
SRC_BIN=$REPO/apps/peerq/bin/peerq
UNITS=$REPO/apps/peerq/systemd

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
[[ -x "$SRC_BIN" ]] || { echo "$SRC_BIN missing; Ginarr runs apps/peerq/build.sh first" >&2; exit 1; }
id "$ADVISOR" >/dev/null || { echo "run 01-user.sh first" >&2; exit 1; }

install -m 0755 -o root -g root "$SRC_BIN" /usr/local/bin/peerq
echo "installed /usr/local/bin/peerq $(/usr/local/bin/peerq version)"

conf_dir() { echo "/home/$1/.config/peerq"; }

make_token() {  # user
    local dir; dir=$(conf_dir "$1")
    install -d -m 0700 -o "$1" -g "$1" "$dir"
    if [[ ! -s "$dir/token" ]]; then
        /usr/local/bin/peerq token | awk '/^token:/ {print $2}' > "$dir/token"
        echo "new token for $1"
    fi
    chown "$1:$1" "$dir/token"; chmod 0600 "$dir/token"
}
make_token "$OWNER"
make_token "$ADVISOR"

# serve.json: participants from the token files, everything else kept.
python3 - "$(conf_dir "$OWNER")" "$(conf_dir "$ADVISOR")" <<'EOF'
import hashlib, json, os, sys
owner_dir, advisor_dir = sys.argv[1:]
path = os.path.join(owner_dir, "serve.json")
cfg = {"listen": "127.0.0.1:7477", "data": "~/.local/share/peerq", "limits": {}}
if os.path.exists(path):
    with open(path) as f:
        cfg = json.load(f)
def sha(path):
    with open(path) as f:
        return hashlib.sha256(f.read().strip().encode()).hexdigest()
# The managed entries (ginarr, aldaman, tgbot once its token exists) get
# their token hash and worker flag re-derived, nothing else; every other key
# of theirs (kinds, ask_to, scoped_tokens...) and every other participant
# is kept as it is.
parts = cfg.get("participants") or {}
def update(name, **fields):
    p = parts.get(name) or {}
    p.update(fields)
    parts[name] = p
    return p
update("ginarr", token_sha256=sha(os.path.join(owner_dir, "token")))
update("aldaman", token_sha256=sha(os.path.join(advisor_dir, "token")), worker=True)
# tgbot, the Telegram bot (images only), once 09-peerq-imager.sh has made its token.
ktoken = os.path.join(owner_dir, "tgbot.token")
if os.path.exists(ktoken):
    p = update("tgbot", token_sha256=sha(ktoken))
    p.setdefault("kinds", ["image"])
    p.setdefault("ask_to", ["aldaman"])
cfg["participants"] = parts
tmp = path + ".tmp"
with open(tmp, "w") as f:
    json.dump(cfg, f, indent=2)
    f.write("\n")
os.chmod(tmp, 0o600)
os.replace(tmp, path)
EOF
chown "$OWNER:$OWNER" "$(conf_dir "$OWNER")/serve.json"

# notify.json: Telegram line per message on the queue, both directions (feed
# mode, owner 2026-10-23). An existing file is kept; one without "mode" stays
# in inbox mode (a line only for Aldaman's threads) until "mode": "feed" is added.
NCONF="$(conf_dir "$OWNER")/notify.json"
if [[ ! -e "$NCONF" ]]; then
    cat > "$NCONF" <<EOF
{
  "exec": ["$REPO/.claude/scripts/peerq_notify_tg.py"],
  "mode": "feed",
  "from": "aldaman",
  "every": "30s",
  "timeout": "30s",
  "state": "~/.local/share/peerq-notify"
}
EOF
    chown "$OWNER:$OWNER" "$NCONF"; chmod 0600 "$NCONF"
    echo "wrote $NCONF"
fi

# worker.json: written once with the defaults spelled out, then Aldaman's.
WCONF="$(conf_dir "$ADVISOR")/worker.json"
if [[ ! -e "$WCONF" ]]; then
    cat > "$WCONF" <<'EOF'
{
  "codex": "~/.local/bin/codex",
  "workdir": "~/peerq-work",
  "state": "~/.local/share/peerq-worker",
  "timeout": "20m",
  "mcp_name": "peerq",
  "args": ["exec", "--json", "--skip-git-repo-check",
           "-c", "sandbox_mode=\"read-only\"", "-c", "approval_policy=\"never\"", "-c", "mcp_servers.peerq.tools.read.approval_mode=\"approve\"", "-c", "mcp_servers.peerq.tools.reply.approval_mode=\"approve\"", "-c", "web_search=\"live\"", "-c", "features.apps=false"],
  "resume_args": ["exec", "resume", "--json", "--skip-git-repo-check",
                  "-c", "sandbox_mode=\"read-only\"", "-c", "approval_policy=\"never\"", "-c", "mcp_servers.peerq.tools.read.approval_mode=\"approve\"", "-c", "mcp_servers.peerq.tools.reply.approval_mode=\"approve\"", "-c", "web_search=\"live\"", "-c", "features.apps=false"],
  "env": []
}
EOF
    chown "$ADVISOR:$ADVISOR" "$WCONF"; chmod 0600 "$WCONF"
    echo "wrote $WCONF"
fi

install_unit() {  # user unit
    local dir=/home/$1/.config/systemd/user
    install -d -o "$1" -g "$1" "$dir"
    install -m 0644 -o "$1" -g "$1" "$UNITS/$2" "$dir/$2"
    systemctl --user -M "$1@" daemon-reload
    systemctl --user -M "$1@" enable "$2"
    systemctl --user -M "$1@" restart "$2"
}
install_unit "$OWNER" peerq-serve.service
for _ in $(seq 20); do
    curl -fsS http://127.0.0.1:7477/healthz >/dev/null 2>&1 && break
    sleep 0.5
done
curl -fsS http://127.0.0.1:7477/healthz >/dev/null || { echo "peerq serve is not answering" >&2; exit 1; }
install_unit "$ADVISOR" peerq-worker.service
install_unit "$OWNER" peerq-notify.service

sleep 2
for pair in "$OWNER peerq-serve" "$ADVISOR peerq-worker" "$OWNER peerq-notify"; do
    set -- $pair
    printf '%-9s %-13s %s\n' "$1" "$2" "$(systemctl --user -M "$1@" is-active "$2")"
done
sudo -u "$OWNER" PEERQ_TOKEN_FILE="$(conf_dir "$OWNER")/token" /usr/local/bin/peerq status
echo "peer-queue installed; Ginarr's session picks the MCP server up after its next restart"
