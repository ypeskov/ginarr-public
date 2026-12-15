---
name: "ginarr-browser-remote"
description: "Start, stop or check the browser bridge for Ginarr on the owner's Mac. Use on \"raise the browser for Ginarr\", \"give Ginarr a browser\", \"close Ginarr's browser\", \"check the bridge\", \"ginarr browser start/stop/status\"."
---

# ginarr-browser-remote

Chat-side wrapper around the owner's local `ginarr-browser` script. Ginarr is the
owner's assistant (Claude Code on a Linux VM, `ginarr@vm.example.com`). It drives a
dedicated Chrome on the owner's Mac over CDP through a reverse SSH tunnel:

```
Mac: Chrome (profile ~/chrome-ginarr, 127.0.0.1:9222)
       ^ CDP
     ssh -R 9222:127.0.0.1:9222  ==tunnel==>  VM: 127.0.0.1:9222 <- MCP <- Ginarr
```

This skill only raises and lowers the bridge. It never drives that browser itself;
the browsing is done by Ginarr from the VM.

## How to run it

The script lives on the Mac, not in this session's workspace:

```
~/.claude/skills/ginarr-browser/scripts/ginarr-browser start|stop|status
```

Run it on the Mac through the `Control your Mac` osascript tool
(`mcp__claude-device__lcl-Control_your_Mac-osascript`; load it with ToolSearch
`select:mcp__claude-device__lcl-Control_your_Mac-osascript` if it is deferred).
Do not use the session's own Bash: that is a cloud machine, not the Mac.

AppleScript to send, with `<cmd>` replaced by `start`, `stop` or `status`:

```
do shell script "$HOME/.claude/skills/ginarr-browser/scripts/ginarr-browser <cmd> 2>&1; echo \"exit=$?\""
```

Notes:

- The trailing `echo exit=$?` keeps a non-zero exit from turning into an AppleScript
  error, so the script's own output is always returned. Read the exit code from it.
- The output comes back with line breaks collapsed (for example
  `chrome: downtunnel: downend-to-end: FAIL`). Split it on the `chrome:`, `tunnel:`,
  `end-to-end:` markers when reading.
- `start` can take up to about 30 seconds (Chrome boot plus tunnel check). One call,
  no retries while it runs.
- Map the request: "raise / open / give" -> `start`; "close / lower / turn off"
  -> `stop`; "check / status" -> `status`.

## Reporting

Reply in the owner's language, one or two short lines with what the script printed.

- After a successful `start` (`end-to-end: OK`), end with:
  "Bridge is up; tell Ginarr it can start working."
- After the task the bridge was raised for is done, suggest `stop`.
- The very first time the bridge is raised on an empty profile, remind once: whoever
  controls port 9222 controls every session logged in to that profile, so log in there
  only to sites Ginarr actually needs; main bank and mail stay in the normal Chrome.

## If the Mac cannot be reached

If the osascript tool is missing, errors on connection, or does not answer: say the
Mac is probably asleep or the Claude desktop app is closed, and ask the owner to wake
it and open the app. Do not try another route to the Mac or the VM.

## Failure handling

- `SSH ... failed`: key auth or network. Report it. Do not generate, copy, install or
  edit SSH keys or SSH config without asking.
- `port 9222 already serves CDP from another process`: another Chrome was started with
  a debug port. Show the output of `lsof -nP -iTCP:9222 -sTCP:LISTEN` (same osascript
  route) and ask before killing anything.
- `tunnel failed`: port 9222 is busy on the VM, usually a stale tunnel. Suggest
  `ssh ginarr@vm.example.com 'ss -ltnp | grep 9222'` and ask before killing.
- `end-to-end: FAIL` while chrome and tunnel are both up: run `stop`, then `start`
  once. If it still fails, report and stop there.
- `status` showing `chrome: down`, `tunnel: down`, `end-to-end: FAIL` with exit 1 is
  simply "bridge is down", not an error.

## Rules

- Only the script's three subcommands. Never `killall Chrome`, never point anything at
  the default Chrome profile; the owner's main browser must survive every command.
- The debug port stays on 127.0.0.1. No `--remote-debugging-address=0.0.0.0`, no
  router or firewall changes.
- No launchd agent, no autostart. The bridge is up only while the owner wants it.
- Do not edit the script or the local skill on the Mac unless the owner asks.
- The bridge is for pages that need the owner's own signed-in session or an
  interactive browser, while the owner is present. Captchas and other human checks,
  3-D Secure confirmations and the final "pay" click are the owner's; Ginarr never
  tries to get past a human check. The bridge does not change that.