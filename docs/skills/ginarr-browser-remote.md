# `ginarr-browser-remote` — browser bridge to the owner's Mac

Lets Ginarr (Claude Code on the VM) work in a dedicated Chrome profile on the owner's MacBook while he is present: pages that need sessions the owner logged in to by hand, or an interactive browser. Built for registrations, forms and shopping that the owner asked for, up to the point where a human is required. Captchas and other human checks, 3-D Secure confirmations and the final "pay" click stay with the owner.

## How it fits together

```
Mac: Chrome (profile ~/chrome-ginarr, 127.0.0.1:9222)
       ^ CDP
     ssh -R 9222:127.0.0.1:9222  ==tunnel==>  VM: 127.0.0.1:9222 <- chrome MCP <- Ginarr
```

Three pieces:

1. **Mac script** — [`skills/ginarr-browser/scripts/ginarr-browser`](../../skills/ginarr-browser/scripts/ginarr-browser) (`start | stop | status`, zsh). Starts a dedicated Chrome on a separate profile `~/chrome-ginarr` with `--remote-debugging-port=9222` (Chrome 136+ refuses that port on the default profile), opens the reverse SSH tunnel to the VM (`$GINARR_VM_HOST`, e.g. `ginarr@vm.example.com`), keeps PIDs in `~/chrome-ginarr/.pids`, and checks end to end by curling `127.0.0.1:9222/json/version` from the VM. Installed by hand on the Mac under `~/.claude/skills/ginarr-browser/`, together with its [`SKILL.md`](../../skills/ginarr-browser/SKILL.md). Not an account skill: it is never uploaded to claude.ai.
2. **Account skill** — [`skills/ginarr-browser-remote/SKILL.md`](../../skills/ginarr-browser-remote/SKILL.md), uploaded to claude.ai. Wraps the Mac script for chat sessions that do not run on the Mac (claude.ai cloud sessions): it runs the script on the Mac through the desktop app's "Control your Mac" osascript tool. Written because a local-only skill was unreachable from cloud sessions; the repo copy is kept for history and is the source for re-uploads.
3. **VM side** — a `chrome` MCP server registered at Claude Code *local* scope for this project (in `~/.claude.json`, not in the repo, so headless cron sessions do not try to reach a browser that is usually down):

   ```bash
   claude mcp add -s local chrome -- ~/.bun/bin/bunx chrome-devtools-mcp@1.10.1 \
     --browserUrl http://127.0.0.1:9222 --no-usage-statistics --no-performance-crux
   ```

   The VM has Node without npm, so the server runs through `bunx`. The version is pinned; bump it deliberately. The server connects lazily, so a session starts fine while the bridge is down; browser tools just fail until the owner raises it.

## Usage

- Owner raises the bridge ("raise the browser for Ginarr" in a Mac / cloud session, or the script by hand).
- Ginarr checks `curl -s http://127.0.0.1:9222/json/version` on the VM and then works through the `chrome` MCP tools (navigate, snapshot, click, fill, screenshot).
- After the task the owner runs `stop`. No autostart anywhere.

## Security notes

- Port 9222 gives full control of every session in the `~/chrome-ginarr` profile. The owner logs in there only to the sites Ginarr actually needs; the main bank and mail stay in the normal Chrome.
- The debug port binds to 127.0.0.1 on both ends. The tunnel is opened from the Mac, so nothing is exposed through the router.
- Closing the tunnel cuts Ginarr off immediately.
- **Optional shell on the Mac (opt-in).** `GINARR_MAC_SSH=1 ginarr-browser start` adds a second reverse forward, the Mac's sshd as `127.0.0.1:2222` on the VM (`GINARR_MAC_SSH_PORT` to change). Off by default. It needs, all done by the owner: Remote Login on the Mac for his user only; a dedicated key on the VM (`ssh-keygen -t ed25519 -f ~/.ssh/ginarr_mac`) whose public half goes into the Mac's `authorized_keys` with `from="127.0.0.1,::1"`; a `Host mac` block in the VM's SSH config (`HostName localhost`, `Port 2222`, `User <mac user>`, `IdentityFile` the new key, `IdentitiesOnly yes`), because Ginarr cannot touch the SSH directory (denylist hook) and reaches the Mac only as `ssh mac`. This is full shell access to the Mac from the VM: anyone who owns the VM owns the Mac while the forward is up. With `ExitOnForwardFailure`, the bridge fails to start when the Mac's sshd is off.

## Known caveats

- The Mac script was written on the VM and syntax-checked with bash only; the first real run on the owner's Mac brought the bridge up and was verified end to end from the VM. The Mac copy may have been edited locally since; the account skill expects it at `~/.claude/skills/ginarr-browser/scripts/ginarr-browser`.
