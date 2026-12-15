# `meal-pick` — what to eat now

Answers "what should I eat / cook" with one concrete dish: grams, cooking method, approximate kcal and protein.

## Source

- Skill: [`.claude/skills/meal-pick/SKILL.md`](../../.claude/skills/meal-pick/SKILL.md) — authoritative behaviour.
- Script: `.claude/skills/meal-pick/scripts/today.py` — pure stdlib. Fetches the food diary from the Kkal Tracker API (`$KCAL_API_URL/api/v1/data?type=food`, header `X-API-Key: $KCAL_API_KEY`), or reads a saved answer with `--file`, and sums kcal / protein / fat / carbs for one local day (`$OWNER_TZ`; the tracker stores UTC with nanosecond fractions, so the day before is fetched too). Prints JSON.

## Knowledge lives in the vault, not in the skill

- `wiki/topics/food.md` — topic manifest; its `## Topic-specific notes` hold the meal-choice and cooking rules (protein per 100 kcal, spoilage first, ready vs raw, evening rules, cooking-method limits).
- `$OBSIDIAN_VAULT/Food/Preferences.md` — the owner's likes and hard no-gos.
- Daily kcal / protein targets are read from `wiki/topics/fitness.md`, not duplicated.
- `$OBSIDIAN_VAULT/Food/Snack bars.md` — label macros, prices and verdicts for the snack bars the owner buys; snack numbers come from here instead of new label photos.
- `$OBSIDIAN_VAULT/Food/Recipes/` — one file per dish the owner cooked and liked, written as he actually made it; preferred when its ingredients are in stock.

The skill is deliberately thin: its job is to make sure these files are read when the question comes in, since a topic manifest only loads on `load-topic`.

## Flow

1. Read the food topic, the preferences note, and the fitness targets.
2. Run `today.py` for today's totals.
3. Ask what is on hand, what spoils first, and what is ready-to-eat versus raw; the estimated stock from [`pantry`](pantry.md) makes the question concrete, and corrections go back into it.
4. Propose one dish. Day plan only on request.
5. Never log unprompted (logging is `kkal-tracker-food-log`); durable new food facts go back into the topic notes or the preferences note.

## Dependencies

- `python3` (stdlib), `KCAL_API_KEY` (the Kkal Tracker API key) and `KCAL_API_URL` (default `https://kcal.example.com`), from the environment or `.claude/.env`.
