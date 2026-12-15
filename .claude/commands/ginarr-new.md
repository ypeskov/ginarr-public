---
description: Start a fresh spare Ginarr session (ginarr-spare-N) reachable over Remote Control.
argument-hint: (no arguments)
allowed-tools: Bash(.claude/scripts/spawn-spare.sh:*)
---

Run `.claude/scripts/spawn-spare.sh spawn` from the repo root (timeout 90 s; the script waits up to 45 s for the bridge) and report the outcome in one or two lines, in the language of the owner's last message.

- **Exit 0** (`<name> bridge=up`): the new session is up; tell the owner its name (`ginarr-spare-N`) and that it appears under that name in the claude.ai session list.
- **Exit 1, limit reached**: say how many spares are running and list them with their idle time (the script prints them to stderr, most idle first). Suggest the most idle one and ask whether to kill it. Only after the owner says yes, run `spawn-spare.sh kill <name>` and then `spawn-spare.sh spawn` again. Never kill without that go-ahead.
- **Exit 1, died during startup** or **exit 2, bridge not up**: quote the script's output and the last lines of `.claude/scripts/logs/spare.log`.

Behaviour and limits: see [`docs/scripts/spawn-spare.md`](../../docs/scripts/spawn-spare.md).
