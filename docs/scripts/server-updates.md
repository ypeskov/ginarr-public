# `server-updates.sh` — daily Ubuntu updates on the owner's servers

Every morning applies pending Ubuntu updates on each connected server through the fixed-action `ginarr-apt` wrapper and reports on Telegram, so the owner does not have to log in to each box himself. Never reboots.

## Source

- Script: [`.claude/scripts/server-updates.sh`](../../.claude/scripts/server-updates.sh).
- Wrapper and installer: [`.claude/scripts/ginarr-apt/`](../../.claude/scripts/ginarr-apt/), see [ginarr-apt.md](ginarr-apt.md).
- Cron line: `30 3,4 * * * <repo>/.claude/scripts/server-updates.sh`.

## What it does

1. Exits unless local time (`OWNER_TZ`) is 06:xx, so one of the two UTC slots fires at 06:30 local year-round (the UTC hours are written for a UTC+2/+3 zone; shift them for yours).
2. Walks the host list from `GINARR_APT_HOSTS` (environment, or a line in `.claude/.env`): space-separated SSH aliases, `local` for Ginarr's own host, remote hosts first and `local` last, for example `GINARR_APT_HOSTS="apt-host-1 apt-host-2 local"` (also the default). The report names each host by its alias. A host whose alias does not resolve in the SSH config is skipped and logged, so a new host goes live as soon as the owner adds its alias.
3. Per host: `ginarr-apt check`; if packages are pending, `ginarr-apt upgrade` (60 min cap, the host's post-upgrade hook included), then `check` again. Upgraded = pending before minus pending after. What stays pending is logged but not reported: Ubuntu phased updates (`apt list --upgradable` shows them, `apt upgrade` defers them until the machine's phase comes up) and held packages such as `kubelet` are expected leftovers.
4. A host may carry an optional post-upgrade hook for software apt does not manage ([ginarr-apt.md](ginarr-apt.md)); the hook is installed on the host by the owner, never chosen by this script. `upgrade` runs it and prints `POST_UPGRADE rc=N`; a non-zero code is reported as a failure line pointing at `/var/log/ginarr-apt.log` on the host. A reboot the hook leaves pending joins the usual reboot line.
5. Per host, reads `df -P /` (as the `ginarr` user, no sudo; locally as the bot's own user). A root filesystem at `DISK_WARN` (75%) or more is reported once; it is reported again only after it grows by `DISK_STEP` (5) more points, and the state resets once usage drops below the threshold. State: `~/.cache/ginarr-server-updates/disk_<alias>` (last reported percent). 75% leaves room to clean up by hand before a service's own garbage collection or a full disk takes over (old container image layers are a typical culprit). No automatic cleanup, by design.
6. Sends one Telegram message through the Bot API every run: a line per host with what was upgraded, a failure, a pending reboot, or "no updates", plus any disk warning. Quiet days send too, so the owner knows the job is alive. A pending reboot is repeated every morning until done.

Remote hosts are reached as the `ginarr` user with `ssh -o BatchMode=yes`; the local host runs `sudo -n /usr/local/sbin/ginarr-apt` as the bot's own user. The chat id is `OWNER_CHAT_ID` from the environment or `.claude/.env`.

## Reboots

The script never reboots. The owner answers "reboot <server>" in the main session, which runs `ginarr-apt reboot` on that host (`shutdown -r +1`). On Ginarr's own host this is deliberate: if the reboot breaks boot, nothing is left to report it.

## Manual runs

- `server-updates.sh check` — check only on every connected host, print a summary with disk usage, send nothing (disk state is not touched).
- `server-updates.sh now` — the full run, skipping the time gate.

Log: `.claude/scripts/logs/server-updates.log` (per-host counts, disk usage, failures, apt output of each upgrade).
