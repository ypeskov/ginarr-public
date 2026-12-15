#!/usr/bin/env bash
# Return svitok.service to two narrow writable paths (the vault and
# ~/svitok) instead of the whole home directory. Needs the build with the
# copy fallback (a957a08 or later): with two mounts the server copies
# replaced versions into the safety store instead of renaming them.
# Run after update.sh and one successful save:
#   sudo bash ~/svitok/deploy/narrow-mounts.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
UNIT=/etc/systemd/system/svitok.service
H=/home/ginarr
BK=/root/svitok.service.before-narrow-$(date -u +%Y%m%dT%H%M%S)
grep -q "^ReadWritePaths=$H\$" "$UNIT" || { echo "unexpected ReadWritePaths in $UNIT:"; grep ReadWritePaths "$UNIT"; exit 1; }
grep -aq 'copied instead' /usr/local/bin/vaultd || { echo "the installed vaultd has no copy fallback; run update.sh first"; exit 1; }
cp -a "$UNIT" "$BK"

rollback() {
    echo "== FAILED, restoring the unit"
    cp -a "$BK" "$UNIT"; systemctl daemon-reload; systemctl restart svitok
    exit 1
}
trap rollback ERR

sed -i -e "s#^ReadWritePaths=.*#ReadWritePaths=$H/vault $H/svitok#" -e '/^ReadOnlyPaths=/d' "$UNIT"
systemctl daemon-reload
systemctl restart svitok
sleep 3
systemctl is-active --quiet svitok
journalctl -u svitok --since "-1min" --no-pager | grep "listening.*readOnly=false" > /dev/null
journalctl -u svitok --since "-1min" --no-pager | grep "another mount point" > /dev/null
curl -fsS -o /dev/null https://notes.example.com/
trap - ERR

grep -E '^(ReadWritePaths|ReadOnlyPaths)=' "$UNIT"
journalctl -u svitok --since "-1min" --no-pager | tail -4 | cut -c1-220
echo "== ok. Unit backup: $BK"
echo "   Save a note, then: find $H/vault -name '.svitok-*' must print nothing."
