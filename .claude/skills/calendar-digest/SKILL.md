---
name: calendar-digest
description: >
  Fetch today's events from all accessible Google Calendars and send a formatted
  summary to Telegram or display in terminal. Use when the user asks about
  today's schedule, calendar, agenda, meetings, or "what's on my calendar."
compatibility: Requires MCP Google Calendar integration
allowed-tools: mcp__claude_ai_Google_Calendar__list_calendars mcp__claude_ai_Google_Calendar__list_events mcp__plugin_telegram_telegram__reply
metadata:
  author: openclaw
  version: "1.0"
---

# /calendar-digest — Calendar Digest

Fetches today's events from all Google Calendars and delivers a formatted summary.

## Arguments

- No arguments: today's events
- `tomorrow`: tomorrow's events
- Date in format `YYYY-MM-DD`: events for that specific day

## Instructions

### 1. Determine the target date

- No arguments → today
- `tomorrow` → tomorrow
- Otherwise parse the provided date

All times use the owner's time zone (`$OWNER_TZ`, e.g. `Europe/Berlin`).

### 2. List all calendars

Call `list_calendars` to get all accessible calendars. Filter to calendars where `accessRole` is `owner`, `writer`, or `reader` (skip `freeBusyReader`).

Split calendars into two groups:
- **Personal** — calendars that are NOT holiday calendars (id does NOT contain `#holiday@group.v.calendar.google.com`)
- **Holidays** — calendars whose id contains `#holiday@group.v.calendar.google.com`

**Deduplication for holidays:** Multiple holiday calendars may cover the same country in different languages (e.g. `de.german#holiday`, `en.german#holiday`). Deduplicate by country — prefer the variant in the owner's language, then English (`en.*`). This avoids showing the same holiday 2-3 times.

### 3. Fetch events for each calendar

For each calendar (after dedup), call `list_events` with:
- `calendarId`: the calendar's `id`
- `timeMin`: target date at `00:00:00`
- `timeMax`: target date at `23:59:59`
- `timeZone`: `$OWNER_TZ`

Make parallel calls when possible.

### 4. Format the summary

Format events in two sections: personal events first, then holidays.

```
📅 Calendar for [date, e.g. "Saturday, 28 March"]

🕐 09:00–11:30 — Dentist
   📍 12 Example St

🕐 14:00–15:00 — Team meeting

—
🎉 Holidays:
🏳️ [holiday name]

—
📊 Total: X events, Y holidays
```

Rules:
- Show time as `HH:MM–HH:MM` for timed events
- Show `All day` for all-day events (list them first)
- Include `📍 location` only if the event has a location
- Include `📆 calendar name` for personal events only if there are events from multiple personal calendars
- Holidays section: prefix each holiday with its country's flag emoji
- Always show the header line `📅 Calendar for [date]` and the footer with stats
- If no personal events: show "No events" in the personal section
- If no holidays: show "No holidays" in the holidays section
- This way the user always sees a complete message and knows the skill ran successfully
- All text in the owner's language

### 5. Deliver

- If triggered from Telegram (`<channel source="plugin:telegram:telegram"`), send via `mcp__plugin_telegram_telegram__reply` to the appropriate `chat_id`.
- If running in terminal, print the result directly.
