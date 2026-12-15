# `save-to-repo` — commit and push workflow

Commits (and pushes) local changes of this repo following the project conventions. Fires when the owner asks to commit, save or push ("commit it", "push it", "save to the repo"), and by standing authorization after every repo change.

## Source

- Skill: [`.claude/skills/save-to-repo/SKILL.md`](../../.claude/skills/save-to-repo/SKILL.md) — authoritative behaviour (version 1.0).
- Rules it enforces come from [`CLAUDE.md`](../../CLAUDE.md) → Ground rules and Git workflow.

## What it enforces

- English subject and body; no AI attribution footer of any kind.
- One commit bundles the code, the matching `docs/` page and its parent `index.md`.
- Git identity is injected inline (`-c user.name=… -c user.email=…`); the repo has none configured.
- Files are staged by name, never with `-A` or `.`.
- The commit message is written to a tmp file (`/tmp/ginarr_commit_msg.txt`) and committed with `-F`, because [`pre_tool_denylist.py`](../scripts/pre_tool_denylist.md) scans Bash command text and blocks a `-m` message that mentions denylisted path tokens (credential and key file names, cloud config directories). The file is removed after the push.
- Commit and push to `main` right away; force-push and amending pushed commits need an explicit request.

## Workflow

`git status` and `git diff`, stage named files, draft the message (subject up to 72 characters, imperative), commit with `-F`, confirm a clean tree, `git push`, report the range, remove the tmp file.
