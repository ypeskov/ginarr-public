# Installing Ginarr from scratch

Step-by-step order for bringing a fresh instance up on a new Linux host. Each step links to the doc that owns the detail; this file only fixes the order and makes sure nothing is skipped. Reference material (env files, auth, vault sync, the cron table) lives in [configuration.md](configuration.md); what is tied to Claude Code or the claude.ai account is listed in [portability.md](portability.md).

**Update rule.** A new script, cron line, system package, credential, or external account dependency gets a step here in the same commit that introduces it.

Conventions: `<repo>` is the absolute path of the clone. The reference host runs as user `ginarr`, timezone UTC; every cron time below is UTC, and scripts that care about the owner's local time check it themselves.

## 0. Prerequisites outside the host

- A claude.ai subscription account (interactive sessions, connectors, account skills).
- A Telegram bot token for Ginarr (not shared with any other bot).
- The vault (`~/vault`, Auto-Wiki under `Auto-Wiki/`) on Google Drive in `Vault/main-1 (GD)`, plus the nightly archives in `services/Obsidian/main-1/` (the chat logs are only in the archives). The vault is the data; this repo is only behaviour. Restoring a host means copying the vault back, not rebuilding it.
- SSH access to GitHub for the repo (`git@github.com:<owner>/Ginarr.git`).

## 1. System packages and runtimes

| What | Why | Detail |
|---|---|---|
| `tmux`, `git`, `curl`, `python3`, `pass` + `gpg` | bot session, repo, scripts, secrets | apt |
| `libheif-examples`, `libheif-plugin-libde265` | HEIC photos | [configuration.md](configuration.md) → System packages |
| `poppler-utils` | `pdftoppm` / `pdftotext` so a session can read scanned and text PDFs | [configuration.md](configuration.md) → System packages |
| `typst` (`~/.local/bin`) | PDF generation without Chrome | [configuration.md](configuration.md) → System packages |
| Node 22 via nvm (`~/.nvm/versions/node/v22.22.0`) | `npm` for building the frontend of [Svitok](svitok.md), the vault web UI, on this host; also where the retired `ob` cli lives | [configuration.md](configuration.md) → Vault sync |
| `bun` (`~/.bun/bin`) | runs the `chrome` MCP server via `bunx` | [skills/ginarr-browser-remote.md](skills/ginarr-browser-remote.md) |
| `rclone` (`~/.local/bin`) | vault sync, Google Drive index, vault backup | [scripts/gdrive-index.md](scripts/gdrive-index.md) |
| `yt-dlp` (`~/.local/bin`) + Node | YouTube transcripts | [skills/youtube-transcript.md](skills/youtube-transcript.md) |

Everything else the scripts use is the Python standard library.

## 2. Claude Code

1. Install the CLI: `curl -fsSL https://claude.ai/install.sh | bash` (lands in `~/.local/bin/claude`).
2. `claude` in a terminal, then `/login` with the claude.ai account. Interactive sessions and the `briefing` / `watch` / `think` cron runs use these credentials.
3. `claude setup-token` and write the token straight to `~/.claude-oauth-token` (mode 600), never through chat. Used by the other cron wrappers. See [configuration.md](configuration.md) → `~/.claude-oauth-token`.
4. Install the Telegram plugin: `/plugin install telegram@claude-plugins-official`.

## 3. Repo

1. `git clone git@github.com:<owner>/Ginarr.git <repo>`.
2. `cp .claude/.env.example .claude/.env` and set `GINARR_VAULT_ROOT` (default `~/vault/Auto-Wiki`). See [configuration.md](configuration.md) → `.claude/.env`.
3. `mkdir -p <repo>/.claude/scripts/logs` (cron redirects write there).

## 4. Vault (Google Drive)

1. Configure the `gdrive` rclone remote with its own Google API client ID.
2. Restore the vault: unpack the newest `vault-YYYY-MM-DD.tar.gz` from `gdrive:services/Obsidian/main-1/` into `~/vault` (it carries `Auto-Wiki/logs`, which Drive's live copy does not), then `rclone copy --update "gdrive:Vault/main-1 (GD)" ~/vault` for anything newer than the archive.
3. Make sure `.rclone-test` exists on both sides, run `vault-gdrive-sync.sh --resync --resync-mode newer` once by hand, and check that `logs/` and `wiki/` are under `$GINARR_VAULT_ROOT`.

Detail and failure modes: [scripts/vault-gdrive-sync.md](scripts/vault-gdrive-sync.md).

## 5. Telegram

1. Start a terminal session with the bot's project-local state dir: `TELEGRAM_STATE_DIR=<repo>/.claude/channels/telegram claude`.
2. `/telegram:configure` with the bot token, then pair the owner's account with `/telegram:access`.

The watchdog, `briefing.sh`, `email-digest.sh`, `think.sh` and `lint-wiki-reminder.sh` (through `tg_send.py`), `watch.sh`, `self-review.sh`, `nag.sh`, `server-updates.sh` and `vault-backup.sh` read the token from `.claude/channels/telegram/.env` to send through the Bot API directly.

## 6. claude.ai account

These live on the account, not on the host; a new host sees them after `/login`.

- **Connectors:** Google Calendar, Gmail. Used by `briefing`, `calendar-digest`, `watch`, `think`. A `setup-token` session does not see them.
- **Account skills** (synced to `~/.claude/skills/synced/`; those packed as account plugins, such as `ginarr-browser-remote`, to `~/.claude/plugins/synced/`): built from [`skills/`](../skills/README.md) with `tools/pack_skill.py` and uploaded.

Check: `ls ~/.claude/skills/synced/*/ ~/.claude/plugins/synced/*/` lists them.

## 7. Credentials on the host

| Credential | Used by | Detail |
|---|---|---|
| `pass` store with a gpg key; one entry per mailbox (`email/<mailbox>`), and an OAuth refresh token entry for a mailbox that needs one (`email-oauth/<mailbox>`) | `email-digest`, `send_mail.py` | [skills/email-digest.md](skills/email-digest.md) |
| `rclone` remote `gdrive` (`~/.config/rclone/rclone.conf`) | `gdrive-index.sh`, `vault-backup.sh` | [scripts/gdrive-index.md](scripts/gdrive-index.md) |
| YouTube cookies `~/.config/ginarr/youtube_cookies.txt` (600, dir 700) | `youtube-transcript` | [skills/youtube-transcript.md](skills/youtube-transcript.md) |
| `ginarr-apt` wrapper + sudoers on this host and each managed server; SSH key and `~/.ssh/config` host aliases (e.g. `apt-host-1`), listed in `GINARR_APT_HOSTS` | `server-updates.sh` | [scripts/ginarr-apt.md](scripts/ginarr-apt.md), [scripts/server-updates.md](scripts/server-updates.md) |
| The Mac's public key in this host's `~/.ssh/authorized_keys` | reverse tunnel of the browser bridge | [skills/ginarr-browser-remote.md](skills/ginarr-browser-remote.md) |

## 8. Optional: browser bridge

Register the `chrome` MCP server at local scope (command in [skills/ginarr-browser-remote.md](skills/ginarr-browser-remote.md) → VM side) and install `skills/ginarr-browser/` on the Mac.

## 9. Aldaman and the peer queue

Gives Ginarr its Codex advisor and the `peerq` queue that `.mcp.json` declares and `ginarr-bot.sh` reads the token for. Without this step the bot still runs, only without the queue (the `peerq` MCP server has nothing to connect to), and research errands fall back to the `worker` subagent. Prerequisites: an OpenAI (ChatGPT) account for Codex, Codex CLI installed and logged in under the bot user (`~/.codex`), and Aldaman's instructions repo cloned at `~/Ginarr-codex`; `02-codex.sh` moves both to the `aldaman` user.

1. Go under the bot user in `~/sdk/go` (not a system package), then build the queue: `<repo>/apps/peerq/build.sh` (runs the tests, writes `apps/peerq/bin/peerq`). See [peerq.md](peerq.md) → Build and install.
2. As root, in this order ([scripts/aldaman-setup.md](scripts/aldaman-setup.md) has what each one does):
   1. `.claude/scripts/aldaman/01-user.sh` — user `aldaman`, read-only bind mounts of the vault and the repo, `~/shared/aldaman/`. Needs the bot user's home at mode `750`.
   2. `.claude/scripts/aldaman/02-codex.sh` (or `--fresh`, then `sudo -iu aldaman codex login`) — moves Codex and `Ginarr-codex` to `aldaman`.
   3. `.claude/scripts/aldaman/05-peerq.sh` — `/usr/local/bin/peerq`, tokens, `serve.json` / `worker.json` / `notify.json`, units `peerq-serve`, `peerq-worker` and `peerq-notify`.
   4. `.claude/scripts/aldaman/06-peerq-home.sh` (home 1), then `06-peerq-home.sh 2` … `N` for each extra pool home; each asks for one `codex login --device-auth` on the owner's side.
   5. `.claude/scripts/aldaman/07-chat-peerq.sh` — the queue in Aldaman's interactive chat, so he can open threads to Ginarr; run while he has no turn in progress.
   6. `.claude/scripts/aldaman/08-channel-allowlist.sh` — the machine-wide channel allowlist (`/etc/claude-code/managed-settings.json`), so the main bot loads the `peerq-channel` plugin and Aldaman's threads reach the live session.
   7. Optional, for pictures: `.claude/scripts/aldaman/09-peerq-imager.sh` — the isolated image executor (system unit `peerq-imager`, its own `codex login --device-auth`) and the images-only participant for the Telegram bot; see [peerq.md](peerq.md) → Images.
   8. `.claude/scripts/aldaman/03-verify.sh` — acceptance checks; exit code is the number of failures.

   `04-fix-codex-paths.sh` is a one-off repair for the 2026-10-21 migration and is not part of a fresh install.
3. Restart the bot session so `ginarr-bot.sh` picks up `~/.config/peerq/token`, then check `peerq status` (worker seen, no `holds`, no future `cooldown_until`).

## 10. Cron

Install into the owner's user crontab (`crontab -e`). The watchdog line starts the bot and the sync daemon within a minute.

```cron
* * * * *            <repo>/.claude/scripts/ginarr-watchdog.sh
15 0 * * *           <repo>/.claude/scripts/summarize-day.sh
25 0 * * *           <repo>/.claude/scripts/ingest-and-weave.sh
0 9 * * 0            <repo>/.claude/scripts/lint-wiki-reminder.sh
0 */6 * * *          <repo>/.claude/scripts/lint-indexes.sh
40 1 * * *           <repo>/.claude/scripts/gdrive-index.sh
10 2 * * *           <repo>/.claude/scripts/vault-backup.sh
*/5 * * * *          <repo>/.claude/scripts/spawn-spare.sh sync
0 3,4 * * *          <repo>/.claude/scripts/email-digest.sh
0 4,5 * * *          <repo>/.claude/scripts/briefing.sh
30 17,18 * * *       <repo>/.claude/scripts/briefing.sh
15 4,5 * * *         <repo>/.claude/scripts/watch.sh
45 17,18 * * *       <repo>/.claude/scripts/watch.sh
13,43 * * * *        <repo>/.claude/scripts/watch.sh often
0,30 * * * *         <repo>/.claude/scripts/nag.sh
30 3,4 * * *         <repo>/.claude/scripts/server-updates.sh
```

Optional, off by default and **not** in the live crontab yet: the nightly [self-review](scripts/self-review.md) at 01:10 local. Add it only once the owner agrees:

```cron
10 22,23 * * *       <repo>/.claude/scripts/self-review.sh
```

What each line does: [configuration.md](configuration.md) → Cron lines installed by this repo, and the per-script docs under [scripts/](scripts/index.md).

**External dependency: hung `claude -p` killer.** Ginarr has no guard of its own against a `claude -p` cron run that never exits (on 2026-05-06 an `ingest-and-weave` run hung for six days). The guard is the Telegram bot's `kill-stuck-claude-p.sh` (`*/30 * * * *`, in that bot's own repo), which kills any `claude -p` older than 30 minutes, Ginarr's included. On a host without the Telegram bot, write an equivalent script and cron line.

## 11. Verify

- `tmux ls` shows `ginarr`.
- A Telegram message to the bot gets an answer, and both sides of it appear in `$GINARR_VAULT_ROOT/logs/YYYY/MM/YYYY-MM-DD.jsonl`.
- The last line of `<repo>/.claude/scripts/logs/vault-gdrive-runs.log` is under two minutes old and says `ok`.
- `~/shared/ginarr/last-seen.txt` is refreshed every minute (peer heartbeat, see [scripts/ginarr-watchdog.md](scripts/ginarr-watchdog.md)).
- Next morning: the briefing arrives at 07:00 local and `logs/summaries/` has yesterday's file.
