# `/email-digest` — IMAP inbox summary

Fetches unread emails from the configured IMAP mailboxes, categorises them by priority, and renders a summary in the owner's language to Telegram or terminal.

## Source

- Skill: [`.claude/skills/email-digest/SKILL.md`](../../.claude/skills/email-digest/SKILL.md) — authoritative behaviour.
- Fetcher: `.claude/skills/email-digest/scripts/fetch_emails.py` — pure IMAP over `imaplib`, no SDK dependency.
- Origin: copied from an OpenClaw deployment's `email-digest` skill. The fetcher reads the passwords from `pass` itself instead of taking them on the command line, so they never appear in tool output or the chat log, and the skill has a `--cron` mode.
- Cron launcher: [`email-digest.sh`](../scripts/email-digest.md), 06:00 local time daily.

## Dependencies

- `python3` with `imaplib` (stdlib).
- `pass` (password manager) — the fetch script reads entry `email/<address>` for each mailbox. The agent never calls `pass` itself.
- **Outlook.com** mailboxes (`"oauth": "microsoft"` in the config) take no password over IMAP, only OAuth. The fetcher trades the refresh token in `email-oauth/<address>` for an access token at `login.microsoftonline.com/consumers` and logs in to `outlook.office365.com` with XOAUTH2, writing the rotated refresh token back to `pass`. The token was issued to Thunderbird's public client ID (`9e5f94bc-...`): a personal Microsoft account cannot register its own app outside a directory (`AADSTS50020` in Entra, "creating applications outside of a directory has been deprecated" in the Azure portal). If the token ever dies (unused for about 90 days, password change, consent revoked), repeat the one-time PKCE authorization-code flow with `redirect_uri=https://localhost` in the owner's browser and store the new refresh token with `pass insert -m -f email-oauth/<address>`.
- Telegram MCP plugin, if delivering to chat.

## Usage

- `/email-digest` — fetch unread and send digest to the current channel (Telegram) or stdout (terminal).
- Arguments beyond the default are documented in SKILL.md.

## Integration notes

- **Credentials:** the skill expects a working `pass` store. Ginarr does not provision it — set it up out-of-band before first run.
- **Mailbox list is config, not code:** a JSON list of `{"email", "server"[, "oauth": "microsoft"]}` in `$EMAIL_DIGEST_ACCOUNTS`, else in `$EMAIL_DIGEST_CONFIG` (default `~/.config/ginarr/email-digest.json`). Missing or malformed config exits with code 2. Example: `[{"email": "owner@example.com", "server": "imap.example.com"}]`.
- No interaction with Ginarr's memory layer — this is a read-only convenience skill. Mailboxes are opened read-only with `BODY.PEEK`, so the digest does not mark mail as read.

## Follow-ups

- When fetch targets change (new mailbox, dropped one), edit the config file; no code change is needed.
