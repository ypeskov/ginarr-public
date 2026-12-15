---
name: colleagues
description: >
  Keep the owner's work people in the vault: one card per colleague
  (role, relation to the owner, his nuances about the person, open
  threads) plus a separate dated history of communication with speaker
  attribution, so "who said what" can be found later. Use when the owner
  retells or pastes a 1-1, sync, chat or email with a colleague
  ("log my 1-1 with Alice", "Bob said...", "here is what Alice wrote
  me"), adds a nuance about a colleague ("Bob only in writing", "Alice
  hates long emails"), prepares for a meeting ("prepping for a 1-1 with
  X", "what is open with X"), or asks what someone said or promised
  ("what did Alice say about the budget", "who promised the deadline"). Not
  for the employer as a company and not for non-work people.
metadata:
  project: Ginarr
  version: "1.1"
---

# colleagues

Write- and read-side skill for the `colleagues` topic. All data lives under `$GINARR_VAULT_ROOT/wiki/entities/colleagues/` (`$GINARR_VAULT_ROOT` is the memory vault root; if the runtime has another root, use it). This file carries only structure and procedure, no data: it can be copied to another deployment as is.

## Deployment settings

Per-deployment values live in the `## Topic-specific notes` section of the topic manifest `wiki/topics/colleagues.md`, not in this file. Read them before writing:

- `Owner notes:` path to the owner's own meeting notes outside the vault (agendas, 1-1 drafts), if he keeps any. Absent → skip everything about owner notes.
- `Employer page:` slug of the employer's entity page (for `related:` and company-level facts), if one exists.
- Any privacy rule for this deployment (for example, where this data must never be copied). Follow it.

If the manifest does not exist, create it with empty Hot / Warm / Cold / Archive lists and ask the owner for the settings once.

## Layout

```
wiki/entities/colleagues/
  _about.md
  <slug>.md                         # card: who the person is, nuances, open threads
  <slug>/<slug>_log.md              # history of communication, oldest first
  _meetings/YYYY-MM-DD_<topic>.md   # one file per group meeting (3+ people)
```

- Slug: `snake_case`, ASCII, `<first>_<last>` when the surname is known (`alice_smith`), first name only otherwise (`bob`). Before creating, search every card's `aliases:` (`grep -r "^aliases:" .../colleagues/`); add the new rendering to `aliases:` instead of making a second card. Renaming a slug later means renaming the card, the folder and the log, and fixing every `[[old_slug]]` link.
- The owner is never a card; in logs he is **Me**.
- The owner's notes (see `Owner notes:`) stay where they are. Link them from the card's `## Sources` and summarise them in the log; never move, copy or edit them.

## Card format

```markdown
---
name: <full name as the owner writes it>
aliases: [<slug>, <other renderings, other scripts and transliterations, nicknames, initials>]
type: person
topics: [colleagues, work]
relation: <manager|report|skip_report|peer|skip_level|exec|ex_colleague|other>
status: <active|left>
created: <YYYY-MM-DD>
updated: <YYYY-MM-DD>
related: [<employer page>, <other slugs>]
---

# <name>

<one line: role, team, and what the person is to the owner.>

## Profile

- Role / team / location / timezone / tenure / reports to. Only what is known; no placeholders.

## Notes

- [[<date>]] <the owner's nuance about the person, his wording kept>

## Open threads

- [[<date>]] <who owes whom what> (<deadline if any>)

<!-- ginarr:autoload-end -->

## Sources

- History: [[<slug>_log]]
- Owner notes: [[<note name>]]

## Facts

- [[<date>]] <declarative fact, one line>

## Conflicts
```

- **Profile.** Write `Reports to: [[<slug>]]` on each card when the owner gives the reporting line, so the chain can be walked card by card.
- **Notes** hold the owner's read on the person: how to work with them, sensitivities, trust, patterns he has seen. Keep his calibration verbatim ("I think", "not sure" stay). Do not add my own psychological reads unless he confirmed them.
- **Open threads** are promises and asks still open in either direction. Close one by deleting the line and writing the closure into the log.
- **Facts** take everything else that is dated and declarative (role change, left the company, relocation).
- Everything above the autoload marker is what a topic loader reads, so keep it short. Omit empty sections, except `## Sources`.
- **Only facts from a primary source.** The owner's statement, a pasted message, his own note read in full. A guess or a planning line in his notes ("the audience is probably X") is not a fact about X; record it as his assumption or leave it out.

## Log format

`<slug>/<slug>_log.md`, created on the first entry:

```markdown
---
name: <name> (log)
type: log
entity: <slug>
created: <YYYY-MM-DD>
updated: <YYYY-MM-DD>
---

# <name>: log

History of communication with [[<slug>]], oldest first. Not auto-loaded; grep it.

## YYYY-MM-DD · <1-1|sync|chat|email|call|meeting> · <short subject>

Source: <owner retelling | pasted message | screenshot | email | owner note [[...]]>

- **<Name>:** <what they said>
- **Me:** <what the owner said>
- **Decided:** <decision>
- **Open:** <open item, who owns it>
```

- **Attribution is the point.** Every claim line starts with the speaker. A retelling stays a retelling ("Alice (per the owner): ..."); a pasted message is quoted verbatim in its original language, with a translation underneath only if the original is not in the owner's language or English. An agenda from the owner's notes is `**Me (agenda):**`, not a record of what was said.
- One heading per conversation; several on one day get one heading each. Append at the bottom; never rewrite past entries. A correction goes in as a new line `- **Correction [[<date>]]:** ...` under the original entry.
- Heading words (`1-1`, `sync`, `chat`, `email`, `call`, `meeting`) are fixed so they can be grepped.
- Statements about a third person stay in the speaker's log: when Alice says something about Bob, the entry sits in Alice's log, and Bob's card gets a `## Facts` line pointing at it if it matters.

## Group meetings

Three or more participants (not counting the owner) → `_meetings/YYYY-MM-DD_<topic>.md`:

```markdown
---
name: <meeting title>
type: meeting
date: <YYYY-MM-DD>
participants: [<slug>, <slug>]
created: <YYYY-MM-DD>
---

# <meeting title>

Source: <...>

- **<Name>:** ...
- **Decided:** ...
- **Open:** ...
```

Each participant's log gets a pointer under a normal heading: `## YYYY-MM-DD · meeting · <topic>` followed by `See [[YYYY-MM-DD_<topic>]]` and that person's own key lines if any. No other duplication.

## Workflows

**Record a conversation** ("log my 1-1 with X", pasted message, retelling). Find or create the card, append the log entry, move any new promise into `## Open threads`, close threads the conversation resolved, bump `updated:` on every file touched. If the owner only retold it in passing, ask nothing; record what was said and mark unclear speaker lines `(speaker not specified)` rather than guessing.

**Add a nuance** ("X only in writing"). Append to the card's `## Notes`, dated. If it contradicts an existing note, keep both and add a `## Conflicts` line; ask him once which holds.

**Prepare for a meeting** ("prepping for a 1-1 with X"). Read the card, the last few log entries, and the matching owner note if there is one. Answer with open threads and what was last said, in short prose. No unsolicited advice on what to say.

**Who said what** ("what did X say about Y", "who named the deadline"). Grep `colleagues/**/*_log.md` and `colleagues/_meetings/` with every language variant of the keyword the logs may use, then the speaker's name and aliases; quote the matching lines with their heading date. If the history has nothing, fall back to the raw conversation logs (via `recall` if it exists) and say the answer came from raw logs, not from the curated history.

**New colleague.** Create the card only when there is at least one concrete fact (role, relation, something said). A bare name mentioned once is not a card. When an identity is ambiguous (two people with the same first name), ask instead of guessing, and keep the fact unattached until he answers.

## Integration (optional)

Each item applies only if the deployment has that piece:

- `capture`: routes any statement about a colleague here, card vs log per the rules above.
- `ingest-and-weave` (or any nightly summariser): may append to a card's `## Facts`; never writes logs or meetings.
- `recall`: searches the logs first for who-said-what questions.
- `load-topic`: reads cards up to the autoload marker; logs are never auto-loaded.
- Telegram or another chat bridge: same save feedback as `capture` (a 💾 reaction, no echo of the content).

## Boundaries

- Write scope: `wiki/entities/colleagues/` and the `## Topic-specific notes` of `wiki/topics/colleagues.md`. Company-level facts go to the employer page, not to cards.
- Never write to the owner's notes outside the vault.
- Sensitive HR detail (performance cases, terminations, salaries) belongs here, but confirm with the owner before writing a fact he might act on toward another person.
