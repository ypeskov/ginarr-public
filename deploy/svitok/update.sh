#!/usr/bin/env bash
# Svitok upgrade. Ginarr stages deploy/vaultd.new and sets SHA.
# Run: sudo bash ~/svitok/deploy/update.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
DIR=/home/ginarr/svitok/deploy
SHA=ed00a3940800161621472545fc3533ba0da97312dfc1ee7a68f964a440616681
echo "$SHA  $DIR/vaultd.new" | sha256sum -c -
cp -p /usr/local/bin/vaultd /usr/local/bin/vaultd.prev
install -m 0755 "$DIR/vaultd.new" /usr/local/bin/vaultd
systemctl restart svitok
sleep 2
if systemctl is-active --quiet svitok; then
  journalctl -u svitok -n 3 --no-pager
  echo "== ok"
else
  journalctl -u svitok -n 30 --no-pager
  echo "== failed, rolling back"
  install -m 0755 /usr/local/bin/vaultd.prev /usr/local/bin/vaultd
  systemctl restart svitok
  exit 1
fi
