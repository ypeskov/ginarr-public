#!/usr/bin/env bash
# One-off: move the vault-webui install to the svitok names, point it at the
# Drive-synced vault (~/vault-gdrive), drop read-only mode, install the new
# binary. Rolls everything back if the service does not come up.
# Run: sudo bash ~/vault-webui/deploy/switch-to-svitok.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }

H=/home/ginarr
OLD_DIR=$H/vault-webui
NEW_DIR=$H/svitok
NEW_VAULT=$H/vault-gdrive
BIN_NEW=$OLD_DIR/deploy/vaultd.new
SHA=fc7db4a5f0b2e85e9925b6f1076e8f51dbca57fee7d8b7c9a18030fa5441cc57
UNIT_OLD=/etc/systemd/system/vault-webui.service
UNIT_NEW=/etc/systemd/system/svitok.service
BK=/root/svitok-switch-backup-$(date -u +%Y%m%dT%H%M%S)

# Pre-flight
echo "$SHA  $BIN_NEW" | sha256sum -c -
[ -f "$UNIT_OLD" ] && [ -d /etc/vault-webui ] && [ -d "$OLD_DIR" ] || { echo "old install not found"; exit 1; }
[ ! -e /etc/svitok ] && [ ! -e "$NEW_DIR" ] && [ ! -e "$UNIT_NEW" ] || { echo "svitok paths already exist"; exit 1; }
[ -f "$NEW_VAULT/.rclone-test" ] || { echo "$NEW_VAULT does not look like the synced vault"; exit 1; }

mkdir -p -m 0700 "$BK"
cp -a /etc/vault-webui "$UNIT_OLD" /usr/local/bin/vaultd "$BK/"
echo "== backup in $BK"

rollback() {
  echo "== FAILED, rolling back"
  systemctl disable --now svitok 2>/dev/null || true
  rm -f "$UNIT_NEW"
  rm -rf /etc/svitok
  [ -d "$NEW_DIR" ] && [ ! -e "$OLD_DIR" ] && mv "$NEW_DIR" "$OLD_DIR"
  cp -a "$BK/vault-webui" /etc/vault-webui
  cp -a "$BK/vault-webui.service" "$UNIT_OLD"
  install -m 0755 "$BK/vaultd" /usr/local/bin/vaultd
  systemctl daemon-reload
  systemctl enable --now vault-webui
  echo "== old install restored"
  exit 1
}
trap rollback ERR

systemctl disable --now vault-webui

mv /etc/vault-webui /etc/svitok
mv "$OLD_DIR" "$NEW_DIR"
mv "$UNIT_OLD" "$UNIT_NEW"

# Unit: new paths; the old vault is no longer writable for the web UI.
sed -i "s#$OLD_DIR#$NEW_DIR#g; s#/etc/vault-webui#/etc/svitok#g; s#$H/vault#$NEW_VAULT#g; s#^Description=.*#Description=Svitok, web UI for the vault#" "$UNIT_NEW"

# Env: new paths, new vault root, read-only off.
ENV=/etc/svitok/env
sed -i "s#$OLD_DIR#$NEW_DIR#g; s#/etc/vault-webui#/etc/svitok#g; /^VAULT_READ_ONLY=/d" "$ENV"
if grep -q '^VAULT_ROOT=' "$ENV"; then
  sed -i "s#^VAULT_ROOT=.*#VAULT_ROOT=$NEW_VAULT#" "$ENV"
else
  echo "VAULT_ROOT=$NEW_VAULT" >> "$ENV"
fi
chmod 0600 "$ENV"

install -m 0755 "$BK/vaultd" /usr/local/bin/vaultd.prev
install -m 0755 "$NEW_DIR/deploy/vaultd.new" /usr/local/bin/vaultd

systemctl daemon-reload
systemctl enable --now svitok
sleep 3
systemctl is-active --quiet svitok || false
journalctl -u svitok -n 50 --no-pager | grep "listening.*vault=$NEW_VAULT .*readOnly=false" > /dev/null || false
curl -fsS -o /dev/null https://notes.example.com/ || false
trap - ERR

echo
echo "== unit:"; grep -E '^(Description|ExecStart|EnvironmentFile|ReadWritePaths)=' "$UNIT_NEW"
echo "== env keys:"; grep -oE '^VAULT_[A-Z_]+=' "$ENV" | tr '\n' ' '; echo
grep -E '^VAULT_(ROOT|SAFETY_DIR|STATE_DIR)=' "$ENV"
journalctl -u svitok -n 3 --no-pager
echo "== ok: svitok serves $NEW_VAULT, read-write. Backup of the old install: $BK"
