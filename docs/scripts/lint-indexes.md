# `lint-indexes.sh` — scheduled index sync

Cron wrapper that runs Claude headless with the `/lint-indexes` skill in two passes per tick: the **manual side** of the main vault (`~/vault/` minus the `Auto-Wiki/` subtree) and the **wiki half of Auto-Wiki** (`$GINARR_VAULT_ROOT/wiki`). Keeps every folder's `index.md` in sync with the actual on-disk listing without manual intervention.

## Source

- Script: [`.claude/scripts/lint-indexes.sh`](../../.claude/scripts/lint-indexes.sh).
- Skill: [`lint-indexes`](../skills/lint-indexes.md).

## Cron line

```
0 */6 * * * <repo>/.claude/scripts/lint-indexes.sh
```

Fires every 6 hours on the hour: 00:00, 06:00, 12:00, 18:00 UTC. The 00:00 firing is independent of `summarize-day` (00:15) and `ingest-and-weave` (00:25) — different files, no contention.

## What it does

1. Sets `HOME`, `PATH`, loads `.claude/.env`, exports `CLAUDE_CODE_OAUTH_TOKEN` from `~/.claude-oauth-token` when readable, and sets `GINARR_VAULT_ROOT` (Auto-Wiki path — used by the skill to recognize what to skip on pass 1 and as the root of pass 2). Unsets `TELEGRAM_STATE_DIR` (same reason as [`briefing.sh`](briefing.md): an inherited state dir starts a second Telegram poller and knocks the main session's plugin offline, as happened once when the script was run from inside the session).
2. **Pass 1:** invokes `claude -p "/lint-indexes ~/vault --apply --cron"` (the root is `$GINARR_MAIN_VAULT` when set) with `Bash`, `Read`, `Write`, `Edit`, `Glob` allowed and `--permission-mode acceptEdits`. The skill walks the vault, regenerates auto-managed `## Files` / `## Subdirectories` sections in every `index.md`, leaves all other sections untouched, and skips the `Auto-Wiki/` subtree.
3. **Pass 2:** invokes `claude -p "/lint-indexes $GINARR_VAULT_ROOT/wiki --apply --cron"` the same way. `ingest-and-weave` writes entity pages but never touches indexes, so this pass is what keeps `wiki/entities/*/index.md` and `wiki/topics/index.md` current. The root is `wiki/`, not the vault root: `logs/` holds hundreds of JSONL files and indexing them is noise. Added after one entity folder's index was found listing 4 of 36 pages.
4. Appends a timestamped block per pass to the log (`=== <ts> === main vault: ...` / `=== <ts> === auto-wiki: ...`).

## Why `--cron`

`/lint-indexes` writing outside `$GINARR_VAULT_ROOT` (i.e. into the manual vault) normally requires explicit owner confirmation in the conversation — a guard against the skill clobbering personal notes by surprise. `--cron` tells the skill that the crontab entry IS the standing authorization for this root, so the interactive pause is skipped. Only this wrapper script passes `--cron`; the skill never infers it from natural language.

## Logs

- File: `<repo>/.claude/scripts/logs/lint-indexes.log`.
- Each run starts with `=== <UTC timestamp> ===` and ends with `exit: <code>`.
- Rotation: none. Tail with `tail -n 200 ~/Ginarr/.claude/scripts/logs/lint-indexes.log` if anything looks off.

## Operational notes

- **Idempotent.** A run with no on-disk changes since the previous one writes nothing — every directory's auto sections compare equal to the freshly computed ones, no diff, no edit.
- **Renames look like delete + add.** No rename detection; a renamed file shows up as the old entry removed and the new entry added (with a description regenerated from the new file's first H1).
- **Custom-grouped files are not duplicated.** If a file is mentioned in some non-auto section (e.g. `## Summary documents`), the linter sees it as already covered and won't re-add it to `## Files`.
- **Auto-Wiki is covered only under `wiki/`.** Pass 1 skips the whole `Auto-Wiki/` subtree; pass 2 walks `Auto-Wiki/wiki/` explicitly. `Auto-Wiki/logs/` and other non-wiki subtrees are never indexed by cron; run `/lint-indexes` manually with an explicit root if you ever want that.
- **Failure mode.** If the `claude` CLI is unavailable or the vault path doesn't exist, the pass logs the error and a non-zero `exit:` line; the wrapper itself still exits 0, and the second pass runs regardless. There is no retry — the next 6-hour tick will pick up where this one left off.

## Removing or changing the schedule

```
crontab -e
```

The line is the only one referencing `lint-indexes.sh`. Delete it to disable scheduled sync; the skill remains usable manually via `/lint-indexes`. To change the cadence, edit the cron expression — every-6-hours is a default tradeoff and not load-bearing. To drop the Auto-Wiki pass, remove the second `claude -p` block from the wrapper.
