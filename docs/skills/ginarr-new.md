# `/ginarr-new` — start a spare session

Slash command that starts a fresh spare Ginarr session, so the owner does not have to ask in prose or run the script by hand. It is a thin wrapper over [`spawn-spare.sh spawn`](../scripts/spawn-spare.md): the new `ginarr-spare-N` runs in its own tmux session with Remote Control and a fresh context, and shows up under that name in the claude.ai session list.

## Source

- Command template: [`.claude/commands/ginarr-new.md`](../../.claude/commands/ginarr-new.md).
- Engine: [`.claude/scripts/spawn-spare.sh`](../../.claude/scripts/spawn-spare.sh).

## Usage

`/ginarr-new`, with no arguments, from any Ginarr session: the main one or a spare, in a terminal or over Remote Control. The reply names the new session, or explains why it was refused (the `MAX_SPARES` limit) or failed (the bridge did not come up). The command never kills a running spare by itself; when the limit is reached it lists the running spares, most idle first, and asks which one to kill.

## Limits

Inherited from `spawn-spare.sh`: at most `MAX_SPARES` (3) spares at a time, nothing kills a spare automatically, and spares get no Telegram.

A one-tap button for the same action is not built. It would need Claude Mods (Claude Code 2.1.287 or later, newer than the server ran when this was written), and whether a mod's UI renders in a Remote Control client has not been verified.
