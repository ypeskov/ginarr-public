# `pack_skill.py` — build a claude.ai upload archive

Packs one account skill from [`skills/`](../../skills/README.md) into a zip for upload in claude.ai
(Settings → Capabilities → Skills).

## Usage

```
python3 tools/pack_skill.py skills/<name> [--out <path>.zip]
```

Default output is `./<name>-<version>.zip` (version from `metadata.version`; plain `./<name>.zip` when absent), so archives from different builds can't be mixed up in a downloads folder (zip files are gitignored). The archive holds the skill folder at its root
(`<name>/SKILL.md`, `<name>/scripts/...`).

A gitignored `api_key` file in the skill folder is included (with a note on stderr), so key-bearing skills
upload with their key while git holds only a placeholder. See [`skills/README.md`](../../skills/README.md)
§"Secrets".

## Checks

Exits non-zero, writing nothing, when `SKILL.md` is missing, has no frontmatter, has no `description:`, or its
`name:` (quotes stripped) differs from the folder name. Skips `__pycache__`, `*.pyc`, `.DS_Store` and swap files.

Stdlib only; does not touch the vault, so `$GINARR_VAULT_ROOT` is not needed.
