---
name: ginarr-browser
description: Start, stop, or check the browser bridge that lets Ginarr (the assistant on the Linux VM) drive a dedicated Chrome on this Mac over CDP through a reverse SSH tunnel. Use when the owner says "raise the browser for Ginarr", "open the bridge", "give Ginarr a browser", "close Ginarr's browser", "check the bridge", "ginarr browser start/stop/status", or when Ginarr reports it cannot reach localhost:9222.
---

# ginarr-browser

Mac side of a remote browser bridge. Ginarr runs Claude Code on a VM
(`ginarr@vm.example.com`) and talks to Chrome through an MCP server that
connects to `127.0.0.1:9222` on the VM. That port is the far end of a reverse
SSH tunnel opened from this Mac, leading to a dedicated Chrome instance here.

```
Mac: Chrome (profile ~/chrome-ginarr, 127.0.0.1:9222)
       ^ CDP
     ssh -R 9222:127.0.0.1:9222  ==tunnel==>  VM: 127.0.0.1:9222 <- MCP <- Ginarr
```

This skill only raises and lowers the bridge. It never drives the browser
itself; the actual browsing is done by Ginarr from the VM.

## Commands

All work goes through the bundled script:

```
~/.claude/skills/ginarr-browser/scripts/ginarr-browser start   # Chrome + tunnel, then end-to-end check
~/.claude/skills/ginarr-browser/scripts/ginarr-browser status  # is everything up, does the VM see Chrome
~/.claude/skills/ginarr-browser/scripts/ginarr-browser stop    # tunnel and dedicated Chrome down
```

Run the matching subcommand and report its output in one or two lines. On
`start`, end with: "Bridge is up; tell Ginarr it can start working."

Overrides via env: `GINARR_VM_HOST` (the VM's `user@host`; the script's default is the placeholder `ginarr@vm.example.com`, so set it),
`GINARR_CDP_PORT` (default `9222`).

## First run

1. Check SSH key auth: `ssh -o BatchMode=yes ginarr@vm.example.com true`.
   If it fails, stop and tell the owner. Do not generate, copy or install
   SSH keys on your own.
2. Make sure the script is executable (`chmod +x` it if needed).
3. `start`, then `status`. The first Chrome window opens on an empty profile;
   that is expected.

## Failure handling

- `SSH ... failed`: key auth or network. Report; do not edit SSH config or
  keys without asking.
- `port 9222 already serves CDP from another process`: some other Chrome was
  started with a debug port. Show `lsof -nP -iTCP:9222 -sTCP:LISTEN`, ask
  before killing anything.
- `tunnel failed`: port 9222 is taken on the VM (a stale tunnel). Suggest
  `ssh ginarr@vm.example.com 'ss -ltnp | grep 9222'`; ask before killing.
- `end-to-end: FAIL` with both sides up: tunnel is alive but the VM cannot
  reach it. Run `stop`, then `start` once; if it still fails, report.

## Rules

- Only the profile `~/chrome-ginarr`. Never point the script at the default
  Chrome profile and never `killall Chrome`; the owner's main browser must
  survive every command.
- The debug port stays on 127.0.0.1. No `--remote-debugging-address=0.0.0.0`,
  no router or firewall changes.
- No launchd agent, no autostart. The bridge is up only while the owner wants
  it; after a task, suggest `stop`.
- Whoever controls port 9222 controls every session logged in to this
  profile. Remind the owner once, on first run: log in there only to sites
  Ginarr actually needs; keep the main bank and mail in the normal Chrome.
- The bridge is for pages that need the owner's own signed-in session or an
  interactive browser, while the owner is present. Captchas and other human
  checks, 3-D Secure confirmations and the final "pay" click are the owner's;
  Ginarr never tries to get past a human check. The bridge does not change that.
