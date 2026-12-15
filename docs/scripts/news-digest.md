# `news-digest.sh` — cron launcher for the `news-digest` skill

Runs the [`news-digest`](../skills/news-digest.md) skill headless, sends its message to the owner on Telegram,
and archives what was sent.

## Source

- Script: [`.claude/scripts/news-digest.sh`](../../.claude/scripts/news-digest.sh).
- Cron lines: `55 3,4 * * * <repo>/.claude/scripts/news-digest.sh` and `10 15,16 * * * <repo>/.claude/scripts/news-digest.sh`.

## Schedule

The cron fires at 03:55, 04:55, 15:10 and 16:10 UTC; the script checks local time in `OWNER_TZ` and proceeds
only at 06:55 (`morning`) and 18:10 (`evening`), so DST changes need no crontab edit (the hours above suit a zone
at UTC+2/+3; shift them for another zone). The morning run lands just before the 07:00 briefing.

Manual run with an explicit slot skips the time check: `news-digest.sh evening`. `news-digest.sh <slot>
--send-only` resends the existing message without the agent (and archives it again under a `-N` suffix).

## What it does

1. Sets `HOME`, `PATH`, `GINARR_VAULT_ROOT`, loads `.claude/.env` (`OWNER_CHAT_ID`, `OWNER_TZ`,
   `NEWS_DIGEST_FEEDS`, `NEWS_DIGEST_LANG`), and **unsets `TELEGRAM_STATE_DIR`** (same reason as
   [`briefing.sh`](briefing.md): an inherited state dir starts a second poller and knocks the main session's
   plugin offline).
2. Picks the slot (or takes it from `$1`).
3. Runs `fetch_news.py` once into `~/.cache/ginarr-news-digest/news-input.json` and exports it as
   `$NEWS_DIGEST_INPUT`, so every model variant works from the same input and none sees another's stories as
   already sent. If the fetch fails, each agent fetches on its own.
4. For every entry in `MODELS`, deletes the old message and starts `claude -p "/news-digest <slot> --cron"
   --model <id>` in the background with `Bash`, `Read` and `Write` allowed. Each agent saves its message to
   `~/.cache/ginarr-news-digest/last_message-<name>.txt` (`$NEWS_DIGEST_MSG`) and reads earlier digests from
   `$NEWS_DIGEST_ARCHIVE`. With several models, starts are 20 s apart because the runs share one credentials
   file. The script waits for all of them.
5. Sends each message through [`tg_send.py`](tg_send.md) to the owner's DM, in `MODELS` order, with a
   `🧪 <model>` line on top when there is more than one model. An empty or missing file sends nothing.
6. After a successful send only, copies that message to
   `$GINARR_VAULT_ROOT/logs/digests/YYYY/MM/YYYY-MM-DD-<slot>[-<name>].md`. The next run dedupes against these
   files, so an unsent digest's stories stay eligible.

## Model

The digest runs on Haiku (`MODELS` array at the top of the script): summarising a few dozen feed entries does
not need a large model, and a side-by-side comparison of three models found the small one good enough. With one
entry the digest goes out unlabeled and archives without a model suffix; adding entries brings back the labeled
multi-model comparison.

Auth: shared `/login` credentials, like the other cron agents (see [configuration.md](../configuration.md)).

Log: `.claude/scripts/logs/news-digest.log`, with the agent's output and the Telegram `message_id` of every part.
