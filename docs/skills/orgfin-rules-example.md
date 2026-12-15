---
title: Bookkeeping rules
updated: 2026-01-15
---

# Bookkeeping rules (example)

> **This is an invented example.** It shows the shape of the private vault note that the
> [`orgfin-rules`](orgfin-rules.md) skill reads before every write to orgfin.run. Accounts, categories, budgets
> and amounts below are fictional. The real note lives at `$OBSIDIAN_VAULT/Finance/Bookkeeping rules.md`, is
> written in the owner's language, and is edited by both the owner and the assistant (the date in brackets after a
> rule is when it was decided).

## Accounts: who pays for what

| Account | Pays for |
|---|---|
| `Main card` (EUR) | Everything not listed below. Default for a receipt photo with no card visible. |
| `Meal vouchers` | Groceries only, and only while its balance covers the whole receipt; otherwise the receipt goes to `Main card` in full (never split one receipt across accounts). (2026-01-04) |
| `Cash` | Market stalls, tips, anything the owner says was paid in cash. |
| `Travel card` (USD) | Purchases abroad in USD; record in USD, orgfin converts. |
| `Savings` | Never pays expenses. Only transfers in and out. |

Salary arrives on `Main card` as income `Salary`; a monthly transfer to `Savings` is a transfer, not an expense.

## Category routing

| Expense | Category |
|---|---|
| Supermarket, bakery, market food | `Food / Groceries` |
| Cafe, restaurant, delivery | `Food / Eating out` |
| Pharmacy (medicine, vitamins) | `Health / Pharmacy` |
| Pharmacy (shampoo, toothpaste, cosmetics) | `Household / Personal care` |
| Detergent, sponges, light bulbs | `Household / Supplies` |
| Fuel, parking, car wash | `Transport / Car` |
| Tyres, tyre change, service | `Transport` (parent, outside the weekly budget) (2026-01-10) |
| Public transport, taxi | `Transport / Public` |
| AI subscriptions, hosting, domains, software | `IT / Tools` |
| Gifts for others | `Gifts` |

A mixed supermarket receipt is split by line into categories when non-food lines exceed 10 % of the total;
otherwise the whole receipt goes to `Food / Groceries`.

## Labels and receipt notes

- **Label** = shop or payee, short and stable: `Corner Market`, `City Pharmacy`, `Fuel Station`. The same payee
  always gets the same label, so a search by label finds the whole history.
- **Note** on a receipt: the main items in plain words, comma-separated, no prices: `milk, eggs, apples, rice`.
  Weights only when the receipt shows them. Discounts are not recorded separately; the amount is what was paid.
- A receipt photo is recorded with the date and time printed on it, not the upload time.
- A refund is an income in the same category as the original expense, with the note `refund: <original label>`.

## Budgets

- `Weekly` (weekly, Monday to Sunday): `Food / Groceries`, `Food / Eating out`, `Household / Supplies`,
  `Household / Personal care`. Target 150.
- `Month <Month> <Year>: full` (monthly): every expense category. Its target is spent + planned; it is reset
  automatically when the budget rolls over and is **not** changed by hand afterwards unless the owner asks.
- Other monthly budgets keep their fixed targets.

## Planned transactions

- Recurring bills (rent, phone, internet, subscriptions) are recurring planned rows. When a bill is paid,
  record the expense and mark the planned row executed; orgfin moves a recurring row to its next date.
- A one-off planned row that is paid is marked executed, never deleted, so the forecast history stays.
- If a bill is paid with a different amount, record the real amount and change the planned row's amount only
  when the owner says the price changed for good.
- **Weekly money.** The weekly budget is forecast by two rows: a one-off `weekly remainder` (what is left of
  the current week, dated on its Sunday) and a recurring `weekly allowance` (the full target for every later
  week). Both are rolled forward on Monday morning by `weekly_budget_roll.py`; during the week the assistant
  updates `weekly remainder` after each weekly-category expense.
- **Which planned rows sit inside the weekly money.** A one-off planned row for something bought from a weekly
  category (a known grocery order, a household purchase) carries `#weekly` in its notes. It is already inside
  `weekly remainder` / `weekly allowance`: when recounting a week or a month, never add it on top of them.
  (2026-01-12)
