---
description: Walk wiki/_pending.md candidates one by one — save, drop, skip, or edit.
argument-hint: (empty) | save | drop | skip | edit
allowed-tools: Read, Write, Edit, Bash(grep:*), Bash(ls:*), Bash(mkdir:*), Bash(test:*), mcp__plugin_telegram_telegram__react, mcp__plugin_telegram_telegram__reply
---

Trigger for the `review-pending` skill.

Action: `$ARGUMENTS` (case-insensitive; the skill also accepts equivalents in the owner's language).

- **empty** → Read `$GINARR_VAULT_ROOT/wiki/_pending.md`, present the top candidate (body + proposed path), and prompt with: `reply /review save | /review drop | /review skip | /review edit`. If the queue is empty, reply one line: `Queue is empty.`, in the language of the owner's last message.
- **`save` / `yes`** → Promote the top candidate to a real note per the skill's promote-to-note flow, then show the next.
- **`drop` / `no`** → Remove the top block, show the next.
- **`skip` / `later`** → Move the top block to the end of the queue, show the next.
- **`edit`** → Enter the edit sub-flow per the skill.

Parsing, dedup, frontmatter shape, and Telegram feedback details: see [`.claude/skills/review-pending/SKILL.md`](../skills/review-pending/SKILL.md).
