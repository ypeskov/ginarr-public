# `send_mail.py` — outgoing mail over SMTP

Sends an email from the owner's Gmail account (`GINARR_MAIL_ADDRESS`, display name `GINARR_MAIL_NAME`) through `smtp.gmail.com`, with the body delivered exactly as written. It is the only way Ginarr sends mail: the claude.ai Gmail connector rewrites every link in an outgoing message into a `https://www.google.com/url?q=...&ust=...` redirect (plain text and `href` alike), which opens a "Redirect notice" page instead of the target and looks like phishing. The connector stays in use for reading only.

## Source

- Script: [`.claude/scripts/send_mail.py`](../../.claude/scripts/send_mail.py). Python stdlib only (`smtplib`, `imaplib`, `email`).

## Usage

```bash
# new message, body on stdin
.claude/scripts/send_mail.py --to a@b.c --cc d@e.f --subject "Subject" < body.txt

# reply in an existing thread: the newest message matching a Gmail search
.claude/scripts/send_mail.py --reply-find 'from:a@b.c subject:"link not active"' --reply-all < body.txt

# attachments, and a look before sending
.claude/scripts/send_mail.py --to a@b.c --subject "..." --attach report.pdf --dry-run < body.txt
```

- `--to`, `--cc`, `--attach` repeat. `--body-file` replaces stdin. The body is plain text.
- `--reply-find` takes Gmail search syntax, looks the message up over IMAP in All Mail (`X-GM-RAW`), and sets `In-Reply-To` / `References` so the reply lands in the thread (folded `Message-ID` / `References` headers of the original are unfolded first; a helpdesk's multi-line `References` once crashed the reply). Without `--to` it answers the sender (`Reply-To`, else `From`); `--reply-all` adds the original `To` and `Cc` minus the owner; without `--subject` it uses `Re: <original>`.
- `--dry-run` prints the resolved recipients and the body and sends nothing. Use it before any reply to check who gets it.
- Stdout is one JSON line: `status`, recipients, subject, `message_id`. Gmail files the sent message into Sent by itself.

Sending mail is outward-facing: the owner approves the text and the recipients first, as with any message sent in his name.

## Prerequisites

- `GINARR_MAIL_ADDRESS` and `GINARR_MAIL_NAME` in the environment (defaults are placeholders).
- `pass` entry `email/<address>`: the Gmail app password already used by [`email-digest`](../skills/email-digest.md). The script reads it itself; it never reaches the agent's output.
- Outbound access to `smtp.gmail.com:587` and `imap.gmail.com:993`.

## Limits

- One Gmail account only. Any other mailboxes are read-only for Ginarr.
- No HTML body: plain text keeps links untouched and is enough for correspondence.
