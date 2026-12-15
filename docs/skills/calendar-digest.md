# `/calendar-digest` — Google Calendar agenda

Fetches events from all accessible Google Calendars for a target day (today / tomorrow / a specific date) and renders a summary in the owner's language with personal events plus deduplicated holidays, delivered to Telegram or terminal.

## Source

- Skill: [`.claude/skills/calendar-digest/SKILL.md`](../../.claude/skills/calendar-digest/SKILL.md) — authoritative behaviour.
- No local scripts — all fetching goes through the Google Calendar MCP server.
- Origin: copied from an OpenClaw deployment's `calendar-digest` skill.

## Dependencies

- Google Calendar MCP server wired into Claude Code. Required MCP tools: `mcp__claude_ai_Google_Calendar__list_calendars`, `mcp__claude_ai_Google_Calendar__list_events` (claude.ai connector); Telegram delivery uses `mcp__plugin_telegram_telegram__reply`.
- Telegram MCP plugin for chat delivery.

## Usage

- `/calendar-digest` — today.
- `/calendar-digest tomorrow` — next day.
- `/calendar-digest YYYY-MM-DD` — specific date.

## Integration notes

- Timezone comes from `$OWNER_TZ`, which should match the owner's default (`wiki/entities/_owner.md` § Default timezone in the vault).
- Holiday dedup order: the owner's language first, then `en.*`. Each holiday gets its country's flag emoji.
- No interaction with Ginarr's memory layer.

## Follow-ups

- If a Google Calendar account is added or revoked, no code change is needed — the skill enumerates calendars dynamically each run.
