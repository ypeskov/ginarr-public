# Configuration

Environment variables and config files that drive the bot's runtime behaviour.

## `.claude/.env` — bot environment

Sourced by `.claude/scripts/ginarr-bot.sh` at startup with `set -a`, so every variable defined here is exported and inherited by the Claude Code process and every hook it spawns.

**Gitignored.** A committed template lives at [`.claude/.env.example`](../.claude/.env.example); to bootstrap a new machine, copy it to `.claude/.env` and edit.

### Variables

| Name                | Purpose                                                                       | Required |
|---------------------|-------------------------------------------------------------------------------|----------|
| `GINARR_VAULT_ROOT` | Absolute path to the Auto-Wiki vault (data side: `logs/` + `wiki/`).       | Yes      |
| `PEERQ_TOKEN`       | Bearer token for the `peerq` queue ([peerq.md](peerq.md)). Not set here: `ginarr-bot.sh` reads it from `~/.config/peerq/token`. | No |
| `SELF_REVIEW_APPLY` | `1` lets the nightly [self-review](scripts/self-review.md) apply one guarded rule edit a night and commit / push it; unset or `0` (default) means proposals only. | No |
| `SELF_REVIEW_MODEL` | Model for the self-review run; default `claude-opus-5-5`. | No |
| `GINARR_APT_HOSTS` | Space-separated SSH aliases of the servers [`server-updates.sh`](scripts/server-updates.md) upgrades, `local` for this host, e.g. `apt-host-1 apt-host-2 local` (the default). | No |
| `GINARR_LOGIN_REMOTE_HOST` | SSH alias of one more host whose Claude sign-in [`login-expiry.sh`](scripts/login-expiry.md) watches; unset means this host only. | No |
| `KCAL_API_URL`, `KCAL_API_KEY` | Base URL and API key of Kkal Tracker, the owner's self-hosted calorie tracker, read by [`pantry`](skills/pantry.md) and [`meal-pick`](skills/meal-pick.md). | For pantry |
| `PANTRY_FOOD_CATEGORY`, `PANTRY_NON_GROCERY`, `PANTRY_SUNDAY_MIN`, `PANTRY_NO_EMAIL`, `PANTRY_TG_TEXT` | Pantry tuning: the orgfin grocery category, categories that are not groceries, the Sunday threshold, delivery switches. See [`scripts/pantry.md`](scripts/pantry.md). | No |
| `ORGFIN_CLIENT`, `BUDGET_*` | Path to the orgfin-finance client and the budget names / labels the budget scripts match. See [`scripts/budget-rename.md`](scripts/budget-rename.md) and [`scripts/weekly-budget-roll.md`](scripts/weekly-budget-roll.md). | No |
| `NEWS_DIGEST_FEEDS`, `NEWS_DIGEST_LANG` | JSON file with digest sections and feeds; digest language (default English). See [`skills/news-digest.md`](skills/news-digest.md). | No |

If `GINARR_VAULT_ROOT` is unset, `log_event.py` prints a message to stderr and exits 0 — the bot runs, but no events are captured.

## `.claude/channels/telegram/.env` — Telegram plugin config

Managed by the Telegram channel plugin, **not** by this repo. Holds `TELEGRAM_BOT_TOKEN` and similar plugin state. Set via the `/telegram:configure` skill (invoked once from a terminal Claude session, not from the bot itself).

`ginarr-watchdog.sh` reads the token from this file directly to call `getMe` as a liveness probe.

## `.claude/settings.json` — `env` block

Variables Claude Code exports into its own process for every session started in this repo (interactive, Telegram bot, and `claude -p` cron runs).

| Name                         | Value               | Purpose |
|------------------------------|---------------------|---------|
| `CLAUDE_CODE_SUBAGENT_MODEL` | `claude-sonnet-5-5` | Default model for subagents spawned via the Agent tool. Keeps research, sweeps and extraction off Opus to save plan quota. An explicit `model` argument on the Agent call (e.g. `opus` for refactoring or deep analysis) or a `model:` field in an agent definition overrides it. Routing rules live in `CLAUDE.md` → Subagent model routing; routine work goes to the [`worker`](agents/worker.md) agent, which also pins effort to `medium`. |

The main session's model is not affected; it still follows `/model` or the account default.

## `.claude/settings.json` — `autoCompactWindow`

Set to `1000000`. It is the context size at which Claude Code auto-compacts the conversation, and `/context` shows it as the maximum. Without the key, Claude Code 2.1.300 resolves the window in this order: `CLAUDE_CODE_AUTO_COMPACT_WINDOW` env, the `autoCompactWindow` setting, then a server-provided value for the account or an experiment, then the model default. On 2026-10-16 the server path capped Ginarr at 600k on the 1M-context Opus model, so the setting pins the full window. It lives in the project file on purpose: `~/.claude/settings.json` is read by every Claude Code session of the bot's Linux user, the Telegram bot included, and the Telegram bot keeps its own 600k in its own repo's `.claude/settings.local.json`. Takes effect on the next session start.

## `~/.claude-oauth-token` — Claude auth for headless runs

Interactive sessions (the Ginarr bot, its spares, the Telegram bot's main session) authenticate through `~/.claude/.credentials.json`: an 8-hour access token plus a single-use refresh token, shared by every Claude process of the bot's Linux user. Each `claude -p` cron run used to refresh against the same file, so concurrent refreshes could burn the refresh token and log every session out at once (suspected cause of the 2026-10-14 night outage). The refresh token also carries a hard expiry of about 30 days from `/login`.

Cron wrappers that call `claude -p` now export `CLAUDE_CODE_OAUTH_TOKEN` from `~/.claude-oauth-token` (mode 600, one line) when the file is readable, and never touch the shared credentials file. In this repo: `summarize-day.sh`, `ingest-and-weave.sh`, `lint-indexes.sh`, `email-digest.sh`, `self-review.sh`. The Telegram bot's cron wrappers in its own repo do the same. Without the file the wrappers fall back to the credentials file as before.

Because the connector-dependent wrappers and the bridge stay on `/login`, its hard expiry is watched by [`login-expiry.sh`](scripts/login-expiry.md), which nags the owner on Telegram three days before the earliest end.

The token is a one-year subscription token from `claude setup-token`; regenerate it in a terminal and write it straight to the file, never through chat (chat is logged). It is **not** used by `ginarr-bot.sh` or `spawn-spare.sh`: a session started with it does not register the remote-control bridge (tested 2026-10-14, no `bridgeSessionId`), so interactive sessions stay on `/login`. The token also carries **no claude.ai connectors** (Google Calendar, Gmail and the rest are absent; tested 2026-10-15), so `briefing.sh`, `watch.sh` and `think.sh`, which need them, deliberately stay on the shared credentials file and accept the refresh race for their few runs a day. Moving them off it requires calling the Google APIs directly from the script.

## Vault sync (Google Drive)

The vault at `~/vault` (`$GINARR_VAULT_ROOT` is its `Auto-Wiki/` subfolder) is synced with Google Drive (`gdrive:Vault/main-1 (GD)`) by rclone bisync from cron, every minute. Wiring, filters, guards and failure cases: [`scripts/vault-gdrive-sync.md`](scripts/vault-gdrive-sync.md).

- Needs `rclone` with the `gdrive` remote in `~/.config/rclone/rclone.conf` (own Google API client ID).
- `Auto-Wiki/logs` is excluded: the JSONL chat logs stay on the server only. They are still in the nightly archive ([`scripts/vault-backup.md`](scripts/vault-backup.md)).
- Logs: `.claude/scripts/logs/vault-gdrive-runs.log` (one line per run), `vault-gdrive-rclone.log`.

### Obsidian Sync (retired 2026-11-21)

Until 2026-11-21 the vault was synced with Obsidian's hosted service by `obsidian-headless` (`ob sync` in a loop inside the `obsidian-sync` tmux session, nannied by the watchdog). The loop script and its doc are in git history (`.claude/scripts/obsidian-sync.sh`, `docs/scripts/obsidian-sync.md`). The `ob` binary is still installed (`~/.nvm/versions/node/v22.22.0/bin/ob`, auth in `~/.config/obsidian-headless/`), but the vault is unlinked (`ob sync-unlink`). Do not link it again while bisync runs: two sync engines on one folder is what the switch avoided.

## System packages

- `libheif-examples` and `libheif-plugin-libde265` (apt): `heif-convert` turns HEIC phone photos into JPEG so a session can read them (`heif-convert -q 85 in.HEIC out.jpg`, output into the session scratchpad). The plugin is a separate package on Ubuntu; without it `heif-convert` lists no HEIC decoder and fails with `Decoder plugin generated an error`. Installed 2026-10-14; needs sudo, so the owner installs it.
- `webp` (apt, 1.5.0): `dwebp` converts WebP to PNG (`dwebp -quiet in.webp -o out.png`, output into the session scratchpad). Images the owner attaches in a session arrive as WebP even when he sent a PNG; convert before uploading to DAM. `cwebp` does the reverse. Chosen over ImageMagick for its small footprint. Installed 2026-11-14; needs sudo, so the owner installs it.
- `poppler-utils` (apt, 26.01): `pdftoppm` renders scanned PDF pages to images so a session's `Read` tool can show them (without it `Read` fails on any PDF that has no text layer), and `pdftotext` extracts the text layer from text PDFs. Used when describing Google Drive documents for DAM notes. Installed 2026-10-17; needs sudo, so the owner installs it.
- `typst` (v0.15.1, `~/.local/bin/typst`, the `aarch64-unknown-linux-musl` release binary checked against the sha256 digest GitHub publishes for the asset): generates PDFs from Typst markup without Chrome, Python or LaTeX (`typst compile doc.typ doc.pdf`, sources and output in the session scratchpad). Bundled fonts cover Latin and Cyrillic: `Libertinus Serif` for body text, `New Computer Modern` for maths, `DejaVu Sans Mono` for code; set `lang:` to the document's language for correct hyphenation. Installed 2026-10-26 without sudo; upgrade by repeating the download for a newer tag. Chosen over PaperPilot (an agent-generated Rust PDF suite, reviewed 2026-10-26), whose HTML-to-PDF path rests on a young crate with macOS-only default fonts.
- `hcloud` (Hetzner Cloud CLI, v1.70.1, `~/.local/bin/hcloud`, the `linux-arm64` release binary checked against the release `checksums.txt`): manages DNS zones and records with `hcloud zone` / `hcloud zone rrset`. Its only context, `dns`, holds a Read & Write API token for the Hetzner project that contains the owner's DNS zones, **not** the project with the servers, so a leaked token or a wrong command can at worst damage DNS. The token lives in `~/.config/hcloud/cli.toml`; the owner enters it with `! hcloud context create dns`, never in chat. Installed 2026-10-16 without sudo; upgrade by repeating the download for a newer tag.
- `google-cloud-cli` (apt, 594.0.1, Google's `packages.cloud.google.com/apt cloud-sdk main` repo, keyring `/usr/share/keyrings/cloud.google.gpg`): `gcloud` for read-only checks of the owner's Google Cloud projects (project list, billing status). One project holds the OAuth client of the rclone remote `gdrive`, which every Drive job depends on. Logged in to the owner's account with `gcloud auth login --no-launch-browser`; its credentials sit in the gcloud config directory, which the Bash hook denylist keeps out of reach. Installed 2026-11-25; needs sudo, so the owner installs it.
- `gh` (GitHub CLI, apt, 2.105.0, GitHub's `cli.github.com/packages stable main` repo, keyring `/etc/apt/keyrings/githubcli-archive-keyring.gpg`): reads the owner's private repos (`gh repo list`, `gh repo clone`) and their issues and PRs. Logged in as the owner's GitHub account with `gh auth login -h github.com -p ssh --web` (device code entered on the Mac), git protocol `ssh`; token scopes `repo`, `read:org`, `gist`, stored in plain text in the gh config directory. No SSH key was uploaded: `id_ed25519` was already on the account, and `ginarr_apt` must stay off GitHub. Installed 2026-11-25; needs sudo, so the owner installs it.
- Go toolchain (1.27.3, `~/sdk/go`, no system package): builds `apps/peerq` (`apps/peerq/build.sh`).
- Rust toolchain (rustup, 1.99.1, minimal profile, `~/.rustup` + `~/.cargo/bin`, not on `PATH` by default; installed 2026-10-22 without sudo): built the archived `apps/archive/peerq-rs`. **Keep it** for further Rust experiments. Build caches (`target/`) are disposable and large (4.5 GB for peerq-rs); `cargo clean` after an experiment. In the edit loop use `cargo build` or a release profile without LTO: with `lto=true` and one codegen unit a one-file rebuild took 34-67 s on this host, without LTO 8-18 s, debug 2.5 s.

## Host firewall and access

Keep the host closed by default: a host firewall (e.g. `ufw`) that denies incoming traffic except SSH and whatever reverse proxy you run; local services (peerq, a vault web viewer) bind to `127.0.0.1` and need no rule. Give the bot user `sudo` only through narrow rules (see [`ginarr-apt`](scripts/ginarr-apt.md)), never a blanket `NOPASSWD: ALL`. Set an SSH `ClientAliveInterval` so a dead reverse tunnel of the browser bridge does not keep its port bound.

## Bootstrap on a new machine

The repo is path-portable: every script self-locates its own `REPO_ROOT` via `$(dirname "$0")`, and `.claude/settings.json` hooks expand `$CLAUDE_PROJECT_DIR` (set by Claude Code). You can clone anywhere; nothing assumes `~/Ginarr/`, with one exception: the one-off root scripts in `.claude/scripts/aldaman/` `01-user.sh` to `04-fix-codex-paths.sh` hard-code the bot user `ginarr` and its home (`01-user.sh` bind-mounts `/home/ginarr/Ginarr`), so on a host with another user or clone path edit their `OWNER` and paths first. `05-peerq.sh` and `06-peerq-home.sh` derive the repo from their own location and the bot user from the clone's owner. See [scripts/aldaman-setup.md](scripts/aldaman-setup.md). In the per-script docs `<repo>` is a placeholder for the absolute path to your local clone — substitute it when copy-pasting cron lines into your crontab.

The full step-by-step order lives in [install.md](install.md).

## Cron lines installed by this repo

All cron entries live in the **owner's user crontab** (`crontab -e`), not in `/etc/cron.d/`. Inspect with `crontab -l`:

| When            | Script                                                                       | Purpose                                                       |
|-----------------|------------------------------------------------------------------------------|---------------------------------------------------------------|
| `* * * * *`     | `~/Ginarr/.claude/scripts/ginarr-watchdog.sh`                                | Keep the `ginarr` tmux session alive; check Telegram plugin health. |
| `15 0 * * *`    | `~/Ginarr/.claude/scripts/summarize-day.sh`                                  | Daily roll-up of `logs/<date>.jsonl` into `logs/summaries/`.  |
| `25 0 * * *`    | `~/Ginarr/.claude/scripts/ingest-and-weave.sh`                               | Weave entities from the new daily summary into `wiki/entities/`. |
| `0 9 * * 0`     | `~/Ginarr/.claude/scripts/lint-wiki-reminder.sh`                             | Weekly Telegram nudge: time to run `/lint-wiki` manually.     |
| `40 1 * * *`    | `~/Ginarr/.claude/scripts/gdrive-index.sh`                                   | Nightly Google Drive tree into `GDrive Index/` of the main vault. |
| `10 2 * * *`    | `~/Ginarr/.claude/scripts/vault-backup.sh`                                   | Nightly vault tar.gz to `gdrive:services/Obsidian/main-1/`, 90-day rotation. |
| `* * * * *`     | `~/Ginarr/.claude/scripts/vault-gdrive-sync.sh`                              | Vault sync with Google Drive (rclone bisync). |
| `45 5 * * *`    | `/usr/bin/python3 ~/Ginarr/.claude/scripts/vault-gdrive-check.py`            | Daily check of the sync and of the Drive copy. |
| `0 */6 * * *`   | `~/Ginarr/.claude/scripts/lint-indexes.sh`                                   | Sync auto-managed sections in every `index.md` across the owner's main vault and `Auto-Wiki/wiki`. |
| `*/5 * * * *`   | `~/Ginarr/.claude/scripts/spawn-spare.sh sync`                               | Record spare session ids changed by `/clear`; prune the lock. |
| `0 3,4 * * *`   | `~/Ginarr/.claude/scripts/email-digest.sh`                                   | Unread mail digest from the four IMAP mailboxes, 06:00 local. |
| `0 4,5 * * *`   | `~/Ginarr/.claude/scripts/briefing.sh`                                       | Morning briefing for today, 07:00 local (one of the two hours matches, depending on DST). |
| `30 17,18 * * *`| `~/Ginarr/.claude/scripts/briefing.sh`                                       | Evening briefing for tomorrow, 20:30 local.                   |
| `15 4,5 * * *`, `45 17,18 * * *` | `~/Ginarr/.claude/scripts/watch.sh`                    | Watch list check, 07:15 / 20:45 local, plus the thinker (`think.sh collect`, proactivity layers 2 and 3) in the same run and message; silent unless an item fired or the thinker found one. |
| `13,43 * * * *` | `~/Ginarr/.claude/scripts/watch.sh often`                                    | Half-hourly check of watch items marked `often`; exits early when there are none. |
| `0,30 * * * *`  | `~/Ginarr/.claude/scripts/nag.sh`                                            | Hourly (or half-hourly) reminder about each open task until he says it is done; weekdays unless the file sets `days:`, optionally weekly; local time checked in the script. |
| `30 3,4 * * *`  | `~/Ginarr/.claude/scripts/server-updates.sh`                                 | Daily unattended apt upgrade on all servers; Telegram report every morning, quiet days included. |
| `10 22,23 * * *` | `~/Ginarr/.claude/scripts/self-review.sh` | **Not installed yet** (waits for the owner): nightly self-review at 01:10 local, report in `proactive/self_review/`; `SELF_REVIEW_APPLY=1` in `.claude/.env` allows one guarded rule edit a night. |
| `0 * * * *`     | `~/Ginarr/.claude/scripts/pantry.sh` | Pantry: runs only at 09:00 Sunday and 20:00 daily, local. |
| `0,30 * * * *`  | `~/Ginarr/.claude/scripts/thaw-reminder.sh` | Freezer reminder, 17:00-23:30 local, until confirmed. |
| `55 3,4 * * *`, `10 15,16 * * *` | `~/Ginarr/.claude/scripts/news-digest.sh` | News digest at 06:55 and 18:10 local. |
| `20 0,6 * * *`  | `/usr/bin/python3 ~/Ginarr/.claude/scripts/budget_rename.py` | Rename orgfin budgets after its 00:01 UTC rollover; the 06:20 run is a safety net. |
| `30 0,6 * * 1`  | `/usr/bin/python3 ~/Ginarr/.claude/scripts/weekly_budget_roll.py` | Roll the weekly planned rows forward on Mondays. |

The Telegram bot's repo and any other sibling repos may add their own entries (e.g. weather, calendar digests); those are not owned by this repo. One of them, the Telegram bot's `kill-stuck-claude-p.sh`, also guards Ginarr's `claude -p` runs; see [install.md](install.md) → Cron.
