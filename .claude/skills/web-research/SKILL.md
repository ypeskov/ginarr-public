---
name: web-research
description: >
  Look something up on the web and answer with checked facts: what sources
  say about a place, event, product, price, review or news item. Use when
  the owner asks "look up", "find", "what do they write about X", "what are
  the reviews", "check local-language sources", "how much does X cost",
  "anything interesting about X", or any question whose answer lives on
  public web pages. Covers routing (Aldaman first), verifying numbers
  against the primary page, and what to do when a page cannot be fetched
  (say so, or read it in the owner's own browser session when he has
  raised the bridge). Not for YouTube videos (youtube-transcript) or the
  owner's own data (recall and the owner's own trackers).
allowed-tools: Bash(peerq *) Bash(grep *) WebSearch WebFetch Agent mcp__chrome__list_pages mcp__chrome__new_page mcp__chrome__navigate_page mcp__chrome__evaluate_script mcp__chrome__take_snapshot mcp__chrome__close_page
---

# web-research

The order below is the point of the skill: a failed fetch is reported
and routed, never silently turned into a guess.

## 1. Check the vault

`grep -ril` the key nouns over `$GINARR_VAULT_ROOT/wiki/entities/` and
`wiki/topics/` first. A topic manifest may already hold source notes
(for example, which sources proved reliable for that subject).

## 2. Gather

Default: Aldaman through the peer queue (the research-errand route in
CLAUDE.md, mechanics in `docs/peerq.md`). Check `peerq status` for
`cooldown_until` / `holds`, send a self-contained brief (language, the
sources to prefer, "mark what is confirmed for this season vs earlier",
"URL for every key claim", "say not found rather than guess"), wait in
the background, read the thread.

Fallback when the queue is down or the job fails: the `worker` subagent
in the background, or WebSearch / WebFetch inline for a one-page lookup.

## 3. Verify against the primary page

Every number and every claim the answer leans on is checked on the page
it came from before it is stated. Aldaman's summary, a worker's report and
a WebSearch snippet are leads, not evidence.

Fetch ladder, in this order, per URL:

1. `WebFetch` (directly or through the `web-fetch` agent).
2. If the fetch fails or the page needs a signed-in session or an
   interactive browser (a JS-only page, a login or subscription the owner
   holds), and the owner has raised the browser bridge for this session,
   the page may be read in his own Chrome session:
   `mcp__chrome__new_page` with `background: true`, then
   `mcp__chrome__evaluate_script` returning
   `(document.querySelector('article') || document.querySelector('main') || document.body).innerText.slice(0, 8000)`
   with `waitForStableDom: false`; reuse the tab with `navigate_page` for
   the next URL; `close_page` when done. Read-only: no clicks, no typing,
   no logins, no form submits. A captcha or any other human check is the
   owner's to solve: stop and tell him, never try to get past it.
3. If the bridge is not up: say in one line which page could not be read
   and ask the owner whether to open it himself or raise the bridge
   (`ginarr-browser-remote`); do not silently downgrade.
4. Otherwise state the claim as "could not verify" with the source it
   came from.

Read the whole primary article, not only the lines quoted in the lead:
primary pages often carry the more interesting detail the summary dropped.

## 4. Answer

Human read first, in the Tone of CLAUDE.md: flowing prose, figures folded
into sentences, no link dumps, no tables unless asked. Say plainly which
points were checked on the primary page and which were not. Season / year
matters: never present last year's prices or programme as this year's.
