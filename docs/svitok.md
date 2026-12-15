# Svitok on production — the owner's web UI for the vault

Svitok is the owner's browser front-end to the vault, served at `https://notes.example.com`. It replaced a commercial product: the vault used to be read and edited in Obsidian and synced with Obsidian Sync; now the server holds the vault, Google Drive carries it to the laptop ([vault-gdrive-sync](scripts/vault-gdrive-sync.md)), and Svitok is the editor in the browser on any device, phone included. The code lives in the Svitok repo (separate, not public yet), developed mostly by a separate dev agent on another server and, when the owner asks here, by Ginarr in the local clone (see "Changing Svitok from here"). Ginarr runs the production install on the server: builds it from the repo, installs upgrades, keeps the unit and the vault it serves. The Svitok repo's own `DEPLOY.md` is the generic install guide; this page is the state of this one server. The scripts named here are in [`deploy/svitok/`](../deploy/svitok/) in this repo, the source of truth; `~/svitok/deploy/` on the server holds symlinks to them plus the staged binary `vaultd.new` (not in git), so `sudo bash ~/svitok/deploy/<script>` works as before. Unit backups the scripts made are in `/root/`.

## What runs where

- Binary: `/usr/local/bin/vaultd` (the previous one: `vaultd.prev`).
- Service: `svitok.service`, runs as `ginarr`, `ProtectSystem=strict`,
  `ProtectHome=tmpfs`. The only parts of the home dir it sees (and may
  write): `~/vault` (the vault) and `~/svitok`, bound in with
  `BindPaths`. See "Sandbox" below.
- Sync with Google Drive is not Svitok's: its own push is off
  (`VAULT_PUSH_REMOTE` unset, `push=false` at start). A save lands on
  disk and the every-minute bisync cron
  ([vault-gdrive-sync](scripts/vault-gdrive-sync.md)) carries it.
- Settings: `/etc/svitok/env` (root, 0600). Edit with
  `sudo vaultd config /etc/svitok/env`; it offers a restart after a save.
- Data: `~/svitok/safety` (every replaced or deleted version of a note,
  with `journal.jsonl`), `~/svitok/state`.
- Caddy proxies `notes.example.com` to `127.0.0.1:3000` and handles TLS.
- Source clone for builds and for Ginarr's own changes:
  `~/projects/vault-webui` (work on `develop`, production from `master`).

## Upgrading (Ginarr does it, no password)

On "pull and upgrade":

```bash
cd ~/projects/vault-webui && git checkout master && git pull --ff-only
export PATH=$HOME/.local/go/bin:$HOME/.nvm/versions/node/v22.22.0/bin:$PATH
(cd web && npm ci) && make release
cp -p bin/vaultd-linux-arm64 ~/svitok/deploy/vaultd.new
sudo -n /usr/local/sbin/svitok-update
```

`svitok-update` (root-owned, the `ginarr` user cannot change it) copies
`vaultd.new`, checks it is an ELF binary that starts, keeps the old one
as `vaultd.prev`, installs, restarts the service and rolls back if it does
not come up listening. "already installed" means nothing to do. Each run
is a line in `/var/log/svitok-update.log`.

The sudoers rule `/etc/sudoers.d/svitok-update` allows exactly
`ginarr ALL=(root) NOPASSWD: /usr/local/sbin/svitok-update ""`, i.e.
that command with no arguments. Both were set up by
`install-self-update.sh`; run it again with sudo to reinstall them.

After an upgrade: open tabs show "This page is out of date" and need a
reload; `journalctl -u svitok -n 5` should show `msg=listening`, and with
the narrow unit a WARN that the safety store is in another mount point
(expected, see below).

Deploy from `master` (the dev agent fast-forwards it when a build is ready). No `make test` here: the dev agent runs the suite before fast-forwarding, on ARM as well, so a second run on this server is redundant. `make release` still fails the chain if the build breaks, and `svitok-update` rolls back a binary that does not come up.

## Changing Svitok from here

When the owner asks Ginarr for a change in Svitok itself, the work is done in `~/projects/vault-webui` under that repo's own rules, which are in its `AGENTS.md` and win over habits from this repo:

- Work on `develop` (`git checkout develop && git pull --ff-only` first: the dev agent pushes there too). Commit and push to `develop`; `master` is only fast-forwarded to `develop`, and only when the owner says to release. Then deploy as in "Upgrading".
- Before a commit `make test` and `make e2e` must pass; a change to the save path also needs `make accept`, and a change to file handling, auth, the API, the offline mode or the service worker needs the `vault-safety-reviewer` subagent on the diff.
- An existing test that fails means the change is wrong: tests are not edited to pass. The browser tests find things by visible names, so a new label can break them (a button named "Close tab" collided with the drawer's "Close"; it became "Remove tab").
- Update `DESIGN.md` and `README.md` of that repo in the same commit.

What the server needs for the tests, beyond the build toolchain:

```bash
export PATH=$HOME/.local/go/bin:$HOME/.nvm/versions/node/v22.22.0/bin:$PATH
cd ~/projects/vault-webui
make build        # web bundle + server; `make e2e` alone rebuilds only the Go binary, with the old bundle inside
make test         # Go with -race, typecheck, vitest; about 2.5 minutes
make e2e          # Playwright, desktop and phone, 4 workers; about 3 minutes
```

Playwright's browsers live in `~/.cache/ms-playwright`. After `npm ci` brings a newer Playwright the tests stop with "Executable doesn't exist"; `cd web && npx playwright install chromium` fetches the matching build (no sudo). WebKit (`E2E_WEBKIT=1`) needs system libraries and is not set up here.

A local copy for a look or a screenshot (`VAULT_ROOT=<copy> VAULT_SAFETY_DIR=<dir> LISTEN_ADDR=127.0.0.1:<port> VAULT_DEV_TOKEN=<32+ chars> bin/vaultd`) is stopped by its PID, never by name: `pkill -f bin/vaultd` also matches `/usr/local/bin/vaultd`, production runs as the same user, and a service ended by SIGTERM is not restarted (`Restart=on-failure`), so a by-name kill takes the site down. Ginarr cannot `systemctl start` it; the way back without a password is `svitok-update` with a binary of the same `master` code and another hash, since it refuses an identical one as "already installed": `git checkout master && make web`, then the arm64 `go build` line of `make release` with `-buildid=restart-<date>` added to `-ldflags`, copy to `~/svitok/deploy/vaultd.new`, `sudo -n /usr/local/sbin/svitok-update`.

How the UI is put together, for the next change: `web/src/route.ts` (addresses, the leave guard, history), `web/src/store.ts` (zustand state and per-device preferences in `localStorage` under `svitok.*`), `web/src/doc.ts` (the one open note and its autosave), `web/src/tabs.ts` (open tabs: addresses only, one note loaded at a time), `web/src/components/` (views), `web/src/i18n.ts` (several UI languages; the tests run in English).

## Sessions

A session ends 7 days after its last use (`VAULT_SESSION_IDLE`), with no cap from sign-in. To end them all: "Sign out on all devices" in the app, `sudo vaultd sessions revoke-all /etc/svitok/env` (no restart needed), or `sudo vaultd config /etc/svitok/env` → `o`, `E`, `y`. A new password, one-time code secret or allowed Google account ends every session at the next start. `sudo vaultd sessions /etc/svitok/env` lists them.

## Why two writable paths and a WARN line

`ProtectSystem=strict` makes each `ReadWritePaths` entry its own mount,
and the kernel refuses rename between mounts (EXDEV) even on one disk.
Early builds failed every save's archiving because of this
("refused (internal)", `.svitok-*.tmp` left next to notes). Current
builds copy into the safety store instead and say so once at start.
Cost: a late write into a replaced file is caught only for 30 s and not
across a restart. The alternative (one mount for the whole home dir plus
a hand-kept `ReadOnlyPaths` list, `fix-safety-mount.sh`) was a temporary
workaround and was dropped: the service faces the internet, so it should
write as little as possible. After any change check that
`find ~/vault -name '.svitok-*'` prints nothing. Since the sandbox
change the two paths are `BindPaths` mounts instead of `ReadWritePaths`;
the EXDEV situation and the WARN line are the same.

## Sandbox

The unit hides the rest of the home dir from the service, so a hole in
`vaultd` does not hand over the keys and tokens that live in `~` (SSH
key, Claude, Google, cloud provider, Telegram, `pass`). This was chosen
over a separate Unix user: `vaultd` sets file modes itself (new notes
`0644`, new folders `0755`, `internal/vault/write.go`), so under another
user Ginarr and the bisync cron could not write what Svitok creates
without a change in Svitok and group permissions across the vault.

- `ProtectHome=tmpfs` + `BindPaths=` the vault and `~/svitok`: nothing
  else of `/home` exists inside.
- `PrivatePIDs=yes`, `MountAPIVFS=yes`, `ProtectProc=invisible`,
  `ProcSubset=pid`: under the same UID, `/proc/<pid>/root` of any other
  `ginarr` process would show that process's full home; in its own PID
  namespace those PIDs do not exist (the same reasoning as for
  `peerq-imager`, [peerq.md](peerq.md)).
- `InaccessiblePaths=/run/user`: no systemd user bus, which could start a
  command outside the sandbox.
- `TemporaryFileSystem=/dev/shm /dev/mqueue`, `InaccessiblePaths=-/dev/hugepages`:
  `PrivateDevices=` binds the host's copies of these into the private `/dev`.

Residuals of the same UID: abstract Unix sockets and the loopback network
are shared with the host, and files the service writes belong to
`ginarr`. Check from inside after a unit change (needs root):

```bash
P=$(systemctl show -p MainPID --value svitok)
sudo nsenter -t $P -m -p -- setpriv --reuid=1000 --regid=1000 --init-groups --no-new-privs ls -A /home/ginarr /proc
```

`/home/ginarr` must list only `vault` and `svitok`, `/proc` only
PID 1 and the probe itself.

## Server config in the repo

`deploy/svitok/` also keeps copies of the two config files that are not scripts:

- `svitok.service`: the systemd unit, as in `/etc/systemd/system/svitok.service` (root, 0600 on the server, so Ginarr cannot read the original).
- `Caddyfile`: the whole `/etc/caddy/Caddyfile`, which today is only the `notes.example.com` block.

These are copies, not the live files: the server reads `/etc`. After any root change to the unit or Caddy, refresh the copy in the same step and commit it, e.g. `sudo install -o ginarr -m 0644 /etc/systemd/system/svitok.service ~/Ginarr/deploy/svitok/svitok.service`. A script that edits the unit should do this itself. `/etc/svitok/env` never goes into git: it holds the password hash and the one-time code secret.

## Scripts in `deploy/svitok/`

- `install-self-update.sh`: installs `svitok-update` and the sudoers rule. The installed `/usr/local/sbin/svitok-update` is a copy taken at install time: after changing it here, rerun this script with sudo.
- `update.sh`: the old manual upgrade (needs `SHA=` set); superseded.
- `narrow-mounts.sh`: back to the two narrow `ReadWritePaths` after the
  temporary workaround.
- `fix-safety-mount.sh`: the temporary workaround (whole home writable);
  reverted by `narrow-mounts.sh`. Do not run again.
- `swap-vaults.sh`, `vault-final-sync.sh`: one-off swap of the
  Drive-synced vault into `~/vault`, retiring Obsidian Sync; history only.
  `vault-final-sync.sh` refers to a mirror list that no longer exists.
- `switch-to-svitok.sh`: one-off rename vault-webui -> svitok (the
  original read-only viewer became the read-write editor); history.
- `install.sh`: the first install (binary, password + TOTP, unit, Caddy).

Unit backups from these scripts are in `/root/` (`svitok.service.*`,
`vault-swap-backup-*`).
