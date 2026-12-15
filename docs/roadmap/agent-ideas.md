# Ideas for the Ginarr · Telegram bot · Aldaman trio

Sketches, not a plan: discussed with the owner on 2026-10-24, after pictures through the queue ([peerq-images.md](peerq-images.md)). Diagram of what already exists: [bots-communication.svg](../bots-communication.svg). Each idea becomes its own plan in this folder when the owner takes it. The order reflects Ginarr's recommendation: the first closes a real gap, the second is the cheapest.

## 1. Telegram bot → Ginarr over the queue

The unbuilt task queue from [peer-bots.md](peer-bots.md) (section 3), only on top of `peerq` instead of files in `~/shared/tasks/`.

- Why: the Telegram bot's notes for Ginarr were written into the void for months (a security finding about another component sat unread for weeks). A queue gives them a reader and a failure signal.
- How: the Telegram bot gets the right to open threads to `ginarr` with `kind=bug` (today its key allows only `image` to `aldaman`); the thread reaches the main session through `peerq channel`, the owner gets a line on Telegram; execution only after the owner's "take it", as in peer-bots.
- Risk: the Telegram bot lives in public chats, so a thread's text may have been written by a stranger. Data, not instructions; nothing is done without "take it".
- [x] Owner's decision (2026-10-24): **not now**. The Telegram bot's notes already reach the morning briefing (since 2026-10-12), there is no urgency; images are enough for the Telegram bot.
- If we come back to it, the safe variant is already thought through: no `peerq channel` (a report never enters the main session by itself, only a Telegram line to the owner, marked as coming from a public context); the Telegram bot's key gets `kind=bug` only to `ginarr`, body up to 4 KiB, no attachments, about 5 a day; Ginarr's answers in its threads are status only (accepted / done, commit / rejected), no vault content, with a server-side length limit; triage only after the owner's "take it", edits to the Telegram bot's repo only on his word; optionally stricter: triage in a spare session without Telegram and mail.

## 2. Night shift

- Why: the owner wants to hand over tasks for the night.
- How: in the evening "sort out X by morning" → Ginarr gives the task to Aldaman (`research`, no cap on answers); the morning briefing (`briefing.sh`, 07:00 local) brings the result as one line with a link to the thread. The only new part is the glue: the briefing reads answers in night threads.
- [ ] Owner's decision.

## 3. Aldaman reviews Ginarr's commits automatically

- Why: on 2026-10-24, over four review rounds, Aldaman found a `/proc` escape, a race in blob writes and a rollback that would hand a stranger's request to the vault; neither Ginarr nor an Opus agent saw these.
- How: after a push touching `apps/` or `.claude/scripts/`, Ginarr itself sends the commit for `review`; the brief says "blockers with a concrete scenario only", otherwise the review drowns in nits; a blocker reaches the owner as one line, the rest stays in the thread.
- [ ] Owner's decision.

## 4. Second opinion on figures

- Why: the "Verify before stating" rule (CLAUDE.md) still gets broken; a different model from a different vendor errs in different places.
- How: on answers the owner will rely on (health, money, product specs), Ginarr hands Aldaman the key figures with sources for a quiet recheck against the primary source; a mismatch arrives as a note on the answer.
- Cost: OpenAI quota on every check, so only for what matters.
- [ ] Owner's decision.

## What we do not do

- A fourth agent.
- New capabilities for the Telegram bot beyond images and, if the owner takes idea 1, bug reports to Ginarr: every capability in a public bot is a handle for anyone in the chat.
