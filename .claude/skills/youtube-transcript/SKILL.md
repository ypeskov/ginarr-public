---
name: youtube-transcript
description: >
  Download the transcript (subtitles or auto-captions) of one or more YouTube
  videos as plain text, so a video can be read, summarised, fact-checked or
  quoted without the owner pasting it by hand. Use whenever the user shares a
  youtube.com / youtu.be link and asks what it says, to analyse, summarise,
  critique or check it, or says "download the transcript", "pull the subtitles",
  "transcribe the video", "what is this video about", "get the transcript". Paces batch
  requests with random pauses so a long batch does not hammer the service.
compatibility: >
  Requires yt-dlp in ~/.local/bin (or on PATH), node (JS runtime yt-dlp
  uses for YouTube's player script), python3, and the owner's exported YouTube
  cookies at ~/.config/ginarr/youtube_cookies.txt.
allowed-tools: Bash(.claude/skills/youtube-transcript/scripts/yt_transcript.py *) Read
---

# youtube-transcript

Fetches YouTube transcripts through `yt-dlp` with the owner's cookies and turns the captions into plain text. YouTube serves captions to this server only within a signed-in session, so the script uses the owner's own session exported as a cookies file; `node` is the JS runtime yt-dlp needs to run YouTube's player script.

## Run

```bash
.claude/skills/youtube-transcript/scripts/yt_transcript.py --out <scratchpad>/yt <url-or-id> [<url-or-id> ...]
```

- `--out` — always pass the session scratchpad; output is `<id>.txt` there.
- `--lang` (default `$YT_LANG`, else `en`) — preferred languages, comma-separated. The original-language auto track (`<lang>-orig`) is always fetched too, so a default run needs no flag for videos in other languages. Add a language only when the owner wants a translation or official subs in it — each extra language is one more request to YouTube.
- `--timestamps` — one `[mm:ss] text` line per caption instead of paragraphs; use when the owner wants to cite a moment.
- `--pause 30-90` (default) — random pause between videos, seconds.

Stdout: one JSON line per video (`status`: `ok` / `no_subtitles` / `error` / `blocked` / `skipped` / `bad_input`, plus `title`, `channel`, `duration`, `track`, `path`, `chars`). Track priority: manual subs in `--lang` → the original-language auto track (`*-orig`) → other auto captions (`auto-translated` marks a machine translation). Videos with a YouTube AI dub carry one `*-orig` per audio track and report the dub's language as the video language, so the script then picks the `*-orig` matching `--lang` and says so in the label; for a dubbed video in a language other than the default, pass its real language in `--lang`.

Then `Read` the `.txt` file. Each file starts with a header (title, channel, upload date, duration, URL, track used).

## Pacing — be polite to the service

- **Several videos → one call.** Pass them all to one run; the script sleeps 30-90 s (random) between videos. Do not loop over single-video calls.
- **More than ~5 videos** → run the script with `run_in_background` (a batch outlives the Bash timeout) and wait for the completion notice.
- **Cap: 15 videos per run** (the script refuses more without `--force`). For a longer list, split it and leave **at least 10 minutes** between batches. Don't pass `--force` unless the owner explicitly asks.
- **Listing a channel or playlist is load too.** `yt-dlp --flat-playlist` on a 200+ video channel makes several requests in a row; wait at least 10 minutes before starting the transcript batch (a batch started right after a listing has run into YouTube's rate limit).
- **Separate one-off requests in the same session** — keep at least a minute between runs rather than firing them back to back.
- Never lower `--pause` below the default for a real batch. Short pauses are only for a 1-2 video test.

## When YouTube says stop

Exit code `3` / `status: blocked` means YouTube asked for a sign-in or rate-limited the session (HTTP 429). The script stops the batch and marks the rest `skipped`. Then:

1. Do **not** retry in a loop. One retry at most, after 10+ minutes.
2. If it is still refused, the session has likely expired or been invalidated (the owner logged out of YouTube in that browser, or it was exported from his main browser, which keeps rotating the same session). Tell the owner and leave it to him whether to export a fresh session; steps are in `docs/skills/youtube-transcript.md`.

`status: no_subtitles` — the video has no captions at all (music without lyrics, very fresh upload, captions disabled). Say so; don't try to work around it.

## Saving a video into the vault

When the owner wants a video kept (not every fetch), write it to the main vault under a per-author folder he names: a `<Author> - channel.md` note linking the channel, one note per video with its own YouTube link, upload date, verdict and "What applies to me" / "Disputed or outdated" sections, and the transcript `<id>.txt` in that folder's `_attachments/`. Own fact-checks go in a separate section, never mixed with the author's claims.

## Don't

- Don't print or quote the cookies file. It is a live session for the owner's Google account.
- Don't commit transcripts or cookies to the repo; transcripts go to the scratchpad unless the owner asks to save one into the vault.
- Don't treat auto-captions as verbatim: names, numbers and terms are often misheard. Flag doubtful spots instead of silently "fixing" them.
