# `/news-digest` — news digest

Collects stories from RSS feeds and Hacker News and produces a digest in the owner's language, one block per
configured section (by default AI and IT). Delivered to the owner's Telegram DM twice a day, or on demand in the
terminal / chat.

## Source

- Skill: [`.claude/skills/news-digest/SKILL.md`](../../.claude/skills/news-digest/SKILL.md) — authoritative behaviour.
- Fetcher: [`.claude/skills/news-digest/scripts/fetch_news.py`](../../.claude/skills/news-digest/scripts/fetch_news.py)
  — section config, RSS + HN ingest, dedupe against the archive, article fetch for short entries.
- Cron launcher: [`news-digest.sh`](../scripts/news-digest.md); sender: [`tg_send.py`](../scripts/tg_send.md).

## Sections and feeds

Built-in defaults:

| Section | Sources |
|---|---|
| `ai` — AI | OpenAI, DeepMind, Google AI, TechCrunch AI, MIT Technology Review |
| `it` — IT | Hacker News top 20, The Verge, Ars Technica |

To change them, set `NEWS_DIGEST_FEEDS` to a JSON file that maps a section key to `title`, `emoji`, `stories`
(how many to pick, default 5), `focus` (what matters in this section, read by the agent), `hn` (add Hacker News
top stories) and `feeds` (a list of `[name, url]` pairs). Example adding a local-news section:

```json
{
  "ai": {"title": "AI", "emoji": "🤖", "stories": 5,
         "focus": "breakthroughs, major releases, funding, policy",
         "feeds": [["OpenAI Blog", "https://openai.com/blog/rss.xml"]]},
  "local": {"title": "Local", "emoji": "🏙", "stories": 3,
            "focus": "what affects someone living here: prices, taxes, laws, transport; no crime blotter",
            "feeds": [["City News", "https://news.example.com/rss"]]}
}
```

`fetch_news.py --list-sections` prints the active config without network access. A feed that blocks scripts
(an HTTP error or a page that needs a sign-in) is simply reported: the digest names every failed source in its last line.

## Behaviour

- **Dedupe by link, against what was delivered.** `fetch_news.py --seen-dir` drops any article whose link appears
  in a digest archived in the last 3 days. The archive holds only digests that reached Telegram, so a manual or
  failed run does not eat the next run's stories. The agent also reads every archive file from the last 24 hours
  to catch the same story under a different link.
- **No summaries from headlines.** Entries with fewer than 150 characters of feed text get the opening paragraphs
  of the article page (`text_source: article`). When neither exists (`none`), the story is dropped or reduced to
  one line marked as headline-only.
- **Language.** `NEWS_DIGEST_LANG` (default English) sets the digest language; headings and summaries follow it.

## Usage

- `/news-digest` — every configured section; name section keys to narrow it (`ai`). `morning` / `evening` sets
  the header slot (default from the owner's clock, `OWNER_TZ`, before 13:00 is morning). `--cron` saves the
  message to `$NEWS_DIGEST_MSG` for the wrapper instead of delivering it.

## Archive

`$GINARR_VAULT_ROOT/logs/digests/YYYY/MM/YYYY-MM-DD-<morning|evening>[-<model>].md`, the exact text that was sent
(a second run in the same slot gets `-2`, `-3`; the model suffix appears only when the digest runs on several
models, see [news-digest.sh](../scripts/news-digest.md) → Model). Written by the wrapper after a successful send;
interactive runs do not write there. Searchable with `grep` like the rest of `logs/`.

## Dependencies

- `python3`, `feedparser`.
- Telegram MCP plugin only for interactive delivery from chat; the cron run sends through the Bot API.
