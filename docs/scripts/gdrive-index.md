# `gdrive-index.sh` / `gdrive_index.py` — nightly Google Drive index

Rebuilds one generated note in the main vault, `GDrive Index/Google Drive tree.md`, from a metadata-only listing of My Drive. Per folder it records file count, size, years and types; file names are listed only where they are useful. Nothing on Drive is downloaded, moved or deleted.

## Source

- Wrapper: [`.claude/scripts/gdrive-index.sh`](../../.claude/scripts/gdrive-index.sh) — sets `PATH` (rclone lives in `~/.local/bin`), sources `.claude/.env`, appends to the log.
- Logic: [`.claude/scripts/gdrive_index.py`](../../.claude/scripts/gdrive_index.py) — pure Python, stdlib only.

## Cron line

```
40 1 * * * <repo>/.claude/scripts/gdrive-index.sh
```

01:40 UTC daily, clear of `summarize-day` (00:15), `ingest-and-weave` (00:25) and the 00:00 `lint-indexes` tick. A full run takes about 10 seconds.

## Prerequisites

- `rclone` with a remote named `gdrive` (full `drive` scope, own OAuth client in a Google Cloud project, app published so the refresh token does not expire). Config: `~/.config/rclone/rclone.conf`.
- The vault folder `GDrive Index/` must exist; the script refuses to create it.

## What it does

1. Runs `rclone lsjson -R --fast-list gdrive:` (override with `GDRIVE_REMOTE`, binary with `RCLONE`).
2. Builds a folder tree and assigns every folder a mode by the longest matching prefix in `MODES`:
   - **list** — stats plus every direct file (name, type, size, date): e.g. the root, Manuals, tmp, Other, Personal.
   - **count** — stats plus one line of counters per immediate child, nothing deeper: e.g. Archive, Books, Films, Music, services, Screenshots, Personal/Photos, Personal/Archive.
   - **sensitive** — stats only, no file or subfolder names: e.g. Personal/Recovery codes, Personal/Docs/Passport, Personal/Health.
   - The folder names shipped in `MODES` are examples; edit them to match your Drive.
   - A top-level folder missing from `MODES` is treated as **count** and flagged in the note as unclassified, so new folders never leak names by default.
3. A listed folder with more than `BULK_LIMIT` (100) direct files shows counters only (a scan series, say).
4. Writes the note: frontmatter (`generated`, `files`), totals, a top-level table, a "fresh in the last 14 days" section over listed folders (bulk uploads to one folder collapse into one line), then one heading per folder.

Google-native files have no size (rclone reports `-1`); they are counted as zero bytes, typed as Google Doc / Google Sheet / ..., and shown without rclone's export extension.

## Safety rails

- **Owns one file.** Any other note in the folder is never written; the folder's `index.md` is kept by `lint-indexes`.
- **Shrink guard.** If the listing has fewer than half the files recorded in the previous note's `files:` frontmatter, the run exits non-zero without writing — an rclone hiccup must not wipe the index.
- **No churn.** If nothing but the timestamp changed, the file is left alone (no vault sync traffic).
- **Atomic write.** Temp file in the same folder, then `os.replace`.

## Not covered

Computer backups live outside My Drive and are not visible to the `gdrive` remote; trash and "Shared with me" are excluded as well.

## Manual runs

```
.claude/scripts/gdrive-index.sh                       # same as cron
python3 .claude/scripts/gdrive_index.py --dry-run     # print the note, write nothing
python3 .claude/scripts/gdrive_index.py --input dump.json --dry-run   # from a saved lsjson dump
```

`--remote` (default `$GDRIVE_REMOTE` or `gdrive:`) and `--vault` (default `$GINARR_MAIN_VAULT` or `~/vault`) override the source and the target vault. To change what is listed or hidden, edit `MODES` at the top of `gdrive_index.py`.

## Logs

- File: `<repo>/.claude/scripts/logs/gdrive-index.log`.
- Each run: `=== <UTC timestamp> ===`, then `written: ...` / `unchanged: ...` or the error, then `exit: <code>`.
- Rotation: none.
