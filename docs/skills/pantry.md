# `pantry` — fridge stock, shopping list, week plan, tomorrow's menu

Keeps a running estimate of what food is at home and turns it into three scheduled Telegram messages: a Friday-night shopping list with a week plan (also emailed), a Sunday nudge when Saturday had no grocery run, and a menu for tomorrow every evening (also emailed). A freezer reminder and pinned owner decisions round it off.

## Source

- Skill: [`.claude/skills/pantry/SKILL.md`](../../.claude/skills/pantry/SKILL.md) — authoritative behaviour.
- Script: `.claude/skills/pantry/scripts/pantry.py` — pure stdlib. Subcommands:
  - `pending` — grocery transactions and diary entries not yet processed, plus current stock.
  - `apply` — stdin JSON of `add` / `consume` / `set` / `remove` ops and processed ids.
  - `show` — current stock with age in days.
  - `rhythm --days N` — purchase cadence per grocery category and the most frequently eaten foods.
  - `grocery-total --date D` — grocery spend on a local date.
  - `menu-table` — stdin JSON of meals and items with grams, kcal, fat, carbs, protein and optional fibre; prints the fixed-width menu block and caches its source so `tg-images` and `email` draw it as a real table.
  - `menu-png OUT` — same stdin JSON; renders the day as a phone-width PNG.
  - `md-pictures FILE` — swaps every menu block in a vault note for a PNG in `_img/` next to it, moving the numbers to one `%%`-hidden data section of plain Markdown lists at the end of the note, which reruns re-render from; idempotent.
  - `table` — stdin JSON of titled blocks with columns and rows; prints 30-character fixed-width tables for stock, shopping list and week plan, with header and blank rows, indent, per-column alignment, an optional label `order`, wrapping long names.
  - `tg-html FILE` — escapes a message for Telegram HTML and turns ``` fences into `<pre>`.
  - `tg-images FILE DIR` — renders each `table` or `menu-table` fence to a PNG of the email HTML with headless Chromium, writes the plain text to `caption.txt`.
  - `thaw [--date D]` — what is still to take out of the freezer today: the `Thaw:` line of that day in the week plan, or the remainder the owner named; empty once done.
  - `thaw-done [--left TEXT]` — marks today's freezer step done, or narrows it to what is left.
  - `buy add|replace|tick|group ITEM...` — merges food items into the owner's one shopping list `Shopping.md` by exact product name only (the text before the first comma; no fuzzy matching): `add` rewrites the line with the same name with the new quantity, reopening it if ticked, or appends a new one; `replace OLD NEW` rewrites the line named OLD when the assistant decides two names are one product; `tick` marks a bought item; there is deliberately no remove, the owner deletes lines himself. After every call, and alone with `group`, the list is regrouped into `## <shop>` sections from `Shops.md`; `add` prints `no shop: <item>` for an item no section claims, which the assistant must ask the owner about instead of leaving it under `Supermarket` silently.
  - `pin DATE MEAL [TEXT]` / `pins` — an owner decision about a future day's meal made in a session, stored in `pins.json`; no text drops the pin; `pins` prints today's and later ones. Cron runs must keep a pinned meal exactly as given.
  - `shop-check ITEM...` — prints the names no section of `Shops.md` claims; run on receipt items so new ones are offered for binding to the receipt's shop.
  - `archive-week plan|fact` — copies `Week menu.md` to `$GINARR_VAULT_ROOT/wiki/entities/food/_data/menus/<week start> plan|fact.md`; never overwrites.
  - `email FILE` — sends the message to the owner's mailbox by SMTP; fences rendered by `table` become styled HTML tables from the source cached in `tables.json`, other fences monospace `<pre>`.
- Cron wrapper: [`pantry.sh`](../scripts/pantry.md). Freezer reminder: [`thaw-reminder.sh`](../scripts/thaw-reminder.md) (17:00 local onward, every half hour until the owner says "taken out"; no agent).

## How the stock is kept

- **In:** grocery expenses in orgfin (orgfin.run, the owner's personal-finance tracker) under the food category (`PANTRY_FOOD_CATEGORY`, default `Food`) and its children, except delivery, fast food and restaurants (`PANTRY_NON_GROCERY`). Only transactions whose `notes` carry receipt lines become stock; a bare amount becomes a question to the owner, never guessed contents. A receipt saved in a session is synced into the stock in the same turn; the evening cron catches receipts saved elsewhere. orgfin is read through the client of its synced `orgfin-finance` account skill (`~/.claude/plugins/synced/*/orgfin-finance/skills/orgfin-finance/`, or the older `~/.claude/skills/synced/*/orgfin-finance/`), which carries its own credentials.
- **Out:** Kkal Tracker diary entries (raw weights) are matched to stock items and consumed. Entries with no stock match (restaurants, trips) are marked processed without an operation. Food cooked as a batch (grains, meat or fish cooked whole) consumes the full raw weight at once and becomes a separate cooked item that later diary entries consume, so no phantom raw remainder is planned again. A meal logged in a session is synced immediately after logging, with a weighed gross weight consumed as is (a guessed gross gives way to a measured yield); the evening cron catches meals logged elsewhere.
- **Fixes:** owner corrections ("no cucumbers left", "threw the fish out") arrive in the bot session and are applied as `set` / `remove` ops. His word wins over the estimate.
- Inventory with the owner goes one question per message; every product is checked against the no-list first. Drinks, oils, sugar, sauces and spices are not tracked. Scale photos include the container; tare is subtracted or estimated and noted. Bony fish is stocked gross and consumed by the owner's stated gross weight, or by diary weight over its yield when the gross is unknown.
- Matching receipt lines (often in a local language) and diary entries to items is the agent's job; the script only fetches, dedupes by id, and keeps the books.

## Keeping files in sync

Owner decisions win over the cron: a session pins each decision about a future meal with `pantry.py pin` before editing the plan, and the `tomorrow` and `weekly` runs read `pins` at the start and again before writing, copying pinned meals verbatim; when the stock rules a pinned meal out, the run keeps it and asks instead of replacing it. [`pantry.sh`](../scripts/pantry.md) also waits for the pins and the week plan to be quiet for three minutes before a cron run, so a decision made a minute earlier is not raced.

Every path that changes the stock or the plan (a session, the bot, a meal logged, an owner correction, any cron run) ends with the same reconcile: remaining days of the week plan are checked against the stock and moved when something is gone or eaten early, receipt lines tick matching items on the shopping list and missing needs are added, and only the files that changed are rewritten whole (`Week menu.md`, `Day menu.md` if tomorrow changed); the shopping list is never rewritten, only merged into with `pantry.py buy`. A meal logged in a session also rebuilds today's table from the full diary in both menu files, so nothing eaten shows up only in prose. The evening `tomorrow` run is the daily backstop and writes any deviation from the week plan back into it. While the owner is reviewing the weekly message in a session, each rebuild is resent and the superseded Telegram message deleted.

## Data

`$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/`:

- `state.json` — stock (`qty`, `unit` g or pcs, `added` date, `ready`, `note`), processed orgfin and kcal ids, `last_sync`. Written only by `pantry.py apply`.
- `log.jsonl` — every applied operation with a timestamp.
- `last_message.md` — the last cron message; gives the bot session context when the owner replies.
- `day_message.md` — Saturday's menu written by the Friday `weekly` run, sent before the weekly message.
- `paused` — present while the owner has paused the cron menus and the freezer reminder (one line: date and his words); deleting it resumes. Read by [`pantry.sh`](../scripts/pantry.md) and [`thaw-reminder.sh`](../scripts/thaw-reminder.md).
- `pins.json` — per local date, the owner's pinned meals (`meal`, `text`, `at`); past dates are pruned on the next `pin`. Written by `pantry.py pin` in sessions, read by every cron run.
- `thaw.json` — per local date, whether the freezer step was confirmed (`done`) or what is `left`, kept for 30 days; written by `pantry.py thaw-done`, read by [`thaw-reminder.sh`](../scripts/thaw-reminder.md).
- `tables.json` — the source of the last 30 blocks printed by `pantry.py table` or `menu-table`, keyed by the rendered text; `email` and `tg-images` use it to draw HTML tables.

Friday-evening week: `weekly` runs on Friday at 20:00 local in place of that day's `tomorrow`, closes the old week and plans Saturday to Friday, writing Saturday both into the week plan and as tomorrow's menu (`Day menu.md`), so the day menu and the week plan cannot drift apart. A Saturday menu the owner already went over in a session is kept.

Week menu archive (`$GINARR_VAULT_ROOT/wiki/entities/food/_data/menus/`): the Friday-night run first rebuilds the old week's days from the diary and saves it as `<week start> fact.md`, then writes the new plan and saves it as `<week start> plan.md`. Midweek edits to the live plan are not logged; the plan/fact pair shows what changed. Data for future planning, not an owner-facing view; listed in the Archive tier of the `food` topic.

Owner-facing files in the main vault (`$OBSIDIAN_VAULT`, default `~/vault`):

- `_Dashboard/Week menu.md` — the current week plan, rewritten by the Friday-night run, read by the evening run. Each day has `- **Breakfast:** ...` lines in the fixed label order (Breakfast, Snack, Home snack, Lunch, Dinner, Cook, Thaw, then Buy) and a `menu-table` block with grams and K/F/C/P per dish, per meal and for the day; the evening run refreshes today's block from the diary and tomorrow's from its menu. The week plan is a draft for the evening run: when tomorrow copied from it lands clearly above the kcal target, the run cuts portions (most kcal per gram of protein lost first) and writes the cut back into the plan, instead of sending the day with a note; a small overage of a few dozen kcal is left alone, and fixed dishes from the food notes are never cut nor enlarged. Piece goods (sausages, burgers, bars) are planned in whole pieces from the stock note, and an odd count is split unevenly across meals rather than into equal gram halves. An item the plan needs but the stock lacks gets a `Buy:` line on the day it is bought, with what to do on arrival; `Thaw:` names only freezer stock, because the freezer reminder nags from it. No activity is planned unless the owner named it for that day. No food appears twice in one day apart from the exceptions the food notes name.
- `_Dashboard/Day menu.md` — the menu for one day, rewritten every evening at 20:00 local for the next day, and read through that day.
- `_Lists/Stock.md` — read-only view of the stock, one table per place (`## Fridge`, `## Freezer`, `## Pantry`; the place is the first storage word in the item's note, with aliases such as `on the counter` or `cupboard` counting as the pantry; snack bars (`snack bar ...`, `protein bar ...`) and seasonings plus supplements (`seasoning`, `spice`, `psyllium`, `protein powder`) get their own `## Snack bars` and `## Seasonings and supplements` tables after the pantry, matched by item-name prefix in `KINDS`; an item whose note names no place lands in a trailing `Location not given` section). Each table is sorted oldest first, with the purchase date as DD.MM so the column does not wrap, and re-rendered by `pantry.py apply` on every call; the vault viewer does not show JSON, so this is what the owner sees. Lives next to the shopping list so it is one tap away.
- `_Lists/Shops.md` — the owner's shop directory: `## <shop>` headings, `- <item>` lines; supermarkets are one `Supermarket` section. Edited by the owner (or by the assistant on his yes); read by `buy` to group the shopping list.
- `_Lists/Shopping.md` (`$SHOPPING_FILE`) — the one shopping list, shared with [`briefing`](briefing.md) and [`watch`](watch.md). The owner's own flat checkbox list; pantry merges food items into it with `pantry.py buy` (Friday night: everything up to the midweek top-up; the evening run: whatever the next day needs and the stock lacks, which is how the Wednesday top-up arrives on Tuesday evening), never rewrites a line's wording beyond its own items, regroups it by shop after each call (one `## <shop>` section per shop of `Shops.md` in directory order, open lines first, unmatched items under `## Supermarket`, `## Anywhere` only when the directory has no such shop; item matching is by the longest run of name words, a word matching its plural), and never removes a line, even one the plan stopped needing; every food item carries a quantity, updated when the plan's need changes. Ticks are not read back into the stock.

## Menu format

Tomorrow's menu is one fixed-width block, rows at most 25 characters (a phone wraps a code block after ~25), names written in full (what fits shares the numbers line, the rest of the name goes on the line below: clipped stubs are unreadable in the archive), the `---` / `===` rules as wide as the table, the day total as two unaligned lines under it, the same in the vault, Telegram and chat: per item grams and K, F, C, P (kcal, fat, carbs, protein) in food-label order; salad ingredients listed one per line under a `salad:` sub-header at the end of the meal; a subtotal (`total`) under each meal and a `DAY TOTAL` at the end, both including the summed weight in grams. Meal headers are `BREAKFAST`, `SNACK`, `HOME SNACK`, `MAIN MEAL` (`lunch` in the plan) and `EVENING` (`dinner` in the plan). A last column `Fb` shows fibre in grams (item field `fb`, values per 100 g from the main-vault note `Food/Fibre.md`; the Kkal Tracker ingredient list carries the same values and must stay in agreement with the note); it is optional, so menus without it render as before, and it round-trips through the text fence and the hidden data section (`| Fb N` before the group). `pantry.py menu-table` renders it so the columns never drift; the agent only supplies the numbers. Telegram and email get it as a picture / HTML table with one line per food, and both `Day menu.md` and `Week menu.md` show pictures from `md-pictures` (`_Dashboard/_img/`, one per day in the week plan, named by date), with the numbers kept as plain Markdown lists in one hidden data section at the end of the note (`## Menu data for Ginarr`).

The weekly message uses the same 30-character width for its stock, plan and shopping list, rendered by `pantry.py table`, styled HTML tables in email and the same HTML as an album of images in Telegram, with the monospace text as the Telegram fallback. The plan goes by day: a day header, meals and prep steps indented under it, a blank line between days. The shopping list block mirrors it (shop sections as headers, items indented) and shows what the run put on `Shopping.md`. Each day lists only `breakfast`, `snack`, `home snack`, `lunch`, `dinner`, `cook`, `thaw`, always in that order: `table` takes an `order` list, sorts the rows under each header by it and rejects any other label. `table` also supports header rows, blank rows, an indent and per-column alignment.

Parsed keywords are fixed English whatever language the prose is written in: the plan labels above, the `Thaw:` step, the menu-table headers, and the storage words in stock notes (`fridge`, `freezer`, `pantry`).

## Food knowledge

Same sources as [`meal-pick`](meal-pick.md): `wiki/topics/food.md` notes (including the owner's default day and fixed dishes), `Food/Preferences.md` (no-list and pairing rules, both hard, also for kcal top-ups), `Food/Storage.md` (shelf life), `Food/Yields.md` (edible yield, gross to net; the skill appends every new weighing there), `Food/Fibre.md` (fibre per 100 g), `Food/Snack bars.md` (label macros and prices of snack bars), `Food/Recipes/` (liked dishes, offered when their ingredients are in stock), targets from `wiki/topics/fitness.md`.

## Dependencies

- `python3` (stdlib).
- Kkal Tracker (the owner's self-hosted calorie tracker): `KCAL_API_URL` (default `https://kcal.example.com`) and `KCAL_API_KEY`, from the environment or `.claude/.env`.
- orgfin.run through the synced `orgfin-finance` client skill.
- Mail: `GINARR_MAIL_ADDRESS` (owner to himself, default `owner@example.com`), `GINARR_SMTP_HOST` (default `smtp.gmail.com`, port 465), password from `pass show email/<address>` (an app password, the same entry [`send_mail.py`](../scripts/send_mail.md) uses).
- Headless Chromium for the pictures (the Playwright `headless_shell` under `~/.cache/ms-playwright/` first, the system `chromium-browser` as fallback; the snap build cannot write to hidden directories).
- `OWNER_TZ` (default `Europe/Berlin`) for local days; `OBSIDIAN_VAULT` / `SHOPPING_FILE` for the main-vault notes.
