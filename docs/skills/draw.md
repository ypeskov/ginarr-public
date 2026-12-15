# draw

Pictures on request through the peer queue: `peerq draw` opens an image thread to Aldaman, the isolated image executor draws it (docs [peerq.md](../peerq.md), "Images"; plan [roadmap/peerq-images.md](../roadmap/peerq-images.md)), and the skill hands the file to the owner on Telegram (`reply` with `files`) or in the terminal (`SendUserFile`).

- **Trigger:** "draw", "make a picture", a photo to rework, or an illustration that serves a reply. Not exact diagrams: those stay SVG/HTML drawn by Ginarr, since image models garble labels and arrows.
- **References:** up to 4 images per request (`-ref`), from Telegram photos or a previous drawing; every picture is a new thread, the executor has no memory.
- **Output:** `~/.cache/ginarr-draw/`, a cache; kept pictures are copied elsewhere on request.
- **Exit codes:** 0 saved, 4 text without a picture, 3 stalled, 2 timed out, 1 error; on 2/3 the thread is closed.
- **Cost:** each picture uses the owner's OpenAI quota at several times a text answer.

Authoritative: [`.claude/skills/draw/SKILL.md`](../../.claude/skills/draw/SKILL.md).
