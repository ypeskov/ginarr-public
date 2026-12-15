#!/usr/bin/env python3
"""Daily check of the vault's sync with Google Drive.

1. Health: the last successful vault-gdrive-sync.sh run is under an hour old
   (covers a dead cron as well as a failing bisync).
2. Drive: ~/vault matches gdrive:Vault/main-1 (GD) under the sync
   filters.

Also rotates the bisync backup dirs (30 days).

Sends one Telegram message if either has something to say, silence
otherwise. `--print` prints the message instead of sending it.

Cron: daily. No agent.
"""
import datetime as dt
import os
import subprocess
import sys
import tempfile
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
HOME = Path.home()
VAULT = Path(os.environ.get("GINARR_MAIN_VAULT", HOME / "vault"))
REMOTE = os.environ.get("VAULT_GDRIVE_REMOTE", "gdrive:Vault/main-1 (GD)")
FILTERS = REPO / ".claude/scripts/vault-gdrive-filters.txt"
RUNS = REPO / ".claude/scripts/logs/vault-gdrive-runs.log"
BACKUP_REMOTE = os.environ.get("VAULT_GDRIVE_REMOTE_BACKUP", "gdrive:services/Obsidian/bisync-backup")
BACKUP_KEEP_DAYS = 30
LIST_CAP = 25
os.environ["PATH"] = f"{HOME}/.local/bin:" + os.environ.get("PATH", "")


def rclone_check(a, b, extra=()):
    """Return {'*': [...], '+': [...], '-': [...]} or raise on a real error."""
    cmd = ["rclone", "check", str(a), str(b), "--filter-from", str(FILTERS),
           "--drive-skip-gdocs", "--combined", "-", *extra]
    p = subprocess.run(cmd, capture_output=True, text=True)
    # exit 1 = differences found; anything else non-zero is an error
    if p.returncode not in (0, 1):
        raise RuntimeError(p.stderr.strip().splitlines()[-1] if p.stderr.strip() else f"exit {p.returncode}")
    out = {"*": [], "+": [], "-": []}
    for line in p.stdout.splitlines():
        if len(line) > 2 and line[0] in out:
            out[line[0]].append(line[2:])
    return out


def last_ok_age_min():
    try:
        lines = RUNS.read_text().splitlines()
    except FileNotFoundError:
        return None
    for line in reversed(lines):
        parts = line.split()
        if len(parts) >= 3 and parts[2] == "ok":
            end = dt.datetime.strptime(parts[1], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=dt.timezone.utc)
            return (dt.datetime.now(dt.timezone.utc) - end).total_seconds() / 60
    return None


def bullets(paths):
    shown = [f"- {p}" for p in sorted(paths)[:LIST_CAP]]
    if len(paths) > LIST_CAP:
        shown.append(f"- ...and {len(paths) - LIST_CAP} more")
    return shown


def main():
    msg = []

    age = last_ok_age_min()
    if age is None or age > 60:
        when = "never" if age is None else f"{int(age // 60)} h ago"
        msg.append(f"The last successful sync with Google Drive: {when}.")

    try:
        d = rclone_check(VAULT, REMOTE)
        drift = d["*"] + d["+"] + d["-"]
        if drift:
            msg.append("")
            msg.append(f"The vault on the server and Drive differ in {len(drift)} files:")
            msg += bullets(drift)
    except RuntimeError as e:
        msg.append(f"Comparing the vault with Drive failed: {e}")

    # Rotation of bisync backup dirs (overwritten / deleted versions).
    for target in (str(HOME / "vault-sync/backup"), BACKUP_REMOTE):
        subprocess.run(["rclone", "delete", target, "--min-age", f"{BACKUP_KEEP_DAYS}d", "--rmdirs"],
                       capture_output=True)

    if not msg:
        return 0
    text = "\n".join(msg).strip() + "\n"
    if "--print" in sys.argv:
        print(text, end="")
        return 0
    with tempfile.NamedTemporaryFile("w", suffix=".txt", delete=False) as f:
        f.write(text)
    try:
        return subprocess.run([sys.executable, str(REPO / ".claude/scripts/tg_send.py"), f.name],
                              stdout=subprocess.DEVNULL).returncode
    finally:
        os.unlink(f.name)


if __name__ == "__main__":
    sys.exit(main())
