#!/usr/bin/env bash
# Step 1 of the Aldaman setup (docs/roadmap/aldaman.md): the Unix user and
# read-only views of the vault and the Ginarr repo. Run as root. Idempotent.
#
# - user `aldaman`: no sudo, no docker, not in the `ginarr` group; linger on
# - /srv/aldaman/vault  <- /home/ginarr/vault          (bind, ro)
# - /srv/aldaman/ginarr <- /home/ginarr/Ginarr         (bind, ro)
# - /srv/aldaman/shared <- /home/ginarr/shared         (bind, rw; file modes
#   decide: Aldaman writes only into shared/aldaman/, the rest he can only read)
# - /home/ginarr stays 0750, so ~/.claude and bot tokens stay out of reach.
set -euo pipefail

OWNER=ginarr
USER_NAME=aldaman
OWNER_HOME=/home/$OWNER
SRV=/srv/$USER_NAME
FSTAB_TAG="# aldaman-setup"

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
id "$OWNER" >/dev/null

# --- user -------------------------------------------------------------------
if id "$USER_NAME" >/dev/null 2>&1; then
    echo "user $USER_NAME exists"
else
    useradd -m -s /bin/bash -U "$USER_NAME"
    echo "user $USER_NAME created"
fi
for g in sudo docker "$OWNER"; do
    if id -nG "$USER_NAME" | tr ' ' '\n' | grep -qx "$g"; then
        echo "$USER_NAME is in group $g, refusing" >&2; exit 1
    fi
done
loginctl enable-linger "$USER_NAME"

# Owner's home must stay closed to other users.
mode=$(stat -c %a "$OWNER_HOME")
if [[ "${mode: -1}" != "0" ]]; then
    echo "$OWNER_HOME is $mode, others have access; fix to 750 first" >&2; exit 1
fi

# --- mounts -----------------------------------------------------------------
mkdir -p "$SRV/vault" "$SRV/ginarr" "$SRV/shared"
chown root:root "$SRV"; chmod 0755 "$SRV"

add_fstab() {  # src dst opts
    if grep -qsE "^[^#]*[[:space:]]$2[[:space:]]" /etc/fstab; then
        echo "fstab already has $2"
    else
        printf '%s  %s  none  %s  0 0  %s\n' "$1" "$2" "$3" "$FSTAB_TAG" >> /etc/fstab
        echo "fstab += $2"
    fi
}
[[ -e /etc/fstab.before-aldaman ]] || cp -a /etc/fstab /etc/fstab.before-aldaman
add_fstab "$OWNER_HOME/vault"         "$SRV/vault"  bind,ro
add_fstab "$OWNER_HOME/Ginarr"        "$SRV/ginarr" bind,ro
add_fstab "$OWNER_HOME/shared"        "$SRV/shared" bind
systemctl daemon-reload
mount -a

for m in vault ginarr shared; do
    findmnt -n "$SRV/$m" >/dev/null || { echo "$SRV/$m is not mounted" >&2; exit 1; }
done
findmnt -n -o OPTIONS "$SRV/vault"  | grep -qw ro || { echo "vault mount is not ro" >&2; exit 1; }
findmnt -n -o OPTIONS "$SRV/ginarr" | grep -qw ro || { echo "ginarr mount is not ro" >&2; exit 1; }

# --- shared/aldaman -----------------------------------------------------------
# Owned by Aldaman; Ginarr (group ginarr) reads it. setgid keeps the group on
# new files; the default ACL keeps them readable even under Codex's UMask=0077.
SH="$OWNER_HOME/shared"
mkdir -p "$SH/$USER_NAME/notes"
if [[ -d "$SH/aldanmind" ]]; then
    rsync -a --ignore-existing "$SH/aldanmind/" "$SH/$USER_NAME/"
    rm -rf "$SH/aldanmind"
    echo "merged shared/aldanmind into shared/$USER_NAME"
fi
chown -R "$USER_NAME:$OWNER" "$SH/$USER_NAME"
find "$SH/$USER_NAME" -type d -exec chmod 2750 {} +
find "$SH/$USER_NAME" -type f -exec chmod 0640 {} +
setfacl -R -m "g:$OWNER:rX" "$SH/$USER_NAME"
setfacl -R -d -m "u::rwX,g:$OWNER:rX,o::-" "$SH/$USER_NAME"

echo "step 1 done; next: 02-codex.sh"
