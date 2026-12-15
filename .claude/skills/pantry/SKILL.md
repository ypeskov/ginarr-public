---
name: pantry
description: >
  Keep a running pantry of what is in the owner's fridge and cupboard (in from
  grocery receipts in orgfin, out from raw weights in the Kkal Tracker diary,
  fixed by his corrections) and use it for a Friday-night shopping list plus
  week plan, a Sunday nudge, and a menu for tomorrow every evening. Use when the
  user asks "what's in the fridge / what's left", "make a shopping list", "what
  do I need to buy", "plan the food for the week", "what do I eat tomorrow",
  invokes `/pantry [sync|show|weekly|sunday|tomorrow]`, or corrects the stock in
  reply to a pantry message: "no cucumbers left", "someone finished the
  chicken", "threw the fish out", "there's still half a kilo of rice",
  "leftovers: ...", or confirms the freezer reminder: "taken out", "took out
  the chicken, the sausages not yet". Also run it right after a meal is logged
  in a session (kkal-tracker-food-log just returned entry ids), so the stock
  follows the diary immediately. Not for what to eat right now (that is
  meal-pick) and not for logging food (kkal-tracker-food-log).
compatibility: Requires python3, KCAL_API_KEY (Kkal Tracker API key) and KCAL_API_URL, the orgfin-finance client skill (orgfin.run), and the Auto-Wiki vault at $GINARR_VAULT_ROOT
allowed-tools: Bash(python3 *) Read Write
metadata:
  author: ginarr
  version: "2.0"
---

# pantry

The stock is an estimate, not a fact. It drifts (waste, food eaten by other people in the household, receipts not photographed, meals not logged) and the owner corrects it. Every message built from it says "by my data", never "you have".

State: `$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/`: `state.json` (stock and processed ids, written only by the script), `log.jsonl` (every applied operation), `last_message.md` (the last message sent by cron, so a reply in the bot session has context). The owner's read-only view of the stock is `$OBSIDIAN_VAULT/_Lists/Stock.md` (next to the shopping list `Shopping.md`, so he can glance at it without digging into Auto-Wiki), re-rendered by the script on every `apply` and never edited by hand. It has one table per place: fridge, freezer, pantry, plus separate tables for snack bars and for seasonings and supplements (by item-name prefix, `KINDS` in the script), read from the first storage word in each item's `note`, so every `add` and `set` note starts with the place (`fridge; ...`); moving an item (out of the freezer) means rewriting that word.

Menus for the owner live in the main vault, not in Auto-Wiki: `$OBSIDIAN_VAULT/_Dashboard/Week menu.md` (this week's plan, written by `weekly`, read by `tomorrow`), and `$OBSIDIAN_VAULT/_Dashboard/Day menu.md` (rewritten every evening by `tomorrow` for the next day, and read through that day, which is why it is not called "tomorrow"). Both are whole-file rewrites in Markdown, written in the owner's language, headed by the date range or day they cover and the date they were written. The owner reads them in his vault viewer; the Telegram message is the short form of the same content. Tomorrow's menu uses the same fixed-width table in both (see Menu table).

Parsed keywords are fixed and English whatever language the prose is in: the plan labels (`breakfast`, `snack`, `home snack`, `lunch`, `dinner`, `cook`, `thaw`), the week-plan step `- **Thaw:** ...` that the freezer reminder reads, the menu-table headers, and the storage words in stock notes.

**One shopping list** (two lists and per-day sections proved hard to follow): `$OBSIDIAN_VAULT/_Lists/Shopping.md` (`$SHOPPING_FILE` overrides it), the owner's own checkbox list, which he keeps and ticks in the shop, and which the `briefing` and `watch` skills read too. Pantry never rewrites it and never writes a separate plan list. Every food item the plan needs goes in through the script, which merges by product name and leaves everything else alone:

```bash
python3 scripts/pantry.py buy add "cucumbers, 7 pcs" "cottage cheese 2%, 2 packs of 200 g"
python3 scripts/pantry.py buy replace "sour cream 15%" "sour cream Acme 15%, 1 tub 300 g"
python3 scripts/pantry.py buy tick "cucumbers"     # bought (a receipt line matched)
python3 scripts/pantry.py buy group               # only regroup by shop
```

The list is grouped by shop: after every `buy` call the script rewrites it as one `## <shop>` section per shop from the owner's directory `_Lists/Shops.md` (`##` = shop, `-` = item name start; supermarkets are one `Supermarket` section), open lines before ticked ones, anything unmatched under `## Supermarket` (a bottom catch-all section gets scrolled past and its items forgotten; an `## Anywhere` section appears only if the directory has no `Supermarket`). Lines are only moved, never dropped; `##` headings in the list are the script's own and are rebuilt each time, so the owner keeps none of his own there. **New items without a shop:** whenever receipts are read (`pending` purchases in a sync, or a receipt the owner hands over in a session), run `python3 scripts/pantry.py shop-check "<name>" ...` on every bought item, food or not, with a short everyday name (`sour cream`, not the receipt's full product string). Each name it prints is new: offer in one line to bind it to the receipt's shop (`New without a shop: dill, sponges. Bind to Supermarket?`), mapping supermarket chains to `Supermarket` and specialist shops to their own section. On his yes, add `- <name>` under that section of `Shops.md` (a new `##` section for a new shop) and run `buy group`. Never bind without asking: one receipt does not make a habit. A cron run puts the same line at the end of its message. Deadlines on a line are calendar dates (`needed Sun 15.11`, `by 20.11`), never `today` / `tomorrow`: the list is read on other days. When the owner says where he buys something, add it to the directory, not to the list line. **Ask what you do not know:** `buy add` prints `no shop: <item>` for every item no shop claims. Each one is a question, never a silent default: ask in one line where he buys it (`Not sure where to get: vitamin D. Pharmacy?`, a guess is fine only as the question's suggestion), and on his answer add the stem to `Shops.md` and run `buy group`. The line stays under `Supermarket` until then. A cron run puts the question at the end of its message.

- `add`: the script matches nothing by itself. Only an exactly equal product name (the text before the first comma) reuses a line: it is replaced with the new text and unticked; anything else is appended. So read `Shopping.md` before every `buy add` and decide yourself whether the product is already there under another name (`sour cream 15%` and `sour cream Acme 15%`, `butter` and `butter 82%`): if it is, call `buy add` with that line's exact name, or `buy replace "<old name>" "<new text>"` to rename it; `tick` also takes the exact name. (A prefix matcher once missed a renamed line and a duplicate appeared next to a ticked one; exact names plus the agent's judgement replaced it.) One item per argument: `<full product name>, <qty>`, optionally a short note after the quantity (`, for the freezer`). No day sections, no shop-section headers, no dates in the text: the list is read as one flat list.
- Always with a quantity: whenever the plan needs something to be bought, its line says how much, and when the need changes (more, or less, also on a line he wrote himself as a bare "cucumbers"), `add` it again with the new quantity.
- Never delete anything from the list: the owner deletes lines himself, so an item the plan stopped needing stays where it is. The script has no remove command on purpose. `tick` is only for things actually bought.

The script is `scripts/pantry.py` (run from this skill's directory). JSON always goes in through a quoted heredoc.

## Food rules (read before any plan or menu)

The same sources as `meal-pick`, never restated from memory:

- `$GINARR_VAULT_ROOT/wiki/topics/food.md` § `Topic-specific notes`: normative, including the owner's default day (which meals, when, which is the main one) and fixed dishes.
- `$OBSIDIAN_VAULT/Food/Preferences.md`: the hard no-list. Nothing on it is suggested or put on a shopping list. Its pairing rules (e.g. "no cheese with rice") are just as hard: check every meal against them, including the items added later to top a day up to the kcal target.
- `$OBSIDIAN_VAULT/Food/Storage.md`: shelf life; drives "eat first" and what a prep batch can survive.
- `$OBSIDIAN_VAULT/Food/Yields.md`: edible yield per product (gross to net: fish with bones or skin, fruit with peel, frozen shrimp glaze, meat after stewing, grain after cooking). The only place yields live: a yield kept in a stock note dies with the item.
- `$OBSIDIAN_VAULT/Food/Fibre.md`: fibre in g per 100 g of the logged state, with sources. The Kkal Tracker ingredient list stores fibre too; every menu item's `fb` comes from this note (bars from the label column of `Snack bars.md`), and the tracker's values must agree with it. Animal products and fats are 0. A food not in the note: add a row with a source or a named estimate first, and set the same value on the tracker ingredient.
- `$OBSIDIAN_VAULT/Food/Snack bars.md`: label macros per bar, prices and which to buy. Use it for snack lines and shopping lists instead of asking for label photos; a bar not listed there is the only one to ask about.
- `$OBSIDIAN_VAULT/Food/Recipes/`: dishes he cooked and liked, one file each (`index.md` lists them). Put them into week plans and tomorrow's menu when their ingredients are in stock.
- Daily kcal and protein targets: `wiki/topics/fitness.md` § `Topic-specific notes`.

## Inventory and questions

- Before asking about a product or suggesting one, check it against `Preferences.md` (the no-list and the short list of things he does eat). Asking about a food he never eats is the failure this rule exists for.
- Stock inventory with the owner (photos of the fridge or shelves): one question per message, never a list; he answers from his phone.
- Not tracked at all: drinks, cooking oils, sugar, sauces, spices, and anything the food notes mark as "not tracked" (e.g. home-made pickles he eats on their own anyway): never added to the stock and never planned. Fresh vegetables bought for home pickling are consumed from the stock when he says they went into the jar. Long-lasting bulk items he has plenty of (a fibre supplement, a spice mix) are kept as one `pcs` with the note "do not rebuy" and never go on a list.
- Weights from photos of a scale include the container. Subtract a stated or estimated tare and say the estimate in the note ("tare estimated ~150, weigh when empty").

## sync (first step of every mode)

This includes every rebuild of a message or menu, even a format-only redo or a resend: run `pending` and `show` and take every number from the current state. `last_message.md` and an earlier draft are never a source (a reformatted message once went out with a fish weight copied from the morning draft while the stock said a third of it).

1. `python3 scripts/pantry.py pending` prints the stock, grocery transactions not yet processed, and diary entries not yet processed.
2. Turn them into operations:
   - **Purchase with item lines in `notes`** (a photographed receipt): one `add` per food line, quantity in grams (kg × 1000) or `pcs`, a canonical name in the singular-generic form the diary uses ("cucumber", "cherry tomato", "cottage cheese 2%", "smoked ham"). Set `"ready": true` for things eaten as is (cured, cooked-smoked, dairy), `false` for raw meat and fish. Skip drinks, bags, non-food.
   - **Purchase without item lines** (a bare "Vegetables 22.72"): no `add`. Put it in the message's question list for the owner ("22.72 on vegetables on 05.10: what was it?"). Never invent contents from the amount.
   - **Diary entry**: `consume` the matching stock item by its weight. Diary weights are raw. Fish with bones is stocked gross but logged net: consume the diary weight divided by the product's yield from `Yields.md` (the item's note may repeat it), unless the owner named the gross weight (see After logging food). Exception: grains logged cooked (rice, bulgur, buckwheat); when the owner says he cooked some, `consume` the dry weight from the dry item and `add` a cooked item ("rice cooked", `ready: true`, fridge shelf life), then diary entries consume the cooked item. The same goes for meat and fish cooked as a batch: when he cooks a whole piece or several at once (stews two chicken legs, roasts all the steaks), `consume` the full raw weight that went into the pot and `add` the cooked portions as their own item ("chicken leg stewed", `ready: true`, `pcs` or grams, fridge shelf life), and later diary entries consume the cooked item. The raw consume and the cooked `add` go in the same `apply`: adding the cooked portion without consuming its raw weight counts it twice, and the raw phantom then gets planned again. No match in stock (restaurant, a trip, something bought without a receipt) means no operation; that is normal, not an error.
3. Apply with every processed id marked seen, including the ones that produced no operation, so they are not offered again:

```bash
python3 scripts/pantry.py apply <<'EOF'
{"ops": [{"op": "add", "item": "cucumber", "qty": 788, "unit": "g", "ready": true, "note": "fridge", "source": "orgfin:101"},
         {"op": "consume", "item": "cucumber", "qty": 150, "unit": "g", "source": "kcal:201"}],
 "seen": {"orgfin": [101, 102], "kcal": [201, 202]}}
EOF
```

`set` overwrites a quantity (owner correction), `remove` drops an item (gone, thrown out). `note` is free text kept on the item, starting with the place ("fridge; opened 08.10", "freezer"). A frozen item gets a note starting with `freezer` and its own shelf-life logic.

## Keeping everything in sync (every path)

The files agree with each other and with the stock no matter how a change arrived: this chat, the bot session, a meal just logged, an owner correction, or a cron run. The 20:00 run (`tomorrow`, on Friday `weekly`) is the daily sync and the backstop for anything logged elsewhere.

What is what:

- **Truth:** the stock (`state.json`, read through `pending` / `show`), the week plan (`_Dashboard/Week menu.md`), the food items pantry put on the shopping list `_Lists/Shopping.md` (the rest of that list is the owner's).
- **Views, never edited on their own:** `_Lists/Stock.md` (the script), `_Dashboard/Day menu.md`, `last_message.md` and the Telegram / email message built from it.

After every sync that applied operations, and after every plan or list change, run this reconcile before replying or finishing:

1. **Stock against the plan.** For each remaining day of the week plan, check that what it uses is still in stock in roughly the needed amount or is on the list. If something was eaten early, thrown out, ran out, or the owner changed his mind, move or replace it by the food rules and the eat-first order. A meal eaten off-plan changes nothing unless it used something planned for later.
2. **Stock against the list.** A receipt line that matches an open list item ticks it (`buy tick`). Something the plan needs before the next 20:00 run that is not in stock goes on the list with its quantity (`buy add`), and a changed need re-adds the item with the new quantity. Nothing is removed, even when the plan no longer needs it; the owner deletes lines himself. Other ticks stay as they are.
3. **Write the changed files whole,** from the current state, in their standard layouts: the week plan (see weekly step 3) and `Day menu.md` if the day it covers changed (re-render with `menu-table`; after a logged meal that is today, see After logging food). An unchanged file is not touched.
4. **Telegram.** A cron run sends its own message. In a session where the owner is going over the weekly message, every rebuild is resent with `pantry.sh weekly --send-only` after `last_message.md` is rebuilt from the current state, and the superseded message is deleted with `pantry.sh delete <ids>` (ids in `.claude/scripts/logs/pantry.log`). A stray correction at another time does not resend: the files change and the chat or bot reply says so.
5. **Say it in one line:** what moved in the plan and what changed on the list ("salmon eaten today, Monday breakfast is now ham"). Nothing changed, no line.

The `tomorrow` cron follows the same rule the other way: if tomorrow's menu has to differ from the week plan (stock thin, an item gone), the week plan gets the change too, so the two never disagree.

## After saving a receipt (any session)

A grocery receipt just written to orgfin (in any session or the bot) goes into the stock in the same turn, not at 20:00: the owner expects a purchase to land in orgfin and the stock at once, with the cron only as the backstop. Run `pending`, turn the new purchases into `add` ops by the sync rules (also any other pending purchase or diary entry it shows), `apply` with their ids seen, reconcile (see Keeping everything in sync), and say in the one-line confirmation that the stock is updated. An item whose weight the receipt does not give is added in `pcs` with a note; ask for the weight in the same line.

## After logging food (any session)

When a meal has just been logged through `kkal-tracker-food-log`, run sync right away instead of leaving it to the evening cron; the cron stays as the backstop for meals logged elsewhere (the website, a phone session).

- If the owner gave a gross weight for an item ("67 g of fish, 94 gross"), consume the gross weight directly with the entry as `source` and skip the yield division; the yield from `Yields.md` is only a fallback for when the gross weight is unknown. A gross weight he only guesses ("with the peel maybe 170 g") is not a weighed one: when the product has a measured yield in the table, consume net / yield instead, and say so in the confirmation; the guess wins only over an estimated yield or none.
- Every weighed gross/net pair (gross and net both given, or skin and bones weighed) goes into `Yields.md` the same turn: a dated line under `Measurements`, then the table's yield recomputed from all measurements of that product (a new product gets a new row; an estimate is replaced by the first measurement). Bump `updated:` and say in the one-line confirmation that the yield was updated.
- Mark the logged entry ids as seen in the same `apply`, so the next sync does not consume them again.
- Confirm in one line what left the stock and what remains ("by my data"). No ops (nothing in stock matches) means no line.
- Rebuild today's `menu-table` block from the full day's diary, every entry including drinks and repeats (a second coffee, a glass of kefir after the gym), one row per diary entry exactly as the tracker has them: two coffees are two rows, never merged into one `×2` row; each entry goes under the meal its `meal_datetime` falls in and the rows follow the diary's time order, so a late-morning coffee sits in the snack, not at the top of breakfast; the same goes for planned pieces, two bars are two rows. Write it under today's day in `Week menu.md` and into `Day menu.md` when that file covers today. Prose lines are not enough: a meal mentioned only in the text and missing from the table is the failure this step exists for. If the logged food pushes the day clearly over the kcal target, trim today's remaining planned meals the same way `tomorrow` does and say so in the one-line confirmation; a small overage stays as it is (see `tomorrow` step 4).
- Then reconcile (see Keeping everything in sync): eating tomorrow's planned item today moves the plan and maybe the list.

## Owner corrections (bot session, any time)

A decision about a future day's meal is pinned first (see Owner decisions). When he replies to a pantry message or volunteers stock facts: read `last_message.md` for context, translate what he said into `set` / `remove` / `add` / `consume` ops, apply with an empty `seen`, confirm in one line what changed, and reconcile (see Keeping everything in sync). If the correction affects the current plan or list (the planned fish is gone), say so and give the adjusted item, not the whole message again. Answers to the purchase questions ("on Wednesday I bought cucumbers and peppers") become `add` ops dated as he says (`"added": "YYYY-MM-DD"`, accepted on `add` and `set`).

## Freezer reminder (bot session, any time)

**Pause.** "Pause the menus / reminders" (no shopping done, away): create `$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/paused` (one line: date and his words). Cron menus and the freezer reminder stop; explicit `pantry.sh <mode>` and in-session commands still work. "Unpause" / "bring the menus back": delete the file. The briefing is not affected.

On a day whose week plan has a `Thaw:` step, `thaw-reminder.sh` nags the owner on Telegram from 17:00 local every half hour until he confirms. It runs no agent: `python3 scripts/pantry.py thaw` prints what is still to take out today, from the plan's `Thaw:` line or the remainder he named, and prints nothing once the step is done. The reminder itself is not visible in the bot session, so "taken out" with no other context means this.

- "taken out" (all of it) → `python3 scripts/pantry.py thaw-done`.
- Only part of it ("took out the chicken, not the sausages") → `python3 scripts/pantry.py thaw-done --left "sausages"`; the reminder carries on with what is left.
- Then move what he took out from the freezer to the fridge in the stock: a `set` with the same `qty` and the note rewritten from "freezer" to "fridge, thawed DD.MM" (rest of the note kept). Confirm in one line ("ok, the chicken is in the fridge now").
- Not taken out at all and he wants it moved to another day: change the week plan (reconcile, see Keeping everything in sync); the reminder follows the plan.

## Owner decisions (pins)

What the owner decides in a session about a future day's meal is final for the cron. A run that read the plan a minute before a session changed it would otherwise rewrite his decision. So every such decision is pinned the moment it is made, before the plan file is edited:

```bash
python3 scripts/pantry.py pin 2026-12-01 lunch "pork steak (1 of 3, open the vacuum pack); salad"
python3 scripts/pantry.py pin 2026-12-01 lunch          # no text: drop the pin
python3 scripts/pantry.py pins                          # active pins, today and later
```

Meals are the plan labels (`breakfast`, `snack`, `home snack`, `lunch`, `dinner`, `cook`, `thaw`). Pin only what he decided or confirmed, in his words with the amounts; a knock-on change Ginarr proposes is pinned only after his yes.

Every cron run (`tomorrow`, `weekly`) reads `pins` at the start and again right before writing any file, and a pinned meal goes into the plan and the menu exactly as pinned: no swapped dish, no changed portion, no trimming (trim other meals to meet the kcal target, or ship the day above it with one line saying so). If the stock makes a pinned meal impossible (the item is gone), keep it and put one question at the end of the message instead of replacing it. Unpinned meals of the same day follow the usual rules but must not conflict with the pinned ones (no same food twice a day). A session that changes a pinned meal again re-pins it.

## weekly (cron, Friday 20:00 local)

Takes Friday's 20:00 slot in place of `tomorrow`: one evening message with tomorrow's menu and the week. This run closes the week and plans the next one, Saturday to Friday, and Saturday is both the first day of the plan and tomorrow's menu, so the day menu and the week plan never disagree (a plan written on Saturday morning used to leave Saturday itself nearly empty).

1. sync, then `pins` (see Owner decisions).
   - Close the old week before anything overwrites it: rebuild every day of `Week menu.md` that is not yet rebuilt (today, Friday, at least) from the diary, then `python3 scripts/pantry.py archive-week fact`. It copies the file to `$GINARR_VAULT_ROOT/wiki/entities/food/_data/menus/<week start> fact.md` and never overwrites an existing copy. The archive is data for future planning, not for the owner: read it when planning to see what he actually ate and what kept getting swapped out.
2. `python3 scripts/pantry.py rhythm --days 90`: how often each grocery category is bought and what he actually eats repeatedly. Use it for staples ("cucumber 28 days of 90" means it is on every list unless stock covers it).
3. Plan the week from tomorrow, Saturday, to Friday and write it to `_Dashboard/Week menu.md`, always as a whole-file rewrite, never patched line by line, and in the same day-by-day layout as the message: `## Sat 10.10` per day, then `- **Breakfast:** ...` lines with the same labels and order as the plan table (Breakfast, Snack, Home snack, Lunch, Dinner, Cook, Thaw), then, under each day's lines, that day's `menu-table` block in a ``` fence (grams, K, F, C, P per dish, `total` per meal, `DAY TOTAL`, so he sees what each dish, meal and day comes to; values from the Kkal Tracker ingredient list or the stock note, estimates named once in the header line; a day already past or under way is rebuilt from the diary), then `## Every day` (salad, default snack, cooking rule, approximate kcal/protein) and `## Why this order` (what goes first and why). The shopping list lives only in `_Lists/Shopping.md`, linked from the top as `[[Shopping]]`; the menu file does not repeat it (a patched prose copy once drifted from the plan sent to Telegram).
   - 2-3 base dishes cooked on Saturday or Sunday in batches that survive to Wednesday or Thursday (shelf life from `Storage.md`); stock that spoils first goes in first.
   - Eat-first order: opened, cut or out-of-brine items (cured fish, a started ham, an open tub) go before anything in a sealed package; a sealed pack waits until its use-by date, which is read from the note or asked, never guessed (an invented "the mince won't wait" once pushed opened items back and sealed ones forward).
   - Count pieces, not only grams: sausages, burgers, bars and other piece goods are planned in whole pieces, read from the stock note or asked. An odd count is split unevenly (5 sausages: 3 on one day, 2 on the next), never as equal gram halves.
   - Sides rotate between the starches in stock (potatoes, pasta, a grain); no side on more than two days in a row while the others are in stock, started packs first (a plan with potatoes five days running while a pasta stock sat untouched is the failure).
   - Sides the food notes mark as "cook fresh" (e.g. pasta, potatoes) are never batch-cooked: they are cooked on the day they are eaten, and a `cook` row for them appears only on a day where the same day's meals use them. A grain the notes mark as "batch only" (always cooked for 3-4 servings, never for one) is the exception: plan one `cook` row for the whole batch and spread the leftover over the next days, one serving a day.
   - The owner's day comes from the food topic notes and maps onto the fixed labels. Example layout: breakfast at home is the main and largest meal; `snack` at work on office days (a snack bar from `Snack bars.md`); `home snack` once he is home (a small sandwich); one meal mid-afternoon that is lunch and dinner in one (`lunch`), second in size; then something light in the evening (`dinner`). Protein powder is never a snack, only a protein top-up on a day that falls short (it goes under `dinner`). Three full meals rarely happen, so never plan both `lunch` and `dinner` as full meals. Breakfast and `lunch` at the level "batch A + a side", not a recipe per meal; `dinner` follows the food-topic evening rules. Prep steps go on the day they happen (`cook`, `thaw`; see List tables).
   - Rough daily kcal and protein against the targets, labelled approximate.
   - Fixed side dishes from the food notes (e.g. a fresh salad with breakfast and with `lunch`) are planned from vegetables in stock or on that day's `Buy:` line, counted in pieces when they are piece goods, and bought for at least two days at a time. A salad is whatever vegetable there is, never fitted to a gram target. The diary gets the trimmed weight, the stock the whole weight: consume the diary weight divided by the yield from `Yields.md`. Pickled vegetables never go into a fresh salad; if he eats them, they are a separate row of the meal.
   - No food twice in one day: a side, a meat or a dish eaten at breakfast does not come back at `lunch` or `dinner` the same day, including leftovers moved to use them up; move them to the next day instead. Exceptions are only the ones the food notes name (the daily salad, a favourite he asked to repeat); a favourite that is not the healthiest choice still is not planned every day or used to top a day up.
   - Never plan an activity (gym, pool) the owner did not name for that day, and never hang a meal on one ("kefir after the gym"): there is no fixed schedule to read it from.
   - Midweek top-up: fresh produce for the second half of the week is planned as `Buy:` lines on the days that need it (Wednesday, as a rule); it reaches the shopping list through the evening `tomorrow` run the day before, not on Friday, so the list never holds things that would spoil before they are eaten.
   - Saturday is tomorrow's menu: plan it by the `tomorrow` rules (steps 4-5 there: kcal target, trimming, `Buy:` / `From freezer:` lines) and write it both under `## Sat` here and to `Day menu.md`, so the two files agree. If `Day menu.md` already covers Saturday (the owner went over it in a session, or this is a manual rerun), keep it as it is, every meal line and its `menu-table` block, and change it only where the stock changed since; then rewrite both files the same way.
   - Bought vs taken out: anything a day uses that is not in the stock gets a `- **Buy:** ...` line on the day it has to be bought (after `Thaw:` in the week file; a `Buy:` line under the block in `Day menu.md`), saying what to do with it on arrival (half to the fridge, half to the freezer). `Thaw:` names only items already in the freezer stock: `thaw-reminder.sh` nags from that line, so a not-yet-bought item there sends him to the freezer for something that is not in it. The Telegram plan table keeps its labels; the shopping list covers the buying there.
   - Once the new plan is written, `python3 scripts/pantry.py archive-week plan` saves it as `<week start> plan.md` next to last week's `fact`. Later edits during the week do not touch the copy.
4. Shopping list: what the plan needs up to the midweek top-up minus stock, plus staples by rhythm, with quantities. Nothing from the no-list. Put it on the one list with `buy add` (see One shopping list), full product names, one call with all items. Ticks are the owner's; they are not read back into the stock, which still comes in from receipts.
5. Saturday's menu message: write it to `$GINARR_VAULT_ROOT/wiki/entities/food/_data/pantry/day_message.md` exactly as `tomorrow` would write its message (first line "Menu for tomorrow, Sat DD.MM", the `menu-table` block, the `Buy:` / `From freezer:` / `Eat first:` lines). The wrapper sends it before the weekly message, so the owner gets tomorrow's menu at 20:00 as on every other evening.
6. Message (see Output): stock as I see it (oldest first, "by my data"), open questions on unexplained purchases, the plan, the list. Stock, plan and list are three fixed-width tables built with `table` (see List tables), each in its own ``` fence; questions and the closing line stay plain. Ask him to correct the stock in a reply. The wrapper sends this message to Telegram and by email; both get the same file, so write it once.

## sunday (cron, Sunday 09:00 local)

The shell wrapper only runs this when Saturday had no real grocery run. Message: one or two lines, "shopping today? the list in Shopping still stands", plus at most three items that changed since (something ran out by the diary).

## tomorrow (cron, 20:00 local, every day except Friday)

1. sync, then `pins` (see Owner decisions).
2. Reconcile (see Keeping everything in sync): the day's diary against the plan and the list, fixing both files before the menu is built.
3. Read `_Dashboard/Week menu.md` (if it covers a past week, ignore it), the stock, and what is already logged today.
   - The cron does not run `tomorrow` on Friday: `weekly` takes that slot and writes Saturday's menu itself (see weekly step 3). A manual `tomorrow` on a Friday plans Saturday as the first day of next week but does not add it to `Week menu.md`, which still holds the closing week until `weekly` archives it.
4. Tomorrow's menu in the owner's day order (see weekly step 3), with grams, from stock first; what must be taken out of the freezer tonight; one line if something has to be bought on the way. Every item the day or the coming days need that is not in the stock goes on that `Buy:` line, never under `From freezer:` (see "Bought vs taken out" in weekly step 3), and onto the shopping list with `buy add` in the same run (this is how the midweek top-up reaches it); the line in the menu is the same items, not a second list. Full macros per item in the order food labels use: kcal, fat, carbs, protein, all approximate. Label values from the stock `note` win; otherwise typical values, and say so once below the table.
   - The day must land inside the kcal target (`wiki/topics/fitness.md`). The week plan is a draft, not a contract: if copying tomorrow from it lands clearly above the target, cut portions until it fits and update the plan to match, never ship it with an "above target" note. Cut the most kcal per gram of protein lost first (a snack bar before jerky, fatty meat before fish), keep protein near its target, and move cut cooked food to the next days instead of dropping it. A small overage (a few dozen kcal) is not trimmed: the numbers are approximate anyway. Fixed dishes the food notes define (e.g. an evening yoghurt with its topping in fixed amounts) are never trimmed and never enlarged either, not even to finish packs before their use-by date: a pack that will not be eaten in time is named in one line instead. The same goes for small, hard-to-measure items (the oil in a salad): cut elsewhere. An unplanned snack logged in a session is never paid for by cutting the evening dishes.
5. Render the table with `menu-table` (see Menu table) and use that block in the Telegram message (the wrapper turns it into a picture), the chat when asked in a session, and under tomorrow's day in `Week menu.md`; rebuild today's block there from the diary. Both vault files show it as a picture (see Menu table, `md-pictures`).
6. If the stock is too thin to make a sensible day, say so plainly and give the shortest buy list for tomorrow.

## Menu table

A fixed-width block at most 25 characters wide, so it fits a phone in Telegram and in a mobile note viewer. Never hand-align it; build it with the script:

```bash
python3 scripts/pantry.py menu-table <<'JSON'
{"meals": [{"name": "BREAKFAST",
            "items": [{"n": "Salmon fillet", "g": 150, "k": 310, "f": 20, "c": 0, "p": 31, "fb": 0}]}]}
JSON
```

- Columns: grams, K (kcal), F (fat), C (carbs), P (protein), Fb. `Fb` is fibre in grams with one decimal (`fb` on each item, from `Food/Fibre.md`), summed per meal and day like the rest; always fill it, 0 for foods without fibre. The column appears only when an item has `fb`, so old archived menus still render, and it widens the text block by 5 characters. Meal headers in capitals, in day order: BREAKFAST, SNACK (work), HOME SNACK, MAIN MEAL (the mid-afternoon meal, `lunch` in the week plan), EVENING (`dinner` in the week plan), a blank line between meals, a dashed line and `total` under each meal (grams summed too, so the meal's total weight shows), a `=` line and the unaligned `DAY TOTAL` lines at the end; the script does all of it.
- Rows are at most 25 characters and the rules (`---`, `===`) end under the protein column, as wide as the table (a phone wraps a code block after ~25). The day total is not aligned: it goes under the `===` rule as two plain lines (`DAY TOTAL 2237 kcal, 2850 g`, `F 137  C 114  P 133`), so its 3- and 4-digit sums do not widen the columns. Names are plain and readable months later in the archive: full words with the brand or kind that tells products apart ("Chicken leg stewed", "Pasta capellini Acme", "Snack bar Acme", "Cottage cheese 2%"), never clipped stubs. As many words as fit the name column (usually 8 characters) share the numbers line and the rest goes on the line below, so start with a short word ("Cheese emmental", "Sausage bratwurst"); a longer first word gets split with a hyphen. The script does the wrapping.
- A salad is never one line: each ingredient is its own item with `"group": "salad"`; the script prints them last in the meal under `salad:`.
- **Picture** (the wrapped monospace block is hard to read): `menu-table` caches its source, so `tg-images` sends the fence to Telegram as a phone-width PNG (one line per food, columns aligned, parenthesised notes small and grey) and `email` draws it as an HTML table; the monospace text is only the fallback. In the vault both menu files show pictures too: write `Day menu.md` and `Week menu.md` with plain fences as always, then, after every write of either file, run `python3 scripts/pantry.py md-pictures "<file>"`. It renders each menu block to `_Dashboard/_img/` (`Day menu.png`; `Week menu <DD.MM>.png` per day, so an archived week keeps its own pictures), puts `![[...png]]` in its place and moves the numbers to one data section at the very end of the note (`## Menu data for Ginarr` inside `%%`, one `### <picture name>` per menu, plain Markdown lists `- MEAL` / `  - name | g g | K | F | C | P | group`; hidden tables between the pictures get in the way, and the numbers are for the agent, so no table formatting). Read the plan's numbers there. It is idempotent: when patching a file, edit that day's list in the data section and rerun it; writing a fresh plain fence under a day also works, it replaces that day's list. `menu-png OUT` renders one day from the JSON directly when only a picture is needed.
- Wrap the output in a ``` fence in the message, the vault files (before `md-pictures`) and the chat. Below the block, plain lines: `Buy: ...`, `From freezer: ...`, `Eat first: ...` (the oldest stock), and one line if values are estimates.

## List tables

The weekly message carries stock, plan and shopping list as tables 30 characters wide like the menu. The email draws each fence as a styled HTML table; Telegram gets the same HTML as an album of images (one per fence) with the plain text as the caption, and the monospace text only as a fallback. Keep the plain text short: the caption limit is 1024 characters. Never hand-align; build them with the script:

```bash
python3 scripts/pantry.py table <<'JSON'
{"blocks": [
  {"title": "STOCK", "cols": ["", "qty", "date"],
   "rows": [["fridge:"], ["rye bread", "305 g", "03.10"], [], ["freezer:"], ["pork neck", "1 kg", "09.10"]],
   "indent": 2},
  {"title": "PLAN", "indent": 2, "align": "ll", "flex": 1,
   "order": ["breakfast", "snack", "home snack", "lunch", "dinner", "cook", "thaw"],
   "rows": [["SAT 10.10"], ["lunch", "chicken stew"], ["dinner", "yoghurt with berries"], ["cook", "chicken stew"], [],
            ["SUN 11.10"], ["breakfast", "burgers + potatoes"], ["lunch", "chicken stew"]]},
  {"title": "BUY", "cols": ["", "qty"], "indent": 2,
   "rows": [["vegetables:"], ["cucumbers", "1.2 kg"], ["cherry tomatoes", "500 g"]]}]}
JSON
```

- The `flex` column (default the first) takes the width the others leave and wraps long text onto continuation lines; keep the other columns short ("~880 g", "03.10", "2 packs").
- A one-cell row is a header printed flush left exactly as given (`freezer:`, `vegetables:`, `SAT 10.10`); an empty row `[]` is a blank line. `indent` shifts every other row right, `align` sets l/r per column.
- The plan goes by day: the day in capitals with its date as a header, then one row per meal or step with `"indent": 2, "align": "ll"`, and a blank row between days. Day and meal must never share a column.
- Day rows are a fixed standard: labels only from `breakfast`, `snack` (at work), `home snack`, `lunch`, `dinner`, `cook`, `thaw`, always in that order (`lunch` is the mid-afternoon main meal, `dinner` the light evening), passed as `"order": ["breakfast", "snack", "home snack", "lunch", "dinner", "cook", "thaw"]` so the script sorts them and rejects anything else. Meals are meals: `cook` is what to cook that day (several items in one row), `thaw` is what to take out of the freezer for the next days and says so ("pork neck and sausages from the freezer"). `snack` only when it differs from the standing line below the table; `cook` and `thaw` only on days that have them. No ad-hoc labels such as `evening`. Salad, the daily snack and the approximate kcal/protein go as one plain line below the fence, not repeated per day.
- The stock goes the same way: `"indent": 2`, every item under a storage header, a blank row between them, in the order `fridge:`, `on the counter:` (only when something lies outside, from the item note), `pantry:`, `freezer:`. No item sits above the first header.
- The shopping list goes the same way: `"indent": 2`, the shop section as a header with a colon (`vegetables:`, `dairy:`), its items indented under it, a blank row between sections. It shows what this run put on `Shopping.md` (all of it in one block); the midweek top-up is a plain line below ("the Wednesday top-up comes with Tuesday's menu"). Short names so nothing wraps ("shrimp frozen", "tuna in water").
- Keep names short so rows stay on one line ("mackerel cured", "pork neck thawed"). Comments ("check it is still good", "stew today") never go into a cell: they wrap the row into noise. Put them as one plain line below the fence.

## Output

Interactive (owner asked in a session): answer in the chat.

Cron (`--cron` in the arguments): write the message to `last_message.md` and print nothing else that matters; for weekly and tomorrow the wrapper first emails the file (`pantry.py email`: subject from the first line; each fence printed by `table` becomes real HTML tables, drawn from the source `table` cached in `tables.json`, so paste its output into the fence unchanged and use one `table` call per fence; other fences stay monospace `<pre>`), then sends it to Telegram: table fences as an album of images (`pantry.py tg-images`) with the plain text as the caption, or, when there are no cached tables or the images fail, as HTML, turning ``` fenced blocks into monospace `<pre>` (`pantry.py tg-html`), and falls back to plain text if Telegram rejects it. Constraints for the message:

- The owner's language, plain text apart from ``` fences (the menu and list tables); no other Markdown syntax (it is not rendered). Simple "- " lines are fine for lists.
- Under 3500 characters. Weekly is the longest; tomorrow is the table plus a few lines.
- First line says what this is ("Shopping for the week", "Menu for tomorrow, Fri 10.10").
- An empty file means "send nothing"; use it only when there is genuinely nothing to say.

If a fetch fails, sync is skipped and the message says in one line that the stock is from `last_sync` and may be stale. Do not stop.

## Do not

- Do not log meals or create orgfin transactions. Read only, except the pantry state.
- Do not edit `state.json` by hand; all changes go through `apply` so the log stays complete.
- Do not present the estimate as certain or argue with the owner's correction; his word wins.
