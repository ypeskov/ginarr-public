#!/usr/bin/env bash
# One-off: let the ginarr user (Ginarr) upgrade Svitok without a password.
# Installs a root-owned /usr/local/sbin/svitok-update and a sudoers rule
# that allows exactly that command, with no arguments.
# Run: sudo bash ~/svitok/deploy/install-self-update.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }

BIN=/usr/local/sbin/svitok-update
RULE=/etc/sudoers.d/svitok-update

cat > "$BIN.tmp" <<'EOF'
#!/usr/bin/env bash
# Install ~ginarr/svitok/deploy/vaultd.new as /usr/local/bin/vaultd and
# restart svitok; roll back if the service does not come up.
# Root-owned on purpose: ginarr may run it via sudo, not change it.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
[ $# = 0 ] || { echo "takes no arguments"; exit 1; }
SRC=/home/ginarr/svitok/deploy/vaultd.new
DST=/usr/local/bin/vaultd
LOG=/var/log/svitok-update.log
[ -f "$SRC" ] && [ ! -L "$SRC" ] || { echo "no $SRC"; exit 1; }

# Copy first, then check and install the copy, so the file cannot be
# swapped between the check and the install.
TMP=$(mktemp /usr/local/bin/.vaultd.XXXXXX)
trap 'rm -f "$TMP"' EXIT
cp "$SRC" "$TMP"
head -c 4 "$TMP" | grep -q $'\x7fELF' || { echo "not an ELF binary"; exit 1; }
NEW=$(sha256sum "$TMP" | cut -d' ' -f1)
OLD=$(sha256sum "$DST" | cut -d' ' -f1)
[ "$NEW" != "$OLD" ] || { echo "already installed: $NEW"; exit 0; }
# The new binary must at least start and know its commands (as ginarr).
chmod 0755 "$TMP"
OUT=$(setpriv --reuid=ginarr --regid=ginarr --init-groups "$TMP" no-such-command 2>&1 || true)
grep -q 'unknown command' <<< "$OUT" || { echo "the new binary does not run: $OUT"; exit 1; }

cp -p "$DST" "$DST.prev"
chown root:root "$TMP"
mv -f "$TMP" "$DST"
systemctl restart svitok
sleep 3
J=$(journalctl -u svitok --since "-15s" --no-pager 2>&1 || true)
if systemctl is-active --quiet svitok && grep -q 'msg=listening' <<< "$J"; then
    tail -3 <<< "$J" | cut -c1-220
    echo "$(date -u +%FT%TZ) ok $OLD -> $NEW" >> "$LOG"
    echo "== ok $NEW"
else
    journalctl -u svitok -n 30 --no-pager
    cp -p "$DST.prev" "$DST"
    systemctl restart svitok
    echo "$(date -u +%FT%TZ) rolled back $NEW -> $OLD" >> "$LOG"
    echo "== failed, rolled back to $OLD"
    exit 1
fi
EOF
install -o root -g root -m 0755 "$BIN.tmp" "$BIN"; rm -f "$BIN.tmp"

# The empty "" means: only without arguments.
echo 'ginarr ALL=(root) NOPASSWD: /usr/local/sbin/svitok-update ""' > "$RULE.tmp"
chmod 0440 "$RULE.tmp"
visudo -cf "$RULE.tmp"
mv "$RULE.tmp" "$RULE"
visudo -c > /dev/null

sudo -u ginarr sudo -n -l /usr/local/sbin/svitok-update > /dev/null && echo "== ok: ginarr may run sudo -n svitok-update"
