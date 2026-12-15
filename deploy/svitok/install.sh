#!/usr/bin/env bash
# vault-webui first install on the server. Run: sudo bash ~/vault-webui/deploy/install.sh
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
DIR=/home/ginarr/vault-webui/deploy
HOST=notes.example.com
SHA=473eab350055c48b162b6a9ea09a008715321c7754a0d405be9e0579bdf6ac49

echo "== 1. binary"
echo "$SHA  $DIR/vaultd" | sha256sum -c -
install -m 0755 "$DIR/vaultd" /usr/local/bin/vaultd

echo "== 2. secrets and config"
mkdir -p -m 0700 /etc/vault-webui
if [ -f /etc/vault-webui/env ]; then
  echo "/etc/vault-webui/env exists, keeping it"
else
  while :; do
    read -rsp "Web UI password (8+ chars): " P1; echo
    read -rsp "Again: " P2; echo
    [ "$P1" = "$P2" ] && [ ${#P1} -ge 8 ] && break
    echo "mismatch or too short, again"
  done
  HASH=$(printf '%s\n' "$P1" | /usr/local/bin/vaultd hash-password 2>/dev/null); unset P1 P2
  TOTP_OUT=$(/usr/local/bin/vaultd new-totp owner)
  SECRET=$(printf '%s\n' "$TOTP_OUT" | sed -n 's/^VAULT_TOTP_SECRET=//p')
  URI=$(printf '%s\n' "$TOTP_OUT" | grep '^otpauth://')
  umask 077
  cat > /etc/vault-webui/env <<ENV
VAULT_ROOT=/home/ginarr/vault
VAULT_SAFETY_DIR=/home/ginarr/vault-webui/safety
VAULT_STATE_DIR=/home/ginarr/vault-webui/state
VAULT_PUBLIC_URL=https://$HOST
LISTEN_ADDR=127.0.0.1:3000
VAULT_PASSWORD_HASH=$HASH
VAULT_TOTP_SECRET=$SECRET
VAULT_SESSION_IDLE=168h
VAULT_SESSION_MAX=720h
VAULT_READ_ONLY=1
ENV
  chmod 0600 /etc/vault-webui/env
  echo; echo "Scan this into the authenticator app:"
  qrencode -t ansiutf8 "$URI"
  echo "or enter by hand: $SECRET"
  read -rp "Added to the app? Enter to continue " _
  clear
fi

echo "== 3. systemd unit"
cat > /etc/systemd/system/vault-webui.service <<'UNIT'
[Unit]
Description=Vault web UI
After=network.target

[Service]
User=ginarr
Group=ginarr
EnvironmentFile=/etc/vault-webui/env
ExecStart=/usr/local/bin/vaultd
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/home/ginarr/vault /home/ginarr/vault-webui
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true
LockPersonality=true
MemoryDenyWriteExecute=true
CapabilityBoundingSet=
SystemCallArchitectures=native
MemoryMax=256M
LimitNOFILE=4096

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now vault-webui
sleep 2
systemctl is-active vault-webui || { journalctl -u vault-webui -n 30 --no-pager; exit 1; }
journalctl -u vault-webui -n 5 --no-pager

echo "== 4. Caddy"
command -v caddy >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -y caddy
cat > /etc/caddy/Caddyfile <<CADDY
$HOST {
	encode zstd gzip
	reverse_proxy 127.0.0.1:3000
}
CADDY
systemctl enable caddy >/dev/null 2>&1
systemctl reload-or-restart caddy
command -v ufw >/dev/null && ufw status | head -3 || true

echo "== done. check: https://$HOST"
