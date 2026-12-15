---
name: meal-pick
description: >
  Pick what the owner should eat right now (or plan the day on request) from
  what is actually in his fridge, his food likes and hard no-gos, and what is
  already logged today in the Kkal Tracker. Use whenever the user asks what to
  eat or cook: "what should I eat", "what's for breakfast / lunch / dinner",
  "what should I cook", "I have X and Y, what can I make", "pan or steamer",
  "plan my meals for the day". Not for logging food (that is
  kkal-tracker-food-log).
compatibility: Requires python3, KCAL_API_KEY (Kkal Tracker API key) and KCAL_API_URL, and the Auto-Wiki vault at $GINARR_VAULT_ROOT
allowed-tools: Bash(python3 *) Read
metadata:
  author: ginarr
  version: "1.1"
---

# meal-pick

A thin procedure. All food knowledge (likes, no-gos, cooking rules, targets) lives in the vault, not here, so the owner can edit it in his notes. This skill exists so that the knowledge is actually read when the question is asked: a topic manifest does not load by itself.

## 1. Read the rules (always, before answering)

- `$GINARR_VAULT_ROOT/wiki/topics/food.md`: the `## Topic-specific notes` section is normative.
- `$OBSIDIAN_VAULT/Food/Preferences.md`: the hard no-list. Nothing on it is ever suggested, not even as an option.
- `$OBSIDIAN_VAULT/Food/Recipes/`: dishes he cooked and liked, one file each (`index.md` lists them). Prefer one of these when its ingredients are in stock, and cook it the way the file says.
- Daily targets come from the `## Topic-specific notes` of `wiki/topics/fitness.md` (kcal and protein lines only). Do not restate them from memory.
- `$OBSIDIAN_VAULT/Food/Snack bars.md`: label macros of the snack bars he buys. When a bar is the snack, take its numbers from there; never ask for a label photo of a bar that is listed.

## 2. Check what is already eaten today

```bash
python3 scripts/today.py            # today, fetched from the Kkal Tracker API
python3 scripts/today.py --date 2026-12-01
```

The day is local (`$OWNER_TZ`); the API stores UTC, so the script fetches the day before too. It prints kcal, protein, fat, carbs, the last meal time, and the entries. Remaining budget = targets minus these totals. If the fetch fails, say so in one line and continue without it; do not ask the owner to recite his log.

Unlogged food happens. If the totals look too low for the time of day, ask once whether something is missing.

## 3. Ask what is on hand, unless he already said

One short question covering three things:

- what is in the fridge or freezer that could be eaten now;
- what will spoil first (sliced, salted overnight, opened, thawed);
- whether each item is **ready to eat or raw** (cured, cooked-smoked, cooked leftovers versus raw meat or fish).

Never guess these. Grocery receipts and the tracker do not show them, and a guess can turn into advice to fry something that is already cooked.

The `pantry` skill keeps an estimated stock (`python3 ../pantry/scripts/pantry.py show`). Use it to make the question concrete ("by my data there is salmon and ham, right?"), not to skip it. If his answer contradicts the stock, apply the correction as described in the `pantry` skill.

## 4. Propose one meal

- One dish with grams and the cooking method. Not a menu of three. Alternatives only if he asks or the choice is genuinely binary (pan versus air fryer).
- Priority: use what spoils first, then protein per 100 kcal, then fit within the remaining kcal.
- Rough numbers: kcal and protein for the plate, labelled approximate. If an item's macros depend on the brand (ham, sausage), say to check the label instead of inventing.
- Evening meals follow the evening rules in the topic notes.
- Cooking advice follows the topic notes (e.g. what the air fryer can and cannot do, how a side is prepared).
- Day plan only on request: breakfast, lunch, dinner, with the same rules and the remaining budget split across them.

## 5. After he decides

Do not log the meal unprompted. If he says what he actually ate, logging goes through `kkal-tracker-food-log`.

If the conversation surfaced a new durable food fact or cooking verdict (a dislike, "tried X, it does not work"), add it to the `## Topic-specific notes` of `wiki/topics/food.md`, or to `Preferences.md` if it is a like or no-go he stated himself. Tell him in one line what was written.

## Style

The owner's language, short, flowing prose. Lead with the pick, then why in one or two sentences. No unsolicited medical advice; answer health-side questions ("is boiled healthier than baked") only when asked, and calibrate claims to the evidence.
