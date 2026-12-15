# `ginarr-apt/` — fixed-action apt wrapper and its installer

Gives Ginarr exactly three privileged actions on a server, and nothing else: no LLM session ever gets root. Ginarr reads mail, the web and Telegram, so a prompt injection must not become a root shell.

## Files

- [`ginarr-apt`](../../.claude/scripts/ginarr-apt/ginarr-apt) — installed as `/usr/local/sbin/ginarr-apt` (root, 755). Actions:
  - `check` — `apt-get update`, the list of upgradable packages, then `REBOOT_REQUIRED` and the packages from `/var/run/reboot-required.pkgs` if a reboot is pending.
  - `upgrade` — `apt-get -y --with-new-pkgs upgrade` with `--force-confdef --force-confold` (keeps local config files), logged to `/var/log/ginarr-apt.log`. Stays within the current Ubuntu release, never removes packages, respects `apt-mark hold`. Then, if the host has one, runs the optional post-upgrade hook (below) and prints `POST_UPGRADE rc=<code>`.
  - `reboot` — `shutdown -r +1`.
  - Waits up to 10 minutes for the dpkg lock (`DPkg::Lock::Timeout`) when `unattended-upgrades` is running, and sets `NEEDRESTART_MODE=l` so services are listed, never restarted.
- [`install.sh`](../../.claude/scripts/ginarr-apt/install.sh) — idempotent setup, run by the owner as root:
  - `sudo bash install.sh remote <pubkey-file>` — creates the system user `ginarr` (password locked, home `/var/lib/ginarr`), writes `authorized_keys` as `from="<Ginarr host v4,v6>",restrict <key>` (addresses from `GINARR_APT_FROM`).
  - `sudo bash install.sh local <user>` — for Ginarr's own host, no SSH user.
  - Both: install the wrapper, write `/etc/sudoers.d/ginarr` with `NOPASSWD` on exactly the three calls (validated by `visudo -cf` before install), put `kubelet` / `kubeadm` / `kubectl` on hold when present (Kubernetes nodes move through `kubeadm upgrade`, not apt), then print the OS, held packages, `unattended-upgrades` state, the ED25519 host key fingerprint and a self-test (`check` passes, `sudo id` is denied).

## Post-upgrade hook (optional, per host)

For software on a host that apt does not upgrade (an application installed from its own setup script, for example), the owner may install an executable at `/etc/ginarr-apt/post-upgrade` on that host. The wrapper runs it after a successful `upgrade` only if it is a regular file owned by root and not writable by group or others; anything else at that path is ignored and reported as `POST_UPGRADE rc=126`. The hook runs under `setsid` (a dropped SSH session does not kill it halfway) with `APT_CONFIG` pointing at a one-line file that sets `DPkg::Lock::Timeout "600"` (so its own `apt-get` calls wait for a concurrent apt run instead of failing), behind `/run/ginarr-apt-hook.lock`, with its output in `/var/log/ginarr-apt.log`. Its exit code does not change `upgrade`'s; it is printed as `POST_UPGRADE rc=<code>` for `server-updates.sh` to report. Nothing about the hook comes from the caller: no new sudoers entry, no argument. Since `server-updates.sh` calls `upgrade` only when apt has something pending, the hook runs on those mornings only; it should be idempotent and do nothing when there is nothing to do.

## Connecting a new host

1. Copy `ginarr-apt`, `install.sh` and `ginarr_apt.pub` (from the owner's SSH key directory on the Ginarr host) to the host and run `sudo bash install.sh remote ginarr_apt.pub`.
2. On the Ginarr host, add a `Host apt-<name>` block to the SSH config (`User ginarr`, `IdentityFile` pointing at `ginarr_apt`, `IdentitiesOnly yes`). Ginarr cannot edit the SSH directory (denylist hook), so the owner does this.
3. First `ssh apt-<name> true` by the owner: compare the host key with the fingerprint `install.sh` printed.
4. Add the alias to `GINARR_APT_HOSTS` (see [server-updates.md](server-updates.md)) if it is not there yet.

Updating the wrapper on an already connected host is a rerun of `install.sh` with the same arguments.
