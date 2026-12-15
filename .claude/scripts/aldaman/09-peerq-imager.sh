#!/usr/bin/env bash
# Images (docs/peerq.md, "Images"; plan docs/roadmap/peerq-images.md): the
# image executor of peer-queue and the tgbot participant (the Telegram bot). Run as root
# after Ginarr has rebuilt apps/peerq/bin/peerq and 05/06 are in place; the
# owner answers one `codex login --device-auth` for the new home. Needs
# systemd 257 or later (PrivatePIDs=).
#
# Fail closed, repair forward (after Aldaman's third review): nothing is
# rolled back. A failure leaves the workers stopped if they were stopped,
# the trap only opens the claim gate and says which step failed; fix the
# cause and rerun. Order: preflight without side effects; drain (claim gate,
# or an idle queue on a server too old for it); stop both executors; stage
# and swap the binary; write tgbot and the scoped image token into
# serve.json, which only the new binary will ever read; restart the server
# and check its version; start the regular worker; isolation checks, codex
# acceptance in the unit, start the imager. So no image request is accepted
# before the server and the regular worker are image-aware.
set -euo pipefail

# The repo is the clone this script lives in (it sits at
# <repo>/.claude/scripts/aldaman/); OWNER is the Unix user that owns that
# clone, the account the bot and peerq-serve run as.
REPO=$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../../.." && pwd)
[[ -d $REPO/apps/peerq ]] || { echo "$REPO is not a Ginarr clone (no apps/peerq)" >&2; exit 1; }
OWNER=$(stat -c %U "$REPO")
ADVISOR=aldaman
AHOME=/home/$ADVISOR
IHOME=$AHOME/.codex-peerq-img
ISTATE=$AHOME/.local/share/peerq-imager
GCONF=$AHOME/.config/peerq
ICONF=$GCONF/imager.json
ITOKEN=$GCONF/imager.token
# The unit binds ~/.codex/packages read-only, not ~/.local/bin, so the
# executor runs the release binary itself.
CODEX=$AHOME/.codex/packages/standalone/current/bin/codex
SRC_BIN=$REPO/apps/peerq/bin/peerq
BIN=/usr/local/bin/peerq
TEMPLATE=$REPO/apps/peerq/codex-home/imager.config.toml
UNIT_SRC=$REPO/apps/peerq/systemd/peerq-imager.service
UNIT=/etc/systemd/system/peerq-imager.service
OCONF=/home/$OWNER/.config/peerq
KTOKEN=$OCONF/tgbot.token
SENTINEL=/srv/aldaman/ginarr/CLAUDE.md   # a file every aldaman process sees

as_adv() { sudo -u "$ADVISOR" -H "$@"; }
as_owner() { sudo -u "$OWNER" PEERQ_TOKEN_FILE="$OCONF/token" "$@"; }   # Ginarr's token: status, pause
serve_ctl() { systemctl --user -M "$OWNER@" "$@" peerq-serve.service; }
worker_ctl() { systemctl --user -M "$ADVISOR@" "$@" peerq-worker.service; }
imager_ctl() { systemctl "$@" peerq-imager.service; }
healthy() {
    for _ in $(seq 20); do
        curl -fsS http://127.0.0.1:7477/healthz >/dev/null 2>&1 && return 0
        sleep 0.5
    done
    return 1
}
STEP=preflight
TMP=$(mktemp -d)
SHM_SENTINEL=/dev/shm/peerq-imager-sentinel-$RANDOM$RANDOM
on_exit() {
    local rc=$?
    rm -rf "$TMP"; rm -f "$SHM_SENTINEL"
    (( rc == 0 )) && return 0
    # Unconditional: the gate may be closed although the pause answer was
    # lost. Idempotent; a server without the gate answers 404.
    as_owner "$SRC_BIN" resume >/dev/null 2>&1 || true
    echo "09 failed at step '$STEP' (exit $rc). Nothing is rolled back: workers are left stopped if they were stopped; fix the cause and rerun 09." >&2
    echo "now: peerq-serve $(serve_ctl is-active || true), peerq-worker $(worker_ctl is-active || true), peerq-imager $(imager_ctl is-active 2>/dev/null || true)" >&2
}
trap on_exit EXIT

# --- a. preflight, no side effects ------------------------------------------------------
[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
NEW=$("$SRC_BIN" version) || { echo "$SRC_BIN does not run; Ginarr runs apps/peerq/build.sh first" >&2; exit 1; }
usage=$("$SRC_BIN" 2>&1 || true)
grep -q '^  draw ' <<<"$usage" || { echo "$SRC_BIN has no draw command; rebuild it" >&2; exit 1; }
SYSTEMD_VERSION=$(systemctl --version | awk 'NR == 1 {print $2}')
# The PID namespace is the boundary against /proc/<pid>/root of aldaman's
# other processes; without it the unit must not run at all.
[[ $SYSTEMD_VERSION =~ ^[0-9]+$ ]] && (( SYSTEMD_VERSION >= 257 )) \
    || { echo "systemd ${SYSTEMD_VERSION:-?} has no PrivatePIDs= (257 or later needed)" >&2; exit 1; }
id "$ADVISOR" >/dev/null || { echo "run 01-user.sh first" >&2; exit 1; }
[[ -e $GCONF/worker.json && -s $OCONF/token ]] || { echo "run 05-peerq.sh first" >&2; exit 1; }
python3 -c 'import json, sys; json.load(open(sys.argv[1]))' "$OCONF/serve.json" || { echo "$OCONF/serve.json does not parse" >&2; exit 1; }
[[ -x "$CODEX" ]] || { echo "$CODEX missing (02-codex.sh installs Codex there)" >&2; exit 1; }
[[ -r $SENTINEL ]] || { echo "$SENTINEL missing (01-user.sh mounts)" >&2; exit 1; }
serve_ctl is-active --quiet && healthy || { echo "peerq-serve is not running or not answering" >&2; exit 1; }
command -v systemd-run curl >/dev/null

# --- the image home: files of the new executor only, nothing the queue reads -------------
STEP=image-home
install -d -m 0700 -o "$ADVISOR" -g "$ADVISOR" "$IHOME" "$ISTATE" "$ISTATE/work"
install -m 0600 -o "$ADVISOR" -g "$ADVISOR" "$TEMPLATE" "$IHOME/config.toml"
for f in AGENTS.md AGENTS.override.md; do
    [[ -e $IHOME/$f || -L $IHOME/$f ]] && { echo "$IHOME/$f exists; an image home must have no standing instructions" >&2; exit 1; }
done
if [[ ! -s "$IHOME/auth.json" ]]; then
    echo
    echo "=== login for the image home: open the link, enter the code ==="
    as_adv env CODEX_HOME="$IHOME" "$CODEX" login --device-auth
fi
as_adv env CODEX_HOME="$IHOME" "$CODEX" login status
[[ -s "$IHOME/auth.json" ]] || { echo "no auth.json in $IHOME after login" >&2; exit 1; }
chmod 0600 "$IHOME/auth.json"
if [[ ! -e "$ICONF" ]]; then   # written once, then the owner's
    cat > "$ICONF" <<EOF
{
  "codex": "$CODEX",
  "workdir": "$ISTATE/work",
  "state": "$ISTATE",
  "timeout": "10m",
  "codex_home": "$IHOME",
  "homes": ["$IHOME"],
  "kinds": ["image"],
  "image_effort": "low",
  "max_image_bytes": 10485760,
  "image_args": ["exec", "--json", "--skip-git-repo-check",
                 "-c", "sandbox_mode=\"read-only\"", "-c", "approval_policy=\"never\"",
                 "-c", "features.shell_tool=false", "-c", "features.image_generation=true",
                 "-c", "features.apps=false", "-c", "features.multi_agent=false",
                 "-c", "features.memories=false", "-c", "features.hooks=false",
                 "-c", "features.browser_use=false", "-c", "features.computer_use=false",
                 "-c", "tools.view_image=false", "-c", "web_search=\"disabled\""],
  "env": []
}
EOF
    chown "$ADVISOR:$ADVISOR" "$ICONF"; chmod 0600 "$ICONF"
fi
grep -q '"kinds": \["image"\]' "$ICONF" || { echo "$ICONF has no \"kinds\": [\"image\"]" >&2; exit 1; }
new_token() { "$SRC_BIN" token | awk '/^token:/ {print $2}'; }
[[ -s "$ITOKEN" ]] || new_token > "$ITOKEN"
chown "$ADVISOR:$ADVISOR" "$ITOKEN"; chmod 0600 "$ITOKEN"
[[ -s "$KTOKEN" ]] || new_token > "$KTOKEN"
chown "$OWNER:$OWNER" "$KTOKEN"; chmod 0600 "$KTOKEN"

# --- b. drain, stop both executors --------------------------------------------------------
STEP=drain
if as_owner "$SRC_BIN" pause -reason "09-peerq-imager.sh: installing" > "$TMP/pause" 2>&1; then
    echo "claims paused"
elif grep -q '404' "$TMP/pause"; then
    # First install: the running server has no gate. Only the narrow moment
    # between the idle check and the stop is unguarded.
    echo "the running server has no claim gate; waiting for an idle queue"
else
    echo "pause failed: $(cat "$TMP/pause")" >&2; exit 1
fi
for i in $(seq 300); do   # 25 minutes; only a parsed status counts as idle
    as_owner "$BIN" status > "$TMP/status"
    n=$(python3 -c 'import json, sys; print(len(json.load(open(sys.argv[1])).get("runs") or []))' "$TMP/status")
    (( n == 0 )) && break
    (( i == 1 )) && echo "waiting for $n running job(s) to finish..."
    sleep 5
done
(( n == 0 )) || { echo "$n job(s) still running after 25 minutes" >&2; exit 1; }
STEP=stop
stopped() {  # unit state after a stop, whatever the stop returned
    local st; st=$("$1" is-active || true)
    [[ $st == inactive || $st == failed ]] || { echo "$* is $st after stop" >&2; exit 1; }
}
worker_ctl stop || true
stopped worker_ctl
if [[ -e $UNIT ]]; then
    imager_ctl stop || true
    stopped imager_ctl
fi

# --- c. the binary: staged, checked, swapped ---------------------------------------------
STEP=install-binary
NEW_BIN=$(dirname "$BIN")/.peerq.new
if ! cmp -s "$SRC_BIN" "$BIN"; then
    cp -p "$BIN" "$BIN.before-09"   # a manual aid only, see aldaman-setup.md
    install -m 0755 -o root -g root "$SRC_BIN" "$NEW_BIN"
    [[ $("$NEW_BIN" version) == "$NEW" ]] || { echo "staged binary is not $NEW" >&2; exit 1; }
    mv -f "$NEW_BIN" "$BIN"
    echo "installed $BIN $NEW"
fi

# --- serve.json: tgbot and the scoped image token --------------------------------------
# Written only now: the old server read its config at its start and the
# binary on disk is the new one, so only an image-aware server ever reads it.
STEP=configure
python3 - "$OCONF/serve.json" "$TMP/serve.json" "$ITOKEN" "$KTOKEN" <<'PY'
import hashlib, json, sys
src, out, itoken, ktoken = sys.argv[1:]
cfg = json.load(open(src))
sha = lambda p: hashlib.sha256(open(p).read().strip().encode()).hexdigest()
parts = cfg.setdefault("participants", {})
ald = parts.get("aldaman") or sys.exit("serve.json: no participant aldaman")
ald["scoped_tokens"] = [t for t in ald.get("scoped_tokens") or [] if t.get("scope") != "image_worker"] + \
    [{"token_sha256": sha(itoken), "scope": "image_worker", "homes": ["codex-peerq-img"]}]
k = parts.setdefault("tgbot", {})
k["token_sha256"] = sha(ktoken)
k.setdefault("kinds", ["image"])
k.setdefault("ask_to", ["aldaman"])
with open(out, "w") as f:
    json.dump(cfg, f, indent=2)
    f.write("\n")
PY
"$BIN" serve -check -config "$TMP/serve.json" >/dev/null
if ! cmp -s "$TMP/serve.json" "$OCONF/serve.json"; then
    cp -p "$OCONF/serve.json" "$OCONF/serve.json.before-09"   # a manual aid only
    install -m 0600 -o "$OWNER" -g "$OWNER" "$TMP/serve.json" "$OCONF/.serve.json.new"
    mv -f "$OCONF/.serve.json.new" "$OCONF/serve.json"
    echo "serve.json: tgbot and the image_worker token set"
fi

# --- d. the server, e. the regular worker -----------------------------------------------
STEP=restart-server
serve_ctl restart
healthy || { echo "peerq serve does not answer" >&2; exit 1; }
got=$(as_owner "$BIN" status | python3 -c 'import json, sys; print(json.load(sys.stdin).get("version", ""))')
[[ $got == "$NEW" ]] || { echo "the server runs ${got:-an unknown build}, not $NEW" >&2; exit 1; }
echo "server runs $NEW"
STEP=start-worker
worker_ctl start
sleep 2
worker_ctl is-active --quiet || { echo "peerq-worker does not stay up" >&2; exit 1; }
as_owner "$BIN" resume >/dev/null   # the restart opened the gate already; kept explicit
echo "regular worker started; claims open"

# --- g. the imager unit: isolation, acceptance, start ------------------------------------
STEP=isolation
install -m 0644 -o root -g root "$UNIT_SRC" "$UNIT"
systemctl daemon-reload
# The unit's own properties, read from the installed file, so every check
# below tests what will run.
PROPS=()
while IFS= read -r l; do PROPS+=(-p "$l"); done < <(grep -E '^(User|Group|Environment|WorkingDirectory|UMask|NoNewPrivileges|PrivateTmp|PrivateDevices|PrivatePIDs|MountAPIVFS|ProtectProc|ProcSubset|ProtectSystem|ProtectHome|BindPaths|BindReadOnlyPaths|ReadWritePaths|InaccessiblePaths|TemporaryFileSystem|ProtectKernelTunables|ProtectKernelModules|ProtectControlGroups|RestrictSUIDSGID)=' "$UNIT")
in_unit() { systemd-run --wait --pipe --quiet --collect "${PROPS[@]}" "$@"; }
must_fail() {  # description, command...
    local what=$1; shift
    if in_unit -- "$@" </dev/null >/dev/null 2>&1; then echo "isolation check failed: $what is reachable from the unit" >&2; exit 1; fi
    echo "ok: $what not reachable"
}
must_work() {
    local what=$1; shift
    in_unit -- "$@" </dev/null >/dev/null || { echo "isolation check failed: $what does not work in the unit" >&2; exit 1; }
    echo "ok: $what"
}
# The /proc route (Aldaman's review): the running regular worker's mount view.
APID=$(worker_ctl show -p MainPID --value)
[[ $APID =~ ^[1-9][0-9]*$ ]] || { echo "no MainPID for peerq-worker" >&2; exit 1; }
[[ -r /proc/$APID/root$SENTINEL ]] || { echo "control failed: $SENTINEL not visible through /proc/$APID/root even for root" >&2; exit 1; }
must_fail "/proc/$APID"                /bin/sh -c "test -e /proc/$APID"
must_work "a /proc with only its own process" /bin/sh -c 'n=0; for p in /proc/[0-9]*; do n=$((n + 1)); done; [ "$n" -le 2 ]'
must_fail "/proc/$APID/root$SENTINEL"  /bin/cat "/proc/$APID/root$SENTINEL"
must_fail "/proc/$APID/cwd"            /bin/ls "/proc/$APID/cwd/"
echo sentinel > "$SHM_SENTINEL"        # the host's /dev/shm (second review)
must_fail "the host's /dev/shm"        /bin/sh -c "test -e $SHM_SENTINEL"
rm -f "$SHM_SENTINEL"
must_fail "/srv/aldaman/vault"         /bin/ls /srv/aldaman/vault
must_fail "/srv/aldaman/ginarr"        /bin/ls /srv/aldaman/ginarr
must_fail "/srv/aldaman/shared"        /bin/ls /srv/aldaman/shared
must_fail "/home/$OWNER"               /bin/ls "/home/$OWNER/"
must_fail "~/.codex/auth.json"         /bin/cat "$AHOME/.codex/auth.json"
must_fail "the full queue token"       /bin/cat "$GCONF/token"
for h in "$AHOME"/.codex-peerq-*; do
    [[ $h == "$IHOME" || ! -d $h ]] && continue
    must_fail "$h"                     /bin/ls "$h/"
done
must_fail "writing outside its dirs"   /bin/sh -c "echo x > $GCONF/probe"
must_work "the image home login"       /bin/sh -c "test -r $IHOME/auth.json"
must_work "writing its state"          /bin/sh -c "echo x > $ISTATE/.probe && rm $ISTATE/.probe"
must_work "the scoped token"           /bin/sh -c "test -r $ITOKEN"
must_work "the queue server"           /usr/bin/curl -fsS http://127.0.0.1:7477/healthz

# A fresh codex exec with the executor's own image_args on a trivial
# non-image prompt: it must exit 0. The tool list is the model's own
# account, not proof; the drawing test is a manual `peerq draw` afterwards.
STEP=acceptance
mapfile -t IARGS < <(python3 -c 'import json, sys; print("\n".join(json.load(open(sys.argv[1]))["image_args"]))' "$ICONF")
printf '%s\n' 'Start-up check, not a drawing request. Do not call any tool. Reply with one line: the exact names of every tool you have, comma-separated.' \
    | in_unit --setenv=CODEX_HOME="$IHOME" -- "$CODEX" "${IARGS[@]}" -c 'model_reasoning_effort="low"' - > "$TMP/acc" \
    || { echo "codex exec did not exit 0 in the unit:" >&2; tail -20 "$TMP/acc" >&2; exit 1; }
echo "ok: codex exec starts in the unit; the model lists its tools as:"
python3 - "$TMP/acc" <<'PY'
import json, sys
text = ""
for line in open(sys.argv[1]):
    try:
        e = json.loads(line)
    except ValueError:
        continue
    if e.get("type") == "item.completed" and (e.get("item") or {}).get("type") == "agent_message":
        text = e["item"].get("text", "")
print("  " + (text or "(no answer)"))
PY

STEP=start-imager
systemctl enable peerq-imager.service
systemctl restart peerq-imager.service   # its start wipes the acceptance run's session files
sleep 3
systemctl is-active --quiet peerq-imager.service || { journalctl -u peerq-imager.service -n 10 --no-pager -o cat >&2; exit 1; }
as_owner "$BIN" status
echo "image executor installed. Manual acceptance, as $OWNER:"
echo "  PEERQ_TOKEN_FILE=$KTOKEN peerq draw -out /tmp \"a red circle on white, flat\""
echo "  PEERQ_TOKEN_FILE=$KTOKEN peerq draw -out /tmp -ref <the png just saved> \"the same circle, blue\""
