#!/usr/bin/env bash
# Step 2 of the Aldaman setup: move Codex from ginarr to aldaman. Run as root
# after 01-user.sh. Stops Codex under ginarr first.
#
#   02-codex.sh          the whole ~/.codex: login, conversations, memory
#   02-codex.sh --fresh  packages and config.toml only; `codex login` as aldaman after
#
# The ginarr copy of ~/.codex is left in place; deleting it is the owner's
# call after a week (docs/roadmap/aldaman.md, step 1).
set -euo pipefail

OWNER=ginarr
USER_NAME=aldaman
SRC=/home/$OWNER/.codex
DST_HOME=/home/$USER_NAME
DST=$DST_HOME/.codex
REPO_SRC=/home/$OWNER/Ginarr-codex
REPO_DST=$DST_HOME/Ginarr-codex
MODE=${1:-default}

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
id "$USER_NAME" >/dev/null || { echo "run 01-user.sh first" >&2; exit 1; }
case "$MODE" in default|--fresh) ;; *) echo "unknown option $MODE" >&2; exit 1;; esac
[[ -e "$DST/auth.json" && "$MODE" != --fresh ]] && { echo "$DST/auth.json exists, already moved?" >&2; exit 1; }

owner_ctl() { systemctl --user -M "$OWNER@" "$@"; }
user_ctl()  { systemctl --user -M "$USER_NAME@" "$@"; }

# --- stop Codex under ginarr ----------------------------------------------------
owner_ctl disable --now codex-ensure.timer 2>/dev/null || true
owner_ctl stop codex-ensure.service 2>/dev/null || true
pkill -u "$OWNER" -f '/\.codex/packages/.*/bin/codex' || true
for _ in $(seq 20); do
    pgrep -u "$OWNER" -f '/\.codex/packages/.*/bin/codex' >/dev/null || break
    sleep 1
done
pgrep -u "$OWNER" -f '/\.codex/packages/.*/bin/codex' >/dev/null && { echo "Codex under $OWNER still running" >&2; exit 1; }
echo "Codex under $OWNER stopped"

# --- copy ~/.codex ------------------------------------------------------------
mkdir -p "$DST"
case "$MODE" in
    default)
        rsync -a --exclude tmp/ --exclude app-server-control/ --exclude shell_snapshots/ "$SRC/" "$DST/" ;;
    --fresh)
        rsync -a "$SRC/packages" "$DST/"
        cp -a "$SRC/config.toml" "$DST/" ;;
esac
# Release symlinks are absolute; repoint them at the new home.
find "$DST/packages" -maxdepth 2 -type l -name current | while read -r l; do
    ln -sfn "$(readlink "$l" | sed "s#^$SRC/#$DST/#")" "$l"
done
mkdir -p "$DST_HOME/.local/bin"
ln -sfn "$DST/packages/standalone/current/bin/codex" "$DST_HOME/.local/bin/codex"
chown -R "$USER_NAME:$USER_NAME" "$DST" "$DST_HOME/.local"
chmod 0700 "$DST"
[[ -f "$DST/auth.json" ]] && chmod 0600 "$DST/auth.json"
echo "~/.codex copied ($MODE)"

# --- move the Ginarr-codex repo ------------------------------------------------
if [[ -d "$REPO_SRC" && ! -e "$REPO_DST" ]]; then
    mv "$REPO_SRC" "$REPO_DST"
    chown -R "$USER_NAME:$USER_NAME" "$REPO_DST"
    echo "Ginarr-codex moved to $REPO_DST"
fi

# --- start Codex under aldaman ----------------------------------------------------
if [[ "$MODE" == --fresh ]]; then
    echo "now log in: sudo -iu $USER_NAME codex login"
    echo "then: sudo -iu $USER_NAME bash $REPO_DST/scripts/install.sh"
    exit 0
fi
uid=$(id -u "$USER_NAME")
for _ in $(seq 20); do [[ -d /run/user/$uid ]] && break; sleep 1; done
sudo -iu "$USER_NAME" env XDG_RUNTIME_DIR="/run/user/$uid" bash "$REPO_DST/scripts/install.sh"
user_ctl is-active codex-ensure.timer
echo "step 2 done; next: 03-verify.sh"
