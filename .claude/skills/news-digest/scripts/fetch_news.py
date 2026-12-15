#!/usr/bin/env python3
"""Fetch news from RSS feeds and Hacker News API, output as JSON.

Usage:
  python3 scripts/fetch_news.py [--feeds FILE] [--categories KEY ...] [--max-items N]
                                [--since HOURS] [--seen-dir DIR] [--seen-days N]
                                [--no-enrich] [--list-sections]

Sections and feeds come from a JSON file (--feeds, or $NEWS_DIGEST_FEEDS);
without one the built-in DEFAULT_SECTIONS (ai, it) are used. The file maps a
section key to its settings:

  {"ai": {"title": "AI", "emoji": "🤖", "stories": 5,
          "focus": "breakthroughs, major releases, funding, policy",
          "hn": false,
          "feeds": [["OpenAI Blog", "https://openai.com/blog/rss.xml"]]}}

`hn: true` adds the Hacker News top stories to that section. Only `feeds` is
required; the other keys are hints for the summarising agent.
--categories: section keys to fetch. Default: every section in the config.
--list-sections: print the section config as JSON and exit (no network).
--since: only articles published within the last N hours (default: 20).
--seen-dir: directory of earlier digests (Markdown, searched recursively);
  any article whose link appears in a digest from the last --seen-days days
  (default: 3) is dropped, so an extra run never eats the next one's stories.
--no-enrich: skip article fetching. By default, an article whose feed text is
  shorter than 150 characters gets the opening paragraphs of its page in
  `article_text`; `text_source` says where the text came from
  (feed / article / none).

Output: JSON object with section keys, each an array of articles
  {title, link, date, summary, source, text_source[, article_text, score]}
  or {error, source}; plus `_seen_dropped` (count of articles skipped as sent)
  and `_sections` (the config of the fetched sections, without feed URLs).
Exit codes: 0 = success, 1 = all sources failed.
"""

import argparse
import calendar
import html
import json
import os
import re
import sys
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from html.parser import HTMLParser
from urllib.parse import parse_qsl, urlencode, urlsplit


UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"
SHORT_TEXT = 150
ARTICLE_CHARS = 1500
MAX_FETCHES = 40

DEFAULT_SECTIONS = {
    "ai": {
        "title": "AI",
        "emoji": "🤖",
        "stories": 5,
        "focus": "breakthroughs, major releases, partnerships, funding, policy",
        "feeds": [
            ["OpenAI Blog", "https://openai.com/blog/rss.xml"],
            ["DeepMind Blog", "https://deepmind.google/blog/rss.xml"],
            ["Google AI Blog", "https://blog.google/technology/ai/rss/"],
            ["TechCrunch AI", "https://techcrunch.com/category/artificial-intelligence/feed/"],
            ["MIT Tech Review", "https://www.technologyreview.com/feed/"],
        ],
    },
    "it": {
        "title": "IT",
        "emoji": "💻",
        "stories": 5,
        "focus": "trending stories, security incidents, product launches, industry shifts",
        "hn": True,
        "feeds": [
            ["The Verge", "https://www.theverge.com/rss/index.xml"],
            ["Ars Technica", "https://feeds.arstechnica.com/arstechnica/technology-lab"],
        ],
    },
}


def load_sections(path):
    """Return the section config: the JSON file at `path`, or the defaults."""
    if not path:
        return DEFAULT_SECTIONS
    with open(path, encoding="utf-8") as fh:
        data = json.load(fh)
    if not isinstance(data, dict) or not data:
        raise ValueError(f"{path}: expected a non-empty JSON object of sections")
    for key, sec in data.items():
        if not isinstance(sec, dict) or not isinstance(sec.get("feeds", []), list):
            raise ValueError(f"{path}: section {key!r} needs a 'feeds' list")
        for feed in sec.get("feeds", []):
            if not (isinstance(feed, list) and len(feed) == 2):
                raise ValueError(f"{path}: section {key!r}: each feed is [name, url]")
        if not sec.get("feeds") and not sec.get("hn"):
            raise ValueError(f"{path}: section {key!r} has no feeds and no hn")
    return data


def public_config(sections):
    return {k: {f: v for f, v in sec.items() if f != "feeds"} | {"sources": [n for n, _ in sec.get("feeds", [])]}
            for k, sec in sections.items()}


TRACKING_PARAMS = re.compile(r"^(utm_|fbclid$|gclid$|ref$|ref_src$|mc_)")
URL_RE = re.compile(r"https?://[^\s)\]>\"']+")


def norm_link(url):
    """Canonical form for comparing links: no scheme, www, tracking params, trailing slash."""
    try:
        parts = urlsplit(url.strip())
    except ValueError:
        return url.strip()
    host = parts.netloc.lower().removeprefix("www.")
    query = urlencode([(k, v) for k, v in parse_qsl(parts.query) if not TRACKING_PARAMS.match(k)])
    path = parts.path.rstrip("/")
    return f"{host}{path}" + (f"?{query}" if query else "")


def load_seen(seen_dir, days):
    if not seen_dir or not os.path.isdir(seen_dir):
        return set()
    cutoff = time.time() - days * 86400
    seen = set()
    for root, _dirs, files in os.walk(seen_dir):
        for name in files:
            if not name.endswith(".md"):
                continue
            path = os.path.join(root, name)
            if os.path.getmtime(path) < cutoff:
                continue
            with open(path, encoding="utf-8", errors="replace") as fh:
                for url in URL_RE.findall(fh.read()):
                    seen.add(norm_link(url.rstrip(".,;")))
    return seen


def clean_html(text):
    text = html.unescape(re.sub(r"<[^<]+?>", " ", text or ""))
    return re.sub(r"\s+", " ", text).strip()


def parse_feed(source_name, url, max_items=20, cutoff=None):
    import feedparser  # lazy: --help and --list-sections work without it

    try:
        d = feedparser.parse(url, agent=UA)
        if not d.entries and d.get("bozo"):
            return [{"error": f"HTTP {d.get('status', '?')}: {d.get('bozo_exception')}", "source": source_name}]
        items = []
        for e in d.entries[:max_items]:
            pub_time = e.get("published_parsed") or e.get("updated_parsed")
            if cutoff:
                # Undated entries cannot be placed in the window; skip them.
                if not pub_time:
                    continue
                entry_dt = datetime.fromtimestamp(calendar.timegm(pub_time), tz=timezone.utc)
                if entry_dt < cutoff:
                    continue
            items.append({
                "title": clean_html(e.get("title", "")),
                "link": e.get("link", ""),
                "date": time.strftime("%Y-%m-%d %H:%M", pub_time) if pub_time else "",
                "summary": clean_html(e.get("summary", ""))[:500],
                "source": source_name,
            })
        return items
    except Exception as ex:
        return [{"error": str(ex), "source": source_name}]


def fetch_hn_top(n=30, cutoff=None):
    try:
        req = urllib.request.Request(
            "https://hacker-news.firebaseio.com/v0/topstories.json",
            headers={"User-Agent": "curl/8.0"},
        )
        ids = json.loads(urllib.request.urlopen(req, timeout=10).read())[:n]
        items = []
        for sid in ids:
            req2 = urllib.request.Request(
                f"https://hacker-news.firebaseio.com/v0/item/{sid}.json",
                headers={"User-Agent": "curl/8.0"},
            )
            story = json.loads(urllib.request.urlopen(req2, timeout=5).read())
            if story and story.get("type") == "story":
                entry_dt = datetime.fromtimestamp(story.get("time", 0), tz=timezone.utc)
                if cutoff and entry_dt < cutoff:
                    continue
                items.append({
                    "title": story.get("title", ""),
                    "link": story.get("url", f"https://news.ycombinator.com/item?id={sid}"),
                    "date": entry_dt.strftime("%Y-%m-%d %H:%M"),
                    "score": story.get("score", 0),
                    "summary": "",
                    "source": "Hacker News",
                })
        return items
    except Exception as ex:
        return [{"error": str(ex), "source": "Hacker News"}]


class _Paragraphs(HTMLParser):
    """Collect text inside <p> tags, ignoring script/style/nav/footer/aside."""

    SKIP = {"script", "style", "nav", "footer", "aside", "noscript", "form"}

    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.skip_depth = 0
        self.in_p = 0
        self.parts = []
        self.current = []

    def handle_starttag(self, tag, attrs):
        if tag in self.SKIP:
            self.skip_depth += 1
        elif tag == "p":
            self.in_p += 1

    def handle_endtag(self, tag):
        if tag in self.SKIP and self.skip_depth:
            self.skip_depth -= 1
        elif tag == "p" and self.in_p:
            self.in_p -= 1
            text = re.sub(r"\s+", " ", "".join(self.current)).strip()
            if len(text) > 40:
                self.parts.append(text)
            self.current = []

    def handle_data(self, data):
        if self.in_p and not self.skip_depth:
            self.current.append(data)


def fetch_article(url):
    try:
        req = urllib.request.Request(url, headers={"User-Agent": UA, "Accept-Language": "en;q=0.9,*;q=0.5"})
        with urllib.request.urlopen(req, timeout=8) as resp:
            if "html" not in resp.headers.get("Content-Type", ""):
                return ""
            charset = resp.headers.get_content_charset() or "utf-8"
            page = resp.read(600_000).decode(charset, errors="replace")
        parser = _Paragraphs()
        parser.feed(page)
        return " ".join(parser.parts)[:ARTICLE_CHARS]
    except Exception:
        return ""


def mark_text_source(results):
    for a in results_iter(results):
        a["text_source"] = "feed" if len(a.get("summary", "")) >= SHORT_TEXT else "none"


def enrich(results):
    todo = [a for a in results_iter(results) if a["text_source"] == "none"][:MAX_FETCHES]
    with ThreadPoolExecutor(max_workers=8) as pool:
        texts = list(pool.map(lambda a: fetch_article(a["link"]), todo))
    for article, text in zip(todo, texts):
        if len(text) >= SHORT_TEXT:
            article["article_text"] = text
            article["text_source"] = "article"


def results_iter(results):
    for items in results.values():
        for a in items:
            if "error" not in a:
                yield a


def main():
    parser = argparse.ArgumentParser(description="Fetch news from RSS and HN")
    parser.add_argument("--feeds", default=os.environ.get("NEWS_DIGEST_FEEDS"),
                        help="JSON file with sections and feeds (default: $NEWS_DIGEST_FEEDS or built-in)")
    parser.add_argument("--categories", nargs="+",
                        help="Section keys to fetch (default: all in the config)")
    parser.add_argument("--list-sections", action="store_true",
                        help="Print the section config as JSON and exit")
    parser.add_argument("--max-items", type=int, default=15,
                        help="Max items per feed (default: 15)")
    parser.add_argument("--since", type=int, default=20,
                        help="Only include articles from the last N hours (default: 20)")
    parser.add_argument("--seen-dir", help="Directory of earlier digests to dedupe against")
    parser.add_argument("--seen-days", type=int, default=3,
                        help="How many days of earlier digests count as sent (default: 3)")
    parser.add_argument("--no-enrich", action="store_true",
                        help="Do not fetch article pages for short feed entries")
    args = parser.parse_args()
    try:
        sections = load_sections(args.feeds)
    except (OSError, ValueError) as ex:
        parser.error(f"bad feeds config: {ex}")
    cats = args.categories or list(sections)
    unknown = [c for c in cats if c not in sections]
    if unknown:
        parser.error(f"unknown section(s) {unknown}; known: {sorted(sections)}")
    if args.list_sections:
        print(json.dumps({k: sections[k] for k in cats}, ensure_ascii=False, indent=2))
        return 0

    cutoff = datetime.now(timezone.utc) - timedelta(hours=args.since)
    seen = load_seen(args.seen_dir, args.seen_days)
    results = {}
    taken = set()
    dropped = 0
    sources = errors = 0

    for cat in cats:
        sec = sections[cat]
        raw = []
        if sec.get("hn"):
            raw.extend(fetch_hn_top(20, cutoff=cutoff))
        for source_name, url in sec.get("feeds", []):
            raw.extend(parse_feed(source_name, url, args.max_items, cutoff=cutoff))
        items = []
        for a in raw:
            if "error" in a:
                items.append(a)
                continue
            key = norm_link(a["link"])
            if key in seen:
                dropped += 1
                continue
            if key in taken:
                continue
            taken.add(key)
            items.append(a)
        results[cat] = items
        sources += len(sec.get("feeds", [])) + (1 if sec.get("hn") else 0)
        errors += sum(1 for a in items if "error" in a)

    mark_text_source(results)
    if not args.no_enrich:
        enrich(results)

    results["_seen_dropped"] = dropped
    results["_sections"] = public_config({k: sections[k] for k in cats})
    print(json.dumps(results, ensure_ascii=False, indent=2))
    return 1 if sources and errors == sources else 0


if __name__ == "__main__":
    sys.exit(main())
