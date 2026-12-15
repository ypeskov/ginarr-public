# `dam-put.sh` — upload an attachment to the Drive DAM

Uploads one binary attachment to `gdrive:Obsidian/main-1/DAM/` at the path it would have had inside the vault, checks it by MD5, and prints the Drive link to put in the note. Exists because the vault sync at the time counted every file version against the plan's storage quota, so scans and photos stay out of the vault; the note links to the Drive copy instead.

## Source

- Script: [`.claude/scripts/dam-put.sh`](../../.claude/scripts/dam-put.sh). Bash plus two one-line Python JSON reads.

## Usage

```bash
.claude/scripts/dam-put.sh <local-file> <vault-relative-path>
.claude/scripts/dam-put.sh /tmp/scan.jpg "Projects/House/_attachments/floor-plan.jpg"
# → https://drive.google.com/file/d/<id>/view
```

The note then links it as `[caption](<url>)`. The link uses the file ID, so it survives a rename or move on Drive. The local file is left in place, and the caller deletes it once the note is updated.

## What it does

1. `rclone copyto` to `$GINARR_DAM_ROOT/<path>`, overwriting a file already at that path.
2. Reads the Drive MD5 and ID with `rclone lsjson --stat --hash` and compares the MD5 with the local `md5sum`. On a mismatch it exits 1 and prints no link.
3. Prints the view URL.

Exit codes: 0 ok, 1 upload or MD5 failure, 2 bad arguments.

## Prerequisites

- `rclone` with the `gdrive` remote (same as [gdrive-index.md](gdrive-index.md)).

## Settings

- `GINARR_DAM_ROOT` — DAM root, default `gdrive:Obsidian/main-1/DAM`. It is a top-level Drive folder on purpose, apart from `services/`, which holds backups only.
