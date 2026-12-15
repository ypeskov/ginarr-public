# `vault-backup.sh` — nightly vault backup to Google Drive

Packs the whole vault (`~/vault`, Auto-Wiki and `.obsidian/` included) into one `tar.gz` and uploads it to Google Drive, keeping 90 days of archives. Added after an incident in which deleting the vault folder on one laptop propagated through the vault sync and removed several hundred log files on the server.

## Source

- Script: [`.claude/scripts/vault-backup.sh`](../../.claude/scripts/vault-backup.sh). No agent, no Python beyond a one-line size lookup.

## Cron line

```
10 2 * * * <repo>/.claude/scripts/vault-backup.sh
```

02:10 UTC daily, after `summarize-day` (00:15), `ingest-and-weave` (00:25) and `gdrive-index` (01:40), so the previous day's summary and entity updates are in the archive. A run takes about 25 seconds.

## Prerequisites

- `rclone` with the `gdrive` remote (same as [gdrive-index.md](gdrive-index.md)).
- The Telegram bot token in `.claude/channels/telegram/.env` for alerts.

## What it does

1. `tar -czf` of the vault into a temp dir as `vault-YYYY-MM-DD.tar.gz` (UTC date). tar exit code 1 (a file changed while being read, normal while the sync job or a cron writes) is accepted; 2 is a failure.
2. Uploads it with `rclone copyto` to `gdrive:services/Obsidian/main-1/`, next to other service backups in `services/`. A second run on the same day overwrites that day's archive.
3. Rotation: `rclone delete --min-age 90d` over `vault-*.tar.gz` in that folder only. It runs only after a successful upload, so a stretch of failed nights cannot rotate the last good archives away.
4. Removes the temp dir.

About 15-20 MB per archive since the binary attachments moved to the Drive DAM (see [dam-put.md](dam-put.md)), down from about 90 MB, so 90 days is well under 2 GB of Drive. The first archive after such a move trips the shrink guard by design; that one alert is expected.

## Alerts

Telegram to the owner, only when:

- the vault folder is missing, tar fails, or the upload fails (nothing rotated);
- **shrink guard:** the new archive is under half the size of the newest one already on Drive. It is still uploaded (older copies stay for 90 days), but the owner hears about it the same night.

## Settings

Environment overrides, all optional: `VAULT_BACKUP_SRC` (default `~/vault`), `VAULT_BACKUP_DEST` (default `gdrive:services/Obsidian/main-1`), `VAULT_BACKUP_KEEP_DAYS` (default `90`).

## Restore

```
rclone copy gdrive:services/Obsidian/main-1/vault-YYYY-MM-DD.tar.gz /tmp/restore/
tar -xzf /tmp/restore/vault-YYYY-MM-DD.tar.gz -C /tmp/restore/
```

Take the `vault-gdrive-sync.sh` line out of cron before copying files back into the live vault, and put it back after checking the result: bisync would carry old versions to Drive and the laptop (it keeps what it overwrites in its backup dirs, and stops on a mass delete, but do not lean on that).

## Logs

- File: `<repo>/.claude/scripts/logs/vault-backup.log`.
- Each run: `=== <UTC timestamp> ===`, archive name / size / file count, upload target, number of archives kept, `exit: <code>`; `FAIL:` / `WARN:` lines on problems.
- Rotation: none.
