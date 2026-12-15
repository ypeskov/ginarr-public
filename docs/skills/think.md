# `think` — the thinker and loose ends

Layers 2 and 3 of [proactivity](../roadmap/proactivity.md). Twice a day Ginarr looks at what it knows about the owner and decides whether one thing is worth an unprompted message: a loose end from a past conversation whose moment has come, or a connection he has not made. Silence is the default; at most one item per window.

## Source

- Skill: [`.claude/skills/think/SKILL.md`](../../.claude/skills/think/SKILL.md) — authoritative behaviour: what counts as a candidate, the bar, the message format, reactions in a session.
- Helper: `.claude/skills/think/scripts/proactive.py` — the only writer of the state: `harvest`, `tails`, `asks`, `tail-add`, `tail-keep`, `tail-close`, `journal`, `pending`, `save`, `delivered`, `undelivered`, `react`, `run`, `stats`, `render`.
- Cron wrapper: [`think.sh`](../scripts/think.md), called from [`watch.sh`](../scripts/watch.md).

## Loose ends (layer 2)

[`summarize-day`](summarize-day.md) writes a `## Loose ends` section into each day summary: unfinished intentions of the owner with a concrete next step ("need to call", "will look at it later"), precision over recall. `harvest` pulls those bullets from the last 14 days of summaries into open tails, deduplicated by text, so re-running it is harmless. A tail:

- lives 14 days from the day it was said;
- is closed on `acted` and dropped on `stop` / `useless`;
- never disappears by itself: after 14 days, or after its second unanswered nudge, it moves to `asking`, and the thinker asks the owner outright "drop it or keep it?", again every 3 days until he answers; "keep it" gives it a fresh 14 days;
- is never nudged more often than once in 48 hours, and only through the thinker, never as its own message.

## The thinker (layer 3)

Runs inside the 07:15 and 20:45 local-time watch runs. Order: score reactions to earlier sends from the raw logs, read tails, the journal, the last 3 day summaries, entity pages changed in 2 days, the watch list, Gmail of the last day or half day and the next 48 hours of calendar (context only), then test the strongest candidate against the bar (concrete, timely, plausibly welcome, new to him). Off limits: anything the briefing, watch list or other scheduled digests already carry, advice and action items, sensitive personal territory, and every topic he asked not to get (`stop`).

Read-only: Gmail `search_threads` / `get_thread`, Calendar `list_events`, `WebSearch` / `WebFetch` only to verify a candidate. The only writes go through `proactive.py`.

The message is plain text in the owner's language, at most 3 sentences, starting `Loose end:` or `Noticed:`, ending with a `[pN]` tag so a reply maps to the send. On top of that one item, a run may add one ask about a tail in `asking`; asks skip the bar.

## Reaction journal

Every send is recorded with its id, window, kind, sources and later the owner's reaction: `replied`, `acted`, `ignored` (nothing in 12 hours), `stop` (do not send this kind again, binding), `useless`. Every run is recorded too, silent ones with a one-line note of what was considered and why it was dropped. The cron run scores pending reactions itself from the logs; a session records them directly when he replies to a `[pN]` message.

## State and where to look

- `$GINARR_VAULT_ROOT/proactive/state.json` — tails, sends, runs, id counters. Script-owned.
- `$GINARR_VAULT_ROOT/proactive/journal.md` — human-readable view rebuilt on every write: 14-day totals (runs, sends, silences, reactions, hit rate), sends with reactions, tails with state, runs with notes. The owner reads it in his vault viewer.
- `proactive.py stats` — the same totals in plain text; "how is the thinker doing" in a session.
