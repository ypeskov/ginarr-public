#!/bin/bash
# Index sync — runs Claude headless with the /lint-indexes skill, keeping
# every folder's index.md in step with the actual on-disk listing. Two
# passes per tick:
#   1. the manual side of the main vault (~/vault/); the skill
#      skips the Auto-Wiki subtree on this pass by itself;
#   2. the wiki half of the Auto-Wiki vault ($GINARR_VAULT_ROOT/wiki) —
#      ingest-and-weave writes entity pages but never indexes, so without
#      this pass the auto-wiki indexes rot (once found with one index that
#      listed 4 of 36 pages). logs/ is deliberately not indexed.
# The skill's --cron flag tells it to treat this scheduled invocation
# as the owner's standing authorization, bypassing the interactive
# cross-vault confirmation it would otherwise require on pass 1.
#
# Cron: 0 */6 * * * (every 6 hours, on the hour).

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${HOME:=$(eval echo "~$(whoami)")}"

export PATH="$HOME/.bun/bin:$HOME/.local/bin:/opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH"

ENV_FILE="$REPO_ROOT/.claude/.env"
if [ -f "$ENV_FILE" ]; then
    set -a
    . "$ENV_FILE"
    set +a
fi

# Long-lived token from `claude setup-token`: a headless run then never refreshes
# the shared ~/.claude/.credentials.json, which interactive sessions rely on.
[ -r "$HOME/.claude-oauth-token" ] && export CLAUDE_CODE_OAUTH_TOKEN="$(cat "$HOME/.claude-oauth-token")"

export GINARR_VAULT_ROOT="${GINARR_VAULT_ROOT:-$HOME/vault/Auto-Wiki}"

# Same guard as briefing.sh: an inherited state dir makes claude -p start a
# second Telegram poller and knock the main session's plugin offline.
unset TELEGRAM_STATE_DIR

VAULT="${GINARR_MAIN_VAULT:-$HOME/vault}"
LOG="$REPO_ROOT/.claude/scripts/logs/lint-indexes.log"
mkdir -p "$(dirname "$LOG")"

cd "$REPO_ROOT"

echo "=== $(date -u) === main vault: $VAULT" >> "$LOG"
claude -p "/lint-indexes $VAULT --apply --cron" \
  --allowedTools 'Bash' 'Read' 'Write' 'Edit' 'Glob' \
  --permission-mode acceptEdits \
  >> "$LOG" 2>&1
echo "exit: $?" >> "$LOG"

echo "=== $(date -u) === auto-wiki: $GINARR_VAULT_ROOT/wiki" >> "$LOG"
claude -p "/lint-indexes $GINARR_VAULT_ROOT/wiki --apply --cron" \
  --allowedTools 'Bash' 'Read' 'Write' 'Edit' 'Glob' \
  --permission-mode acceptEdits \
  >> "$LOG" 2>&1
echo "exit: $?" >> "$LOG"
