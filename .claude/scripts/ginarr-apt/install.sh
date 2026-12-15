#!/bin/bash
# One-time (idempotent) setup of ginarr-apt on a server. Run by the owner as root:
#   sudo bash install.sh remote <pubkey-file>   # host Ginarr reaches over SSH
#   sudo bash install.sh local <user>           # Ginarr's own host, no SSH
# Expects ginarr-apt next to this script. Remote mode creates the passwordless
# system user `ginarr` whose only key may log in from the Ginarr host alone.
set -euo pipefail

# Literal IPs on purpose: sshd does not resolve from= hostnames (UseDNS no),
# so the host's DNS name cannot be used here. Set GINARR_APT_FROM to the Ginarr
# host's addresses; the default is a documentation placeholder.
FROM="${GINARR_APT_FROM:-192.0.2.10,2001:db8::10}"   # the Ginarr host
WRAPPER=/usr/local/sbin/ginarr-apt
SUDOERS=/etc/sudoers.d/ginarr
DIR="$(cd "$(dirname "$0")" && pwd)"

die() { echo "error: $*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "run as root (sudo bash $0 ...)"
[ -f "$DIR/ginarr-apt" ] || die "ginarr-apt not found next to $0"

MODE="${1:-}"
case "$MODE" in
  remote)
    KEYFILE="${2:-}"
    [ -f "$KEYFILE" ] || die "usage: $0 remote <pubkey-file>"
    KEY=$(head -1 "$KEYFILE")
    [[ "$KEY" == ssh-ed25519\ * ]] || die "$KEYFILE is not an ed25519 public key"
    USER_NAME=ginarr
    if ! id "$USER_NAME" >/dev/null 2>&1; then
      useradd --system --home-dir /var/lib/ginarr --create-home --shell /bin/bash "$USER_NAME"
    fi
    passwd -l "$USER_NAME" >/dev/null 2>&1 || true
    HOME_DIR=$(getent passwd "$USER_NAME" | cut -d: -f6)
    install -d -o "$USER_NAME" -g "$USER_NAME" -m 700 "$HOME_DIR/.ssh"
    echo "from=\"$FROM\",restrict $KEY" > "$HOME_DIR/.ssh/authorized_keys"
    chown "$USER_NAME:$USER_NAME" "$HOME_DIR/.ssh/authorized_keys"
    chmod 600 "$HOME_DIR/.ssh/authorized_keys"
    ;;
  local)
    USER_NAME="${2:-}"
    [ -n "$USER_NAME" ] && id "$USER_NAME" >/dev/null 2>&1 || die "usage: $0 local <existing-user>"
    ;;
  *) die "usage: $0 remote <pubkey-file> | local <user>" ;;
esac

install -o root -g root -m 755 "$DIR/ginarr-apt" "$WRAPPER"

TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT
echo "$USER_NAME ALL=(root) NOPASSWD: $WRAPPER check, $WRAPPER upgrade, $WRAPPER reboot" > "$TMP"
visudo -cf "$TMP" >/dev/null || die "sudoers syntax check failed, nothing installed"
install -o root -g root -m 440 "$TMP" "$SUDOERS"

# Kubernetes node packages move only through `kubeadm upgrade`, never through apt.
for p in kubelet kubeadm kubectl; do
  if dpkg -s "$p" >/dev/null 2>&1; then apt-mark hold "$p" >/dev/null; fi
done

echo "== installed for user: $USER_NAME"
. /etc/os-release; echo "== os: $PRETTY_NAME ($(uname -m)), host: $(hostname)"
echo "== held packages:"; apt-mark showhold | sed 's/^/   /'
if systemctl is-enabled unattended-upgrades >/dev/null 2>&1; then
  echo "== unattended-upgrades: enabled"
else
  echo "== unattended-upgrades: NOT enabled"
fi
for k in /etc/ssh/ssh_host_ed25519_key.pub; do
  [ -f "$k" ] && echo "== host key: $(ssh-keygen -lf "$k")"
done
echo "== self-test:"
if sudo -u "$USER_NAME" sudo -n "$WRAPPER" check >/dev/null 2>&1; then
  echo "   check: ok"
else
  echo "   check: FAILED"
fi
if sudo -u "$USER_NAME" sudo -k -n id >/dev/null 2>&1; then
  echo "   sudo id: ALLOWED (should be denied!)"
else
  echo "   sudo id: denied (ok)"
fi
