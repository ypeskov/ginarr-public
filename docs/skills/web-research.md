# `web-research` — web lookups with checked facts

Answers "find / what do sources say / reviews / prices" questions from public web pages, with every number checked on its primary page before it reaches the owner.

## Source

- Skill: [`.claude/skills/web-research/SKILL.md`](../../.claude/skills/web-research/SKILL.md) — authoritative behaviour.
- Written so that a failed fetch is reported and routed instead of silently turning into a guess.

## Flow

1. Grep the vault (entities, topic manifests) for the key nouns.
2. Gather through Aldaman on the peer queue ([peerq.md](../peerq.md)); fall back to the `worker` subagent or inline WebSearch / WebFetch.
3. Verify each claim on its primary page with a fetch ladder: `WebFetch` → for a page that needs the owner's signed-in session or an interactive browser, and only when he has raised the [browser bridge](ginarr-browser-remote.md), his own Chrome session via the `chrome` MCP server, read-only, background tab, closed afterwards (captchas and other human checks are his to solve, never bypassed) → if the bridge is not up, name the page and ask the owner → otherwise report "could not verify".
4. Answer in prose, marking what was and was not checked.

## Dependencies

- `peerq` CLI and the Aldaman worker.
- `WebSearch`, `WebFetch`, the `web-fetch` / `worker` agents.
- `chrome` MCP server (`mcp__chrome__*`) and the browser bridge on the owner's Mac.

No scripts, no cron.
