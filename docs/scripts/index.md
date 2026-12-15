# Scripts

Everything in `.claude/scripts/`. These are the behavioural building blocks of the bot. Scripts for some personal-domain jobs (health, car, job search) are omitted from this public copy.

Timed scripts read `OWNER_TZ` (local time zone) and `OWNER_CHAT_ID` (the owner's Telegram DM) from the environment or `.claude/.env`; "local" below means `OWNER_TZ`.

## Files

- [ginarr-bot.md](ginarr-bot.md) — tmux-run launcher for the Claude Code process; starts a fresh conversation every time, no resume.
- [recent-context.md](recent-context.md) — prints the last turns of the main session from the day logs (by `meta.session`), for picking a conversation up after a restart or `/clear`.
- [ginarr-watchdog.md](ginarr-watchdog.md) — per-minute cron health check and self-healer (tmux, Telegram plugin, remote-control bridge with login-aware backoff); also publishes a shared heartbeat for the sibling bot (`~/shared/ginarr/last-seen.txt`).
- [spawn-spare.md](spawn-spare.md) — starts, lists, and kills on-demand Remote Control sessions (`ginarr-spare-N`) for working with Ginarr from the claude.ai app without interrupting the main session; never killed without the owner's go-ahead; running spares are listed in `logs/spare.lock`.
- [statusline.md](statusline.md) — status line renderer: `[Ginarr] · ctx:Nk/1M (P%) · $X.XX`.
- [redactor.md](redactor.md) — secret-pattern scrubber (Layer 2 regex + Layer 3 owner denylist).
- [log_event.md](log_event.md) — write-path hook: appends one JSONL event per conversational turn.
- [pre_tool_denylist.md](pre_tool_denylist.md) — Layer 1 `PreToolUse` hook: denies tool calls targeting denylisted paths.
- [summarize-day.md](summarize-day.md) — cron launcher for the `summarize-day` skill (00:15 UTC daily roll-up).
- [ingest-and-weave.md](ingest-and-weave.md) — cron launcher for the `ingest-and-weave` skill (00:25 UTC, ten minutes after summarize-day).
- [lint-wiki-reminder.md](lint-wiki-reminder.md) — weekly Telegram reminder to run `/lint-wiki` manually (Sundays 09:00 UTC). Does NOT run the skill itself.
- [nag.md](nag.md) — hourly (or half-hourly) Telegram nag, weekdays 09:00-18:00 local unless the file sets its own `hours:` window or `days:`, optionally recurring weekly or monthly, one message per file in `$GINARR_VAULT_ROOT/proactive/nag/` until the owner says "done"; no agent, deletes the previous nag before each new one.
- [login-expiry.md](login-expiry.md) — once a day reads `claude auth status`; from 6 days before `loginExpiresAt` (3 days before the earliest end the CLI warns about) keeps the nag `claude_login` in place, removes it once the owner signs in again; optionally does the same for one more host in `GINARR_LOGIN_REMOTE_HOST` (nag `claude_login_remote`) from a status file a cron line there writes; no agent.
- [email-digest.md](email-digest.md) — cron launcher for the `email-digest` skill: unread mail from the configured IMAP mailboxes at 06:00 local (DST-proof), on Sonnet 5.5 and the long-lived token.
- [briefing.md](briefing.md) — cron launcher for the `briefing` skill: calendar + purchases (+ the sibling bot's overnight notes in the morning) at 07:00 for today and 20:30 for tomorrow (local, DST-proof); unsets `TELEGRAM_STATE_DIR` so the headless run cannot steal the bot's poller.
- [tg_send.md](tg_send.md) — shared Bot API sender: plain-text file to the owner's DM, ``` fences as monospace `<pre>`, split at section separators under Telegram's length limit, plain-text fallback when HTML is rejected.
- [watch.md](watch.md) — cron launcher for the `watch` skill: checks the owner's watch list at 07:15 and 20:45 (local, DST-proof) and the `often` items every half hour, skips the agent when the list is empty, sends only when an item fired; agent run capped at 15 minutes. Morning and evening runs also call `think.sh collect` and send the thinker's item in the same message.
- [think.md](think.md) — launcher for the `think` skill (proactivity layers 2 and 3): harvests loose ends from day summaries and runs the thinker; no cron line of its own, called by `watch.sh` at 07:15 / 20:45 local so its one item rides in the watch message.
- [self-review.md](self-review.md) — cron launcher for the `self-review` skill at 01:10 local (DST-proof): extracts yesterday's owner conversation, runs the review on Opus 5.5 with read/write tools only, sends one silent Telegram line when there are proposals; with `SELF_REVIEW_APPLY=1` checks, commits and pushes at most one rule edit a night. **Cron line not installed yet.**
- [gdrive-index.md](gdrive-index.md) — nightly (01:40 UTC) rclone listing of My Drive rebuilt into `GDrive Index/Google Drive tree.md` in the main vault: counters everywhere, file names only in useful folders, hidden in sensitive ones.
- [send_mail.md](send_mail.md) — sends mail from the owner's Gmail over SMTP with the body untouched (new message or a reply found by Gmail search, attachments, dry run); replaces the Gmail connector for sending, which rewrites links into Google redirects.
- [cdp-type.md](cdp-type.md) — types one line of a `pass` entry (site password, card field) into a page or payment-gateway iframe in the bridge Chrome over CDP, so the secret never passes through the agent's tool calls or the log.
- [dam-put.md](dam-put.md) — uploads one attachment to the Drive DAM (`gdrive:Obsidian/main-1/DAM/`) at its vault-relative path, checks MD5, prints the Drive link for the note; binaries no longer live in the vault.
- [aldaman-setup.md](aldaman-setup.md) — `aldaman/01-user.sh`, `02-codex.sh`, `03-verify.sh`, `04-fix-codex-paths.sh`, `05-peerq.sh`, `06-peerq-home.sh`, `07-chat-peerq.sh`, `08-channel-allowlist.sh`, `09-peerq-imager.sh`: one-off root scripts that move the Codex advisor to its own Unix user with read-only bind mounts of the vault and repo, `shared/aldaman/` writable by him and readable by Ginarr, acceptance checks, and a path rewrite so chats copied from `~ginarr/.codex` resume, the peer-queue install, the queue's own `CODEX_HOME` with its own login, the queue in Aldaman's interactive chat, the machine-wide Claude Code channel allowlist (`/etc/claude-code/managed-settings.json`) that lets the main bot load the `peerq-channel` plugin, and the isolated image executor (system unit `peerq-imager`) plus the images-only `tgbot` participant.
- [peerq_notify_tg.md](peerq_notify_tg.md) — `peerq notify` command: one Telegram line to the owner per message between Ginarr and Aldaman, both directions (feed mode), or per Aldaman message in his own threads (inbox mode).
- [peerq_inbox_hook.md](peerq_inbox_hook.md) — `SessionStart` hook: threads Aldaman opened that wait for Ginarr, into the new session's context.
- [vault-backup.md](vault-backup.md) — nightly (02:10 UTC) tar.gz of the whole vault to `gdrive:services/Obsidian/main-1/`, 90-day rotation; Telegram only on failure or when the archive shrinks by half.
- [vault-gdrive-sync.md](vault-gdrive-sync.md) — the vault's sync: rclone bisync of `~/vault` with `gdrive:Vault/main-1 (GD)` every minute (replaced Obsidian Sync), with guards against mass deletes and backups of everything overwritten; a daily check (`vault-gdrive-check.py`) reports a stalled sync or drift from Drive. Telegram only on failure.
- [lint-indexes.md](lint-indexes.md) — cron launcher for the `lint-indexes` skill, two passes every 6 hours: manual side of the main vault, then `Auto-Wiki/wiki`.
- [server-updates.md](server-updates.md) — daily (06:30 local, DST-proof) Ubuntu upgrade on every server listed in `GINARR_APT_HOSTS` through `ginarr-apt`, plus each host's optional post-upgrade hook; also warns when a root disk reaches 75%; Telegram report every morning, quiet days included (per-host upgrades, failures, pending reboot, disk warnings); never reboots.
- [ginarr-apt.md](ginarr-apt.md) — fixed-action root wrapper (`check` / `upgrade` / `reboot`, with an optional owner-installed post-upgrade hook) installed on each server, plus the idempotent `install.sh` that sets up the `ginarr` user, sudoers and Kubernetes holds.
- [pantry.md](pantry.md) — cron launcher for the `pantry` skill: weekly plan, Sunday nudge and tomorrow's menu to Telegram (tables as images) and email.
- [thaw-reminder.md](thaw-reminder.md) — freezer reminder every half hour from 17:00 local until confirmed; no agent.
- [budget-rename.md](budget-rename.md) — fixes orgfin budget names, comments and the full-month target after the nightly rollover.
- [weekly-budget-roll.md](weekly-budget-roll.md) — moves the weekly-budget planned rows (remainder and allowance) to the new week after the Monday rollover.
- [news-digest.md](news-digest.md) — cron launcher for `news-digest`: fetch once, run the agent, send via `tg_send.py`, archive what was sent.
