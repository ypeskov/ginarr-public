#!/usr/bin/env bash
# One-off: make the Drive-synced vault THE vault.
#   ~/vault (old, was on Obsidian Sync)  -> ~/vault-old (frozen)
#   ~/vault-gdrive  (new, synced with Drive)     -> ~/vault
# The path every script, skill and session uses stays the same; only its
# content changes. Svitok and Aldaman's mount are pointed at it again.
# Rolls back if anything fails after the swap.
# Run: sudo bash ~/svitok/deploy/swap-vaults.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }

H=/home/ginarr
LIVE=$H/vault          # the path everything uses
NEW=$H/vault-gdrive            # Drive-synced vault, before the swap
FROZEN=$H/vault-old    # where the old vault goes
ENV=/etc/svitok/env
UNIT=/etc/systemd/system/svitok.service
MNT=/srv/aldaman/vault
FINAL=$H/svitok/deploy/vault-final-sync.sh
BK=/root/vault-swap-backup-$(date -u +%Y%m%dT%H%M%S)
as_owner() { sudo -u ginarr -H "$@"; }

# ---- Pre-flight -----------------------------------------------------------
[ -d "$LIVE" ] && [ -d "$NEW" ] || { echo "vault folders not found"; exit 1; }
[ ! -e "$FROZEN" ] || { echo "$FROZEN already exists"; exit 1; }
[ -f "$NEW/.rclone-test" ] || { echo "$NEW is not the Drive-synced vault"; exit 1; }
[ ! -e "$LIVE/.rclone-test" ] || { echo "$LIVE already looks swapped"; exit 1; }
[ "$(stat -c %d "$LIVE")" = "$(stat -c %d "$NEW")" ] || { echo "vaults on different filesystems"; exit 1; }
if as_owner tmux has-session -t =obsidian-sync 2>/dev/null || pgrep -u ginarr -f '^(node |timeout .*)?[^ ]*/ob sync --path' > /dev/null || pgrep -u ginarr -f '^/bin/bash [^ ]*obsidian-sync\.sh' > /dev/null; then
    echo "ob sync is still running"; exit 1
fi
grep -q "^VAULT_ROOT=$NEW\$" "$ENV" || { echo "svitok does not serve $NEW"; exit 1; }

mkdir -p -m 0700 "$BK"
cp -a "$ENV" "$UNIT" "$BK/"
as_owner crontab -l > "$BK/crontab.ginarr"
echo "== backup in $BK"

stage=start
rollback() {
    echo "== FAILED at stage '$stage', rolling back"
    set +e
    systemctl stop svitok
    [ "$stage" = swapped ] && as_owner mv -T "$FROZEN" "$NEW" && stage=exchanged
    [ "$stage" = exchanged ] && as_owner mv -T --exchange "$LIVE" "$NEW"
    cp -a "$BK/env" "$ENV"; cp -a "$BK/svitok.service" "$UNIT"
    systemctl daemon-reload
    umount "$MNT" 2>/dev/null || umount -l "$MNT"; mount "$MNT"
    systemctl start svitok
    as_owner crontab "$BK/crontab.ginarr"
    echo "== rolled back: old layout restored, svitok on $NEW, cron as before"
    exit 1
}
trap rollback ERR

# ---- Quiesce --------------------------------------------------------------
# No bisync run may start or be in flight while the folders move.
as_owner crontab -l | grep -v 'vault-gdrive-sync.sh' | as_owner crontab -
as_owner flock -w 180 "$H/vault-sync/lock" true
systemctl stop svitok
stage=quiesced

# ---- Carry over what only the old vault has ------------------------------
as_owner bash "$FINAL" "$LIVE" "$NEW" full

# ---- Swap (atomic), then name the old one ---------------------------------
as_owner mv -T --exchange "$LIVE" "$NEW"
stage=exchanged
as_owner mv -T "$NEW" "$FROZEN"
stage=swapped
[ -f "$LIVE/.rclone-test" ]
[ ! -e "$FROZEN/.rclone-test" ]

# Anything written into the old vault during the last seconds before the swap.
as_owner bash "$FINAL" "$FROZEN" "$LIVE"

# ---- Svitok ---------------------------------------------------------------
sed -i "s#$NEW#$LIVE#g" "$ENV" "$UNIT"
chmod 0600 "$ENV"
systemctl daemon-reload

# ---- Aldaman's read-only view --------------------------------------------
# The bind mount still shows the old folder (it follows the inode, not the
# name); mount it again so the fstab path resolves to the new content.
umount "$MNT" 2>/dev/null || umount -l "$MNT"
mount "$MNT"
sudo -u aldaman test -r "$MNT/.rclone-test"
sudo -u aldaman test -r "$MNT/Auto-Wiki/wiki/entities/_owner.md"
if sudo -u aldaman touch "$MNT/.aldaman-probe" 2>/dev/null; then echo "aldaman can write the vault"; false; fi

# ---- Start and check ------------------------------------------------------
systemctl start svitok
sleep 3
systemctl is-active --quiet svitok
journalctl -u svitok --since "-1min" --no-pager | grep "listening.*vault=$LIVE .*readOnly=false" > /dev/null
curl -fsS -o /dev/null https://notes.example.com/
trap - ERR

echo
echo "== layout:"; ls -d "$LIVE" "$FROZEN"; [ ! -e "$NEW" ] && echo "$NEW: gone, as planned"
echo "== svitok:"; grep -E '^ReadWritePaths=' "$UNIT"; grep -E '^VAULT_ROOT=' "$ENV"
journalctl -u svitok -n 1 --no-pager
echo "== aldaman:"; findmnt -n -o SOURCE,TARGET,OPTIONS "$MNT"
echo "== ok. The bisync cron line is removed on purpose: Ginarr re-links the sync"
echo "   to the new path and puts it back. Backup: $BK"
