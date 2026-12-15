# `youtube-transcript` — YouTube transcripts via yt-dlp

Downloads a YouTube video's subtitles or auto-captions and converts them to plain text for reading, summarising, or fact-checking. Paces batch requests with random pauses so a long batch does not hammer the service, and stops when YouTube rate-limits.

## Source

- Skill: [`.claude/skills/youtube-transcript/SKILL.md`](../../.claude/skills/youtube-transcript/SKILL.md) — authoritative behaviour, pacing rules.
- Fetcher: `.claude/skills/youtube-transcript/scripts/yt_transcript.py` — stdlib Python wrapper around `yt-dlp`; `--help` lists flags.

## Dependencies

- **`yt-dlp`** — standalone binary in `~/.local/bin/yt-dlp` (installed from the GitHub release). Update with `~/.local/bin/yt-dlp -U`; YouTube changes break old versions regularly, so update first when fetches start failing for no obvious reason.
- **`node`** — the JS runtime yt-dlp uses to run YouTube's player script (`--js-runtimes node`); yt-dlp's own helper script for that is pulled by `--remote-components ejs:github`. Without both, yt-dlp fails with "The page needs to be reloaded".
- **Cookies** — `~/.config/ginarr/youtube_cookies.txt` (Netscape format, mode 600, directory mode 700). Override path with `YT_COOKIES`. yt-dlp writes refreshed cookies back to this file on each run.

## Why cookies

YouTube asks this server to sign in (`LOGIN_REQUIRED`) before it serves captions, so the script runs inside the owner's own signed-in session, exported as a cookies file. Playwright with the same session was tried and rejected: it sees the caption tracks, but the caption requests it can make directly are refused (empty body / HTTP 400); yt-dlp implements the player's normal caption path.

## Refreshing cookies

Cookies last weeks to a couple of months, and die immediately if the owner logs out of YouTube in that browser. To refresh:

1. In Firefox or Chrome, install **Get cookies.txt LOCALLY** (not the older "Get cookies.txt", which had a data-leak incident).
2. Use a **private window**: log in there, export, close the window. Cookies exported from the main browser are the same session the browser keeps using, so YouTube rotates them under the copy and the exported file stops working within a few requests.
3. In that window open youtube.com, click the extension, choose Netscape format, copy (youtube.com domain only), then close the window without logging out.
4. Give the text to the assistant (accepting that it lands in the chat log) or place the file directly at `~/.config/ginarr/youtube_cookies.txt`; `chmod 600` it.

## Pacing

Defaults in the script: random 30-90 s pause between videos in one run, `--sleep-requests 1` and `--sleep-subtitles 2` inside yt-dlp, max 15 videos per run unless `--force`. A sign-in request or HTTP 429 stops the batch with exit code 3; the skill retries at most once, after 10+ minutes. Full rules (batch splitting, background runs, retry policy) are in SKILL.md.

## Integration notes

- No memory-layer interaction; transcripts land in the session scratchpad unless the owner asks to save one.
- Saved videos go to the main vault under a per-author folder (channel note, one note per video with its link, transcripts in `_attachments/`); layout in SKILL.md.
- Track choice: manual subs in `--lang` (default `$YT_LANG`, else `en`) first, then the original-language auto track (`*-orig`), then other auto tracks. Videos with a YouTube AI dub carry one `*-orig` per audio track and yt-dlp's `language` field reports the dub's language (for example `en-US` on a non-English video), so with several `*-orig` tracks the one matching `--lang` wins.
