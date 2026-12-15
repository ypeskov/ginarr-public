# Proactivity

Goal: Ginarr writes first when there is something to say, and stays silent when there is not. The main risk is not missing something but spam: if the messages start to annoy, they get muted and the whole idea dies. So every layer first defines when to stay silent.

A rule common to all layers: in proactive mode, only look and write to the owner. No purchases, no mail to other people, no calendar edits, no browser. The owner acts, in a session.

## Layer 1. The watch list (done 2026-10-11)

The owner says what to watch; Ginarr checks and stays silent until something fires.

- [x] A watch note under `_Dashboard/` in the main vault, visible and editable by the owner.
- [x] The `watch` skill: add from chat, list, close, check.
- [x] `watch.sh`: a check at 07:15 and 20:45 local, no agent when the list is empty, a message only when something fires.
- [ ] One or two weeks of trial: how many items actually get added, whether it is noisy.

## Layer 2. Open loops from conversations (done 2026-10-18)

Phrases like "I'll look at it later", "need to call", "let's come back to this" become candidates by themselves. Skill [`think`](../skills/think.md), script `proactive.py`.

- [x] `summarize-day` writes the day's loose ends into a `## Loose ends` section; `proactive.py harvest` takes them into open loops.
- [x] A loop lives 14 days, a reminder at most once per 48 hours. It does not die silently: after 14 days or two ignored reminders Ginarr asks directly "drop or keep?" and asks again every 3 days until answered (the owner preferred an explicit question over silent expiry).
- [x] Reminders go through layer 3, not as separate messages.
- [x] An initial set of loops was extracted from a week of logs.
- [ ] Trial: whether there are too many false loops, whether real ones get lost.

## Layer 3. The "think" pass, morning and evening (done 2026-10-18, in trial)

Twice a day (morning and evening rather than once a day, by the owner's choice) Ginarr itself looks at fresh pages about the owner, the calendar, mail and open loops, and decides whether there is something he would want to know but did not ask. The default answer is "no".

- [x] Windows: morning and evening, inside the `watch` run (07:15 / 20:45), in one message with it (`watch.sh` calls `think.sh collect`). Done 2026-10-18.
- [x] Budget: at most one unsolicited item per window.
- [x] Reaction journal: what was sent and what the owner did (answered, did it, ignored, asked not to write about such things, useless); silent runs are logged too, with what was considered. Readable in the vault: `Auto-Wiki/proactive/journal.md`.
- [ ] Trial of 2-3 weeks (the owner observes, from 2026-10-18).
- [ ] The threshold and topics are tuned from the journal, not by guesswork.
