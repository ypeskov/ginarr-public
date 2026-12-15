# Vector index: deferred until the corpus grows

**Status:** deferred. For now we deliberately stay on "files + a manifest for topics". This document captures the idea for the moment the Auto-Wiki corpus grows large enough that file-based recall starts missing connections.

## When to come back

Triggers for a revisit:

- [x] more than ~200 entity pages (on 2026-10-18: 280, fired)
- [ ] grep-based `/topic` auto-discovery regularly misses relevant entities (for example, a `health` query does not find pages about specific conditions or relatives because the word "health" never appears in them explicitly)
- [ ] `recall` starts giving false negatives ("I don't remember") on things that ARE in the wiki but are described in other words
- [ ] a wholesale read of entity descriptions (the current fallback) no longer fits into the context of one LLM call

Any one of these is a reason to think; two at once is a reason to build.

## Why the current SPEC rejected vectors

See CLAUDE.md "Anti-patterns". The ban targeted the dominant pattern of the time: **a cloud vector DB (Pinecone, Weaviate) + cloud embeddings (OpenAI ada-002)**. That pattern breaks the Ginarr philosophy: vendor coupling, a runtime dependency on external services, embedded data living outside your vault.

The ban was correct for what it meant. But it does not cover a local self-hosted setup, which is technically compatible with the file-based concept.

## What it will look like when the time comes

A local embedding stack, vendor-neutral by the same logic as Ginarr itself:

- [ ] **Embedding model:** BGE-small (`BAAI/bge-small-en` or multilingual-e5-small): open, replaceable
- [ ] **Vector store:** the `sqlite-vec` extension. Vectors live in an ordinary sqlite file at `Auto-Wiki/_vectors/index.db`. That is **also a flat file in the vault**: it survives migrations and is readable by any sqlite client
- [ ] **Regeneration:** a cron `reindex-vectors.sh` after `ingest-and-weave`, at `00:35 UTC`. A full rebuild on every pass while the corpus is small; incremental updates once it grows
- [ ] **Use as a secondary index:** vectors are NOT the source of truth. Markdown files stay canonical. ANN search only widens recall in `/topic` auto-discovery and `recall` queries:
  1. Grep on exact words (narrow exact recall)
  2. ANN on the query embedding → top-N semantically close entity pages
  3. Union → the LLM filters
- [ ] **The index lag window** is covered by the fact that fresh facts (the last ~24 h) are always in the daily JSONL log, which needs no indexing: grep is always current

## Revisit of 2026-10-18

Prompted by an external model suggesting the same scheme (SQLite + `sqlite-vec` + FTS5, vectors over entity summaries with links to files, `bge-m3` or `multilingual-e5-small`). Nothing new relative to this document, but a check against the current state:

- The first trigger fired: 280 entity pages. The other three were not observed: nobody has caught a concrete `recall` false negative yet.
- The corpus is still small: `wiki/` 4.7 MB, `logs/` 15 MB, `rg` across the whole vault ~20 ms.
- Hardware: a server without a GPU (4 cores, 7.5 GB RAM, ~4.6 GB free). `bge-m3` (~570M parameters) on CPU is on the order of a hundred ms per paragraph and 1-2 GB of memory; `multilingual-e5-small` is noticeably lighter. A nightly full rebuild over 280 descriptions fits with room to spare.
- Rejected from that proposal: recomputing vectors from a git hook, since the vault is not in git (see CLAUDE.md, anti-patterns). The place for recomputation is cron after `ingest-and-weave`, as written above.
- A separate summary registry is not needed: the "summary + pointers" layer already exists as the `description` of entity pages and `logs/summaries/`. Those are what to index.

Order of steps if trigger 2 or 3 fires:

- [x] First a cheap patch with no infrastructure: `recall` searches word roots in all of the owner's languages plus 2-3 close synonyms at once, in one alternation (done 2026-10-18, recall v1.2).
- [ ] If that is not enough: `sqlite-vec` over entity `description`s and daily summaries, `multilingual-e5-small` on CPU, recomputed from cron; at the same time lift the ban in CLAUDE.md and update `docs/portability.md`.

### Search order once vectors exist

Do not go to vectors first. First grep on multilingual roots, as now; semantic search only when grep did not cope. Caveat: "did not cope" is not the same as "zero hits". Grep may return a couple of pages on one root while missing more important ones described in other words (a "health" query finds a fitness page but not a page about a specific condition). So the condition for the semantic step is:

- [ ] grep returned zero, **or**
- [ ] the query is thematic/broad ("everything about my health", "all about the move") rather than pinpoint (a name, a date, a specific fact); then always union grep and ANN.

Pinpoint queries stay grep-only. An ANN step over 300 lines costs tens of ms for the query embedding, so the saving here is not speed but keeping semantic noise out of the context.

## Observed misses

Concrete cases where exact-word search failed on meaning, logged as evidence for triggers 2 and 3. None of them was a `recall` miss on vault content yet, but all show the same failure mode: a query phrased by meaning against text that uses other words.

- **A song asked for by its theme.** The owner asked for a song "about a mother". Web searches on the artist plus "song about mother" found nothing: the title does not contain the word, which appears only in the first line. The owner named the song himself. A semantic layer would have matched the theme to the lyrics.
- **A misremembered title.** The owner quoted a song by a paraphrase that kept the scene (a window, a particular floor, longing) but swapped the key word of the title. The assistant first read the phrase literally as a correction to a vault fact, and a standard search on the paraphrase found nothing; only a search on a bare fragment surfaced the song. Matching by meaning rather than by words is what was missing.
- **A quotation with a changed word form.** The owner used a well-known literary quotation with one grammatical ending changed to fit a new context, and asked for its source. The assistant first answered from memory with an unrelated phrase and a wrong attribution, then ran exact-phrase searches that found nothing; it found the source only after the owner hinted at the scene. A meaning-level match, or a search that tolerates word forms, would have connected the fragment to the book.

## Problems this solves

- Semantic proximity without synonym tables: a `health` query finds `fitness`, `medical`, symptoms, doctors, etc. without explicitly described links
- Recall completeness on large corpora, when a wholesale read no longer fits into context
- Auto-discovery in `/topic <new-name>` starts working meaningfully for topics nobody planned in advance

## New trade-offs

- **Embedding model lock-in.** Change the model and every index is rebuilt from scratch. Migration plan: a rebuild via cron in one night, downtime of hours. Not scary.
- **Approximate retrieval.** Vectors are good for recall and bad for precision. Pinpoint queries ("what did I say about X yesterday") must still go through grep, not ANN.
- **Index lag.** Between writing a fact and reindexing there is a window where the fact is invisible to semantics. Minimised by frequent cron + falling back to raw logs for fresh facts.
- **An extra dependency:** Python + sentence-transformers + sqlite-vec. A new surface for bugs.

## Where the patches live today

Until vectors, recall completeness is partly covered by:

- `lint-indexes` makes sure every file has a meaningful description (an LLM fallback when the author wrote none): the basis for semantic matching with the LLM as the semantic layer
- Manually curated manifests in `wiki/topics/<name>.md`: exact matching for known topics
- The `lint-wiki` flag on entities without descriptions: a future "fix the descriptions" checklist, an investment in recall before vectors are needed

When these patches start to leak, open this document.
