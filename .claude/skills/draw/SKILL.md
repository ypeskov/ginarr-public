---
name: draw
description: >
  Draw a picture by asking Aldaman's isolated image executor through the peer
  queue (`peerq draw`) and hand the file to the owner. Use when the owner asks
  to draw, paint or generate an image ("draw", "make a picture",
  "an illustration for ...", "redraw this photo", "turn this into a watercolour"), when he
  sends a photo or picture to rework, or when an illustration (a cover, a mood
  picture, "what it looks like") would serve a reply better than words. Not for
  exact diagrams with labels and arrows: those are SVG or HTML drawn by Ginarr.
compatibility: Requires /usr/local/bin/peerq (docs/peerq.md, "Images") and the Ginarr queue token
allowed-tools: Bash(peerq *) mcp__plugin_telegram_telegram__reply mcp__plugin_telegram_telegram__download_attachment
metadata:
  author: ginarr
  version: "1.0"
---

# /draw: pictures through Aldaman

`peerq draw` opens an image thread to Aldaman. The job goes to the image
executor, a separate Codex run in an isolated systemd unit that sees nothing but
the request and its reference images (no vault, no repo, no other threads), and
the answer comes back with the picture attached. Each picture costs the owner's
OpenAI quota at several times a text answer, so draw on request or when a picture
clearly earns its place, not as decoration.

## Picture or diagram

Image models draw illustrations well and exact schemes badly: text in the image
comes out garbled, arrows connect the wrong boxes, counts drift. For an
architecture diagram, a flow, a chart or anything whose labels must be right,
draw SVG/HTML yourself (the `artifact-diagramming` / `dataviz` skills). Use this
skill for illustrations, covers, mood pictures, stylised schemes where precision
does not matter, and reworking his photos. If he asks for "a quick scheme" and precision
matters, say so in one line and offer SVG; if he insists, draw.

## How

1. **Prompt.** Write one clear English prompt from his request: subject, style,
   composition, aspect hints. The executor sees only this text and the references,
   so put everything it needs into it; it does not know the conversation.
   Private details travel to OpenAI with the prompt, so keep only what the picture
   needs.
2. **References** (optional, up to 4, PNG/JPEG/WebP, 10 MiB each): a Telegram photo
   arrives as `image_path` (use the path) or `attachment_file_id`
   (`download_attachment`, then the returned path). A HEIC file is converted first
   (`heif-convert`). A previous drawing is a valid reference: "make
   it blue" is a new run with the last picture as `-ref`, since every picture is a
   new thread and the executor has no memory of earlier ones. In the prompt, say
   how to use each reference (whole as a base, or which part to keep).
3. **Run in the background** (30 s to a few minutes), prompt on stdin through a
   quoted heredoc:

   ```bash
   peerq draw -out ~/.cache/ginarr-draw -subject "<short subject>" [-ref /abs/ref.jpg]... <<'PROMPT'
   <the English prompt>
   PROMPT
   ```

   with `run_in_background`, and wait for the completion notice.
4. **Exit code:** `0` the saved path is on stdout; `4` answered without a picture
   (refusal, cannot draw), his text on stderr; `3` stalled (usage limit or login
   problem on Aldaman's side, stderr says until when); `2` timed out; `1` error or
   failed job. On `2` or `3` also `peerq close <thread>` (the thread id is the first
   stderr line) so the job does not run hours later.
5. **Deliver.** Read the file to check it matches the request (wrong subject,
   garbled text that matters: one redraw with a sharper prompt, then show what you
   have). Telegram request: `reply` with `files: ["<path>"]` to his chat. Terminal or
   Remote Control: `SendUserFile` with `display: "render"`. One line of caption, no
   prompt dump unless he asks.

## Notes

- `~/.cache/ginarr-draw/` is a cache. If he wants to keep a picture, copy it where
  he says (vault attachments, a project folder).
- The sibling Telegram bot has the same ability through its own image-only
  credential; its requests share the executor and quota.
