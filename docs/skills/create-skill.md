# `create-skill` — scaffold a new Agent Skill

Scaffolds a project skill under `.claude/skills/<name>/` following the [agentskills.io](https://agentskills.io/specification) specification. Fires when the owner asks to create a skill, turn code into a skill, fix a skill's structure or improve its description.

## Source

- Skill: [`.claude/skills/create-skill/SKILL.md`](../../.claude/skills/create-skill/SKILL.md) — authoritative behaviour (version 1.1). Copied from OpenClaw.
- References bundled with it, loaded on demand: `references/specification.md`, `best-practices.md`, `optimizing-descriptions.md`, `using-scripts.md`, `evaluating-skills.md`, `quickstart.md`.

## Behaviour

Takes a name (lowercase, digits and single hyphens, up to 64 characters, equal to the directory name) and a short purpose; asks for them when missing. Refuses to overwrite an existing `.claude/skills/<name>/` without asking, creates `SKILL.md` plus `scripts/`, `references/` or `assets/` only when needed, and keeps the body lean (under 500 lines, details in `references/`).

## Ginarr conventions on top

A skill lives in exactly one place: project skills under `.claude/skills/`, account skills under [`skills/`](../../skills/README.md). Every new skill gets its operator doc in this directory and an entry in [`index.md`](index.md) in the same commit (CLAUDE.md → Ground rules).
