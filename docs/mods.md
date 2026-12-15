# Claude Code mods

Findings on Claude Code mods (TypeScript plugins that add UI and hooks, shipped in 2.1.287) for Ginarr. Nothing in this repo uses a mod today.

## Goal

A button in the Remote Control client (claude.ai desktop and mobile apps) that starts a spare session, in addition to the `/ginarr-new` slash command.

## What the API promises (2.1.300 type contract)

- A mod draws through `ui.render` hooks into surfaces `terminal`, `desktop`, `mobile`, `vscode`. The terminal draws locally; the others "ask over the wire". A remote client joining the session raises `session.attach` with its surface name; `$.session.surfaces()` lists the attached surfaces.
- `mobile` has `Box`, `Text`, `Button`, `Svg`, `Link`, `Markdown`, no `Input` or `Select` yet, and reports `isFullscreen: false`, so it docks no side pane; a band above the prompt (`AbovePrompt`) is the realistic place for a button.
- The contract warns: "A name here is no promise that its host draws." There is no separate surface for claude.ai in a browser.
- The type contract and long-form reference are written by the bundled `plugin-authoring` skill on load (`types/claude-code.d.ts`, `reference.md` in its bundled-skills folder); the public docs page returned 404 at the time.

## What was observed (2026-10-15, 2.1.300)

A probe mod in the main `ginarr` session logged `session.start` surfaces, every `session.attach` / `session.detach`, the first `AbovePrompt` render per surface, and drew an `AbovePrompt` band with a ping button.

- The terminal drew the band; `surfaces()` was `["terminal"]`.
- The desktop and mobile apps, connected over Remote Control and fully restarted after the mod loaded, never attached: no `session.attach`, no render request. No band appeared in either app.
- The hot-reload consent question ("Enable hot reloading for this session?") did reach the desktop app over Remote Control.

**Conclusion:** Remote Control clients do not draw mods as of 2.1.300. The `desktop` surface appears to belong to Claude Code running locally inside the desktop app's Code tab, not to a remote server session. `/ginarr-new` remains the way to start a spare from the app. The probe was removed.

## Re-checking after an upgrade

Rebuild the probe from the description above (dev mods live under `~/.claude/dev-mods/<session-id>/<name>/`, hot-reloaded after the owner's consent), reconnect the apps, and look for a `session.attach` line with a non-terminal surface. Delete the probe afterwards.
