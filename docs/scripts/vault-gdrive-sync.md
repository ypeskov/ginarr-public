# `vault-gdrive-sync.sh` and `vault-gdrive-check.py` — vault sync with Google Drive

The vault (`~/vault`) is kept in sync with Google Drive by rclone bisync, every minute. This replaced Obsidian Sync and the `ob sync` loop.

| Who | Works with |
|---|---|
| Ginarr (crons, skills, hooks), the sibling Telegram bot | `~/vault` on the server |
| [Svitok](../svitok.md), the owner's web UI for the vault | `~/vault` on the server |
| Obsidian on the owner's laptop | the Drive folder `Vault/main-1 (GD)`, opened as a vault through Google Drive for desktop |
| Phone | Svitok in the browser; the Obsidian app cannot open a Drive folder on iOS |
| Aldaman | read-only bind mount `/srv/aldaman/vault` of `~/vault` |

## Source

- [`.claude/scripts/vault-gdrive-sync.sh`](../../.claude/scripts/vault-gdrive-sync.sh) — one bisync run. No agent.
- [`.claude/scripts/vault-gdrive-check.py`](../../.claude/scripts/vault-gdrive-check.py) — daily health check, Drive check, backup rotation. No agent.
- [`.claude/scripts/vault-gdrive-filters.txt`](../../.claude/scripts/vault-gdrive-filters.txt) — rclone filter rules for bisync and the check. Changing it makes bisync demand a `--resync` run.

## Cron lines

```
* * * * * <repo>/.claude/scripts/vault-gdrive-sync.sh
45 5 * * * /usr/bin/python3 <repo>/.claude/scripts/vault-gdrive-check.py >> <repo>/.claude/scripts/logs/vault-gdrive-check.log 2>&1
```

A normal run takes 7-9 seconds; `flock` on `~/vault-sync/lock` skips a run while the previous one is still going. The check runs at 07:45 local time, after the morning watch run (07:15) has finished writing the thinker journal; at 07:30 it raced that write and reported a false divergence.

## What a sync run does

1. **Guards.** Aborts if `~/vault/Auto-Wiki/index.md` or `~/vault/.rclone-test` is missing, so an absent or wrong folder never turns into a mass delete.
2. **Bisync** `~/vault` ↔ `gdrive:Vault/main-1 (GD)` with `--check-access --check-filename .rclone-test` (the marker must exist on both sides), `--max-delete 5` (percent), `--resilient --recover --max-lock 2m`, `--conflict-resolve newer --conflict-loser delete` (a file changed on both sides keeps the newer copy under its own name; the older one goes to the backup dir of its side; with `none` both copies were renamed to `.conflict1` / `.conflict2` and the real name went missing whenever a file written twice within one run was uploaded mid-change), `--create-empty-src-dirs`, `--drive-skip-gdocs`. Every file bisync overwrites or deletes is kept in `~/vault-sync/backup` (server side) or `gdrive:services/Obsidian/bisync-backup` (Drive side).
3. Appends `start end result [reason]` to `.claude/scripts/logs/vault-gdrive-runs.log`; rclone details go to `vault-gdrive-rclone.log` in the same folder.
4. On failure, one Telegram message per hour at most (`~/vault-sync/alert.stamp`), with the reason taken from that run's log lines, and one "works again" message on the first good run after that.

Manual flags pass through to bisync: `vault-gdrive-sync.sh --resync --resync-mode newer` after a filter change or a path change, `--force` to get past a `--max-delete` stop that was expected.

## Filters

Not synced: `.obsidian/` (the laptop keeps its own in the Drive folder; the server has none), `.trash/`, `Auto-Wiki/logs/` (chat logs can hold secrets and stay on the server only), `.DS_Store`, and the temp files of the vault's writers (`.svitok-*.tmp` from Svitok, `.vwui-*.tmp`, `*.tmp`, `*.tmp.*`, `.state.*`, rclone's `*.partial`).

## What the daily check reports

One Telegram message, only when there is something to say:

- no successful sync run in the last hour (covers a dead cron);
- `~/vault` differs from `gdrive:Vault/main-1 (GD)` under the filters.

It also deletes backup copies older than 30 days in both bisync backup dirs. `vault-gdrive-check.py --print` prints the message instead of sending it.

## Failure cases seen

- **The Drive folder renamed** (renaming `main-1` to `main-1 (GD)` from Obsidian's vault list): bisync found an empty listing where the folder had been and stopped (`Empty current Path2 listing`); nothing was deleted. Fix: new path in the script, one `--resync`.
- **Filter file edited**, even a comment: every run fails with "filters file has changed (must run --resync)" until a `--resync` run.

## How the vault got here

1. A copy of the vault (filters applied, about a thousand files) went to an empty `gdrive:Vault/main-1`, was pulled back to a second folder `~/vault-gdrive`, and bisync ran between those two while the old vault stayed on `ob sync`. For a few hours Ginarr's own files were mirrored one way into the second folder.
2. The switch was made at once rather than running two vaults for a week. `ob sync` was stopped, removed from the watchdog and unlinked (`ob sync-unlink`), so a stray `ob sync --path ~/vault` cannot push the vault to Obsidian's cloud.
3. A root script carried the logs and the last changes over, exchanged the two folders atomically (`mv -T --exchange`), renamed the old one to `~/vault-old`, pointed Svitok at `~/vault` and remounted Aldaman's view. The path every script, skill and session uses did not change, so nothing else had to be edited or restarted.
4. Bisync was re-linked to the new local path with `--resync --resync-mode newer`.

`~/vault-old` is the frozen pre-switch vault (also in the nightly archives). Nothing reads or writes it; delete it once the owner is sure nothing is missing.

The `gdrive` remote (`~/.config/rclone/rclone.conf`) has its own Google API client ID, so the every-minute job does not depend on rclone's shared one.
