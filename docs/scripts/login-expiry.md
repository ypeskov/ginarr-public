# `login-expiry.sh` — nag before the claude.ai sign-in ends

The claude.ai sign-in in `~/.claude/.credentials.json` has a hard end about 30 days after `claude auth login`. It is what `watch.sh` and `briefing.sh` (they need claude.ai connectors, which the long-lived `setup-token` token lacks) and the Remote Control bridge run on, so a missed renewal silences them. The reminder starts three days before the earliest possible end.

Optionally the same is watched for one more host that runs Claude Code sessions (SSH alias in `GINARR_LOGIN_REMOTE_HOST`; unset means no remote check): sessions there that reach the owner only over Remote Control need that sign-in. After a reboot on a lapsed sign-in they come up "Not logged in" and Remote Control stays down until the owner signs in by hand.

## Source

- Script: [`.claude/scripts/login-expiry.sh`](../../.claude/scripts/login-expiry.sh).
- Cron line: `50 6 * * * <repo>/.claude/scripts/login-expiry.sh` (once a day, before the first nag hour).

## What it does

1. Runs `claude auth status` (local, no agent, well under a second) with any `CLAUDE_CODE_OAUTH_TOKEN` unset, and reads `loggedIn` and `loginExpiresAt`.
2. The CLI warns that the sign-in may end up to three days before `loginExpiresAt` ("ends between 12-05 and 12-08"), so the reminder starts 6 days before `loginExpiresAt`: three days before the earliest end.
3. From that moment it writes `$GINARR_VAULT_ROOT/proactive/nag/claude_login.txt` (`hours: 9,13,19`, every day) with the date range; [`nag.sh`](nag.md) delivers it.
4. Once the owner signs in again, the date moves forward and the next run deletes the nag file. With one run a day, a session that handles a `/login` runs the script by hand right after it, so the 13:00 and 19:00 nags do not fire on a renewed sign-in. A "done" without a new sign-in only makes `nag.sh done` delete the file for one run: this script writes it again.
5. Not signed in, or no date in the status output: the nag is written at once with a "sign-in is gone" text.
6. When `GINARR_LOGIN_REMOTE_HOST` is set, the same for that host, nag `claude_login_remote`. Ginarr's SSH user there cannot read another account's sign-in, so a cron line of the account running Claude writes `{loggedIn, loginExpiresAt, checkedAt}` (nothing else: the file is world-readable) to `/var/tmp/claude-login-status.json` at 06:40 UTC, and the script reads it with `ssh $GINARR_LOGIN_REMOTE_HOST cat`. A missing file writes the nag with a "no file, check the crontab line" text; a `checkedAt` older than 3 days, with a "the date is 3+ days old" text.

The crontab line for that account on the remote host:

```
40 6 * * * env -u CLAUDE_CODE_OAUTH_TOKEN -u ANTHROPIC_API_KEY $HOME/.local/bin/claude auth status 2>/dev/null | python3 -c 'import json,sys,datetime as d;s=json.load(sys.stdin);json.dump({"loggedIn":s.get("loggedIn"),"loginExpiresAt":s.get("loginExpiresAt"),"checkedAt":d.datetime.now(d.timezone.utc).isoformat()},sys.stdout)' > /var/tmp/claude-login-status.json.tmp && mv /var/tmp/claude-login-status.json.tmp /var/tmp/claude-login-status.json
```

`login-expiry.sh show` prints the dates for this server (and the remote host, if set) and the nag start without changing anything.

The watch list carries a standing reminder line for it; it is not closed on "done".

Log: `.claude/scripts/logs/login-expiry.log` (one line per nag written or removed).
