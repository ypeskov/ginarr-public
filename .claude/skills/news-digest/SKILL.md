---
name: news-digest
description: >
  Collect news from RSS feeds and Hacker News and summarize the top stories per
  section (by default AI and IT; sections and feeds are configurable). Send the
  digest to Telegram or display it in the terminal. Use when the user asks about
  news, a digest, headlines, what's happening, "what's new in AI / tech", or
  invokes `/news-digest`. Runs from cron via `news-digest.sh` twice a day.
compatibility: Requires python3, feedparser
allowed-tools: Bash(python3 *) Read mcp__plugin_telegram_telegram__reply
metadata:
  author: ginarr
  version: "4.0"
---

# /news-digest — News Digest

Fetches news, picks the stories worth the owner's time, and summarizes them in
the owner's language (`$NEWS_DIGEST_LANG`, default English).

## Arguments

- No arguments: every configured section.
- Section keys to narrow it: `ai`, `it`, or any key of a custom config.
  Combinable: `ai it`.
- `morning` / `evening`: the slot, used in the header. Without it, take it from
  the owner's clock (`$OWNER_TZ`; before 13:00 is morning).
- `--cron`: headless run from `news-digest.sh` (see step 5).

## Sections and feeds

The sections live in the fetcher: built-in defaults are `ai` (AI labs and AI
news feeds) and `it` (Hacker News top stories plus tech news feeds). To change
them, point `$NEWS_DIGEST_FEEDS` at a JSON file (format in the docstring of
`scripts/fetch_news.py`); each section carries a `title`, an `emoji`, a story
count `stories` and a `focus` line. `python3 scripts/fetch_news.py
--list-sections` prints the active config without touching the network, and
every fetch result carries the same config under `_sections`.

## Paths

- `$NEWS_DIGEST_ARCHIVE`: earlier digests, one Markdown file per sent message
  (`YYYY/MM/YYYY-MM-DD-<slot>.md`). Default when unset:
  `$GINARR_VAULT_ROOT/logs/digests`.
- `$NEWS_DIGEST_MSG`: where the cron run saves the message. Default when unset:
  `~/.cache/ginarr-news-digest/last_message.txt`.

## Instructions

### 1. Fetch news

If `$NEWS_DIGEST_INPUT` is set and the file exists, read it instead of running
the fetcher: the cron wrapper fetched once so that every model variant works
from the same input. Otherwise:

```bash
python3 scripts/fetch_news.py [--categories <keys>] --seen-dir "$NEWS_DIGEST_ARCHIVE"
```

The script already drops any article whose link appeared in a digest from the
last 3 days, and for entries whose feed text is short it fetches the article
page into `article_text`. Each article carries `text_source`: `feed`,
`article`, or `none`. Entries with `error` are failed sources.

Then read every archive file modified in the last 24 hours (`find -mtime -1`)
to see which stories went out recently under a different link.

### 2. Pick and summarize

- **`stories` per section** from `_sections` (5 when unset). Fewer is fine when
  the day is thin; never pad with filler.
- Pick by the section's `focus` line (for the defaults: AI = breakthroughs,
  major releases, partnerships, funding, policy; IT = trending stories,
  security incidents, product launches, industry shifts).
- **Skip repeats**: a story already covered in the recent archive files counts
  as sent even under a new link, unless there is a real development; then say
  what changed.
- **Merge** the same story from several feeds, keep the best link.
- **Summary**: 2-3 sentences in the owner's language, built only from
  `summary` / `article_text`. When `text_source` is `none`, either drop the
  story or give one line that says only what the headline says, marked
  `(headline only)` in the digest language. Never invent details a headline
  does not carry.

### 3. Format

Plain text (no MarkdownV2, no escaping). The sender splits long messages
itself. Headings and the date are in the digest language; one block per
section, in config order:

```
📰 DIGEST | 15 October, morning

━━━━━━━━━━━━━━━━━━

🤖 AI

1. [headline]
   [2-3 sentences]
   🔗 [url]

━━━━━━━━━━━━━━━━━━

💻 IT
[same]
```

Keep a blank line between stories: the sender splits only at blank lines. If a
source failed, add one last line `Did not respond: <sources>.`

### 4. Deliver (interactive)

- From Telegram (`<channel source="telegram"`): send via
  `mcp__plugin_telegram_telegram__reply` to that `chat_id`.
- In the terminal: print it.
- Interactive runs do not write to the archive.

### 5. Cron (`--cron`)

Save the finished message and nothing else:

```bash
mkdir -p "$(dirname "$NEWS_DIGEST_MSG")"
cat > "$NEWS_DIGEST_MSG" <<'EOF'
<message>
EOF
```

Do not add a model name or label: the wrapper does that when several models
run. Do not send anything to Telegram and do not load the Telegram plugin; the
wrapper sends the file to the owner's DM and archives it after a successful
send. If every news source failed, write nothing.
