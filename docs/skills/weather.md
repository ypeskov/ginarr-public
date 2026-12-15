# `/weather` — forecast via Open-Meteo

Fetches a weather forecast for a given city and delivers it to Telegram or terminal. Uses the free Open-Meteo API — no key, no quota concerns.

## Source

- Skill: [`.claude/skills/weather/SKILL.md`](../../.claude/skills/weather/SKILL.md) — authoritative behaviour.
- Fetcher: `.claude/skills/weather/scripts/forecast.py` — pure `urllib`, stdlib only.
- Origin: copied from an OpenClaw deployment's `weather` skill.

## Dependencies

- `python3` (stdlib `urllib` is enough).
- Telegram MCP plugin for chat delivery.

## Usage

- `/weather` — default: `$WEATHER_CITY` (Berlin if unset), 7 days.
- `/weather <city>` — other city, default 7 days.
- `/weather <city> <days>` — bounded by what Open-Meteo supports.

Full argument contract is in SKILL.md.

## Integration notes

- No memory-layer interaction.
- Open-Meteo is keyless — there is nothing to provision.
- Configuration: `WEATHER_CITY` sets the default city (should match the owner's home, recorded in the vault at `wiki/entities/_owner.md`); `WEATHER_LAT` / `WEATHER_LON` (both) skip geocoding for it. Output labels are English; the session may translate when replying.
