#!/usr/bin/env bash
# Svitok saves fail to archive the replaced version: "invalid cross-device
# link". Cause: ProtectSystem=strict makes every ReadWritePaths entry its own
# bind mount, and rename(2) does not cross mount points even on one disk. The
# vault and the safety store were two entries. Fix: one writable mount that
# holds both (the home directory), with the sensitive parts of it read-only.
# Run: sudo bash ~/svitok/deploy/fix-safety-mount.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
UNIT=/etc/systemd/system/svitok.service
H=/home/ginarr
BK=/root/svitok.service.before-mount-fix-$(date -u +%Y%m%dT%H%M%S)
if ! grep -q "^ReadWritePaths=$H/vault $H/svitok\$" "$UNIT"; then
    echo "unexpected ReadWritePaths in $UNIT:"; grep ReadWritePaths "$UNIT"; exit 1
fi
cp -a "$UNIT" "$BK"

rollback() {
    echo "== FAILED, restoring the unit"
    cp -a "$BK" "$UNIT"; systemctl daemon-reload; systemctl restart svitok
    exit 1
}
trap rollback ERR

# A leading "-" means: ignore if the path does not exist.
RO=""
for p in .ssh .gnupg .password-store .bashrc .profile .bash_profile .config \
         .local .claude .codex .nvm .bun bin Ginarr projects shared \
         vault-old svitok/deploy; do
    RO="$RO -$H/$p"
done
RO=${RO# }

sed -i "s#^ReadWritePaths=.*#ReadWritePaths=$H\nReadOnlyPaths=$RO#" "$UNIT"
systemctl daemon-reload
systemctl restart svitok
sleep 3
systemctl is-active --quiet svitok
journalctl -u svitok --since "-1min" --no-pager | grep "listening.*readOnly=false" > /dev/null
curl -fsS -o /dev/null https://notes.example.com/
trap - ERR

grep -E '^(ReadWritePaths|ReadOnlyPaths)=' "$UNIT" | cut -c1-140
journalctl -u svitok --since "-1min" --no-pager | tail -5 | cut -c1-220
echo "== temp files still in the vault (the server should adopt them at start):"
find "$H/vault" -name '.svitok-*.tmp' | head
echo "== safety store:"
ls "$H/svitok/safety" | head
echo "== ok. Unit backup: $BK"
