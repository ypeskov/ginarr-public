#!/usr/bin/env python3
"""Send an email from the owner's Gmail over SMTP.

The body goes out exactly as written. The claude.ai Gmail connector rewrites
every link into a `google.com/url?q=...` redirect, so outgoing mail does not
use it.

  send_mail.py --to a@b.c [--to ...] [--cc ...] --subject "..." < body.txt
  send_mail.py --reply-find 'from:x@y.z subject:"..."' [--reply-all] < body.txt
  send_mail.py ... --attach file.pdf --dry-run

The password is read from `pass` (entry `email/<address>`, the same app
password the IMAP digest uses) and never printed. Gmail files the message
into Sent by itself. Sender: GINARR_MAIL_ADDRESS / GINARR_MAIL_NAME from the
environment. Stdout: one JSON line with the Message-ID.
"""
import argparse
import email
import email.utils
import imaplib
import json
import mimetypes
import os
import pathlib
import smtplib
import subprocess
import sys
from email.message import EmailMessage

ADDRESS = os.environ.get("GINARR_MAIL_ADDRESS", "owner@example.com")
NAME = os.environ.get("GINARR_MAIL_NAME", "The Owner")


def password():
    out = subprocess.run(["pass", "show", f"email/{ADDRESS}"], capture_output=True,
                         text=True, timeout=30, check=True).stdout
    return out.splitlines()[0]


def find_original(query, pw):
    """Newest message matching a Gmail search query, as parsed headers."""
    with imaplib.IMAP4_SSL("imap.gmail.com") as im:
        im.login(ADDRESS, pw)
        im.select('"[Gmail]/All Mail"', readonly=True)
        im.literal = query.encode("utf-8")
        _, data = im.uid("SEARCH", "CHARSET", "UTF-8", "X-GM-RAW")
        uids = data[0].split()
        if not uids:
            sys.exit(f"reply-find: nothing matches {query!r}")
        _, msg = im.uid("FETCH", uids[-1], "(BODY.PEEK[HEADER])")
        return email.message_from_bytes(msg[0][1])


def addresses(header):
    return [a for _, a in email.utils.getaddresses([header or ""]) if a]


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--to", action="append", default=[])
    p.add_argument("--cc", action="append", default=[])
    p.add_argument("--subject")
    p.add_argument("--body-file", help="plain-text body; default is stdin")
    p.add_argument("--attach", action="append", default=[])
    p.add_argument("--reply-find", metavar="GMAIL_QUERY",
                   help="reply to the newest message matching this Gmail search")
    p.add_argument("--reply-all", action="store_true")
    p.add_argument("--dry-run", action="store_true", help="print the message, send nothing")
    a = p.parse_args()

    body = pathlib.Path(a.body_file).read_text() if a.body_file else sys.stdin.read()
    if not body.strip():
        sys.exit("empty body")
    pw = password()

    m = EmailMessage()
    to, cc, subject = list(a.to), list(a.cc), a.subject
    if a.reply_find:
        orig = find_original(a.reply_find, pw)
        # Received headers may be folded over several lines; unfold them.
        mid = " ".join(orig.get("Message-ID", "").split())
        m["In-Reply-To"] = mid
        m["References"] = " ".join(orig.get("References", "").split() + [mid])
        if not to:
            to = addresses(orig.get("Reply-To") or orig.get("From"))
        if a.reply_all and not cc:
            mine = ADDRESS.replace(".", "").lower()
            others = addresses(orig.get("To")) + addresses(orig.get("Cc"))
            cc = [x for x in others
                  if x.replace(".", "").lower() != mine and x not in to]
        if not subject:
            s = str(email.header.make_header(email.header.decode_header(orig.get("Subject", ""))))
            subject = s if s.lower().startswith("re:") else f"Re: {s}"
    if not to or not subject:
        sys.exit("need --to and --subject, or --reply-find")

    m["From"] = email.utils.formataddr((NAME, ADDRESS))
    m["To"] = ", ".join(to)
    if cc:
        m["Cc"] = ", ".join(cc)
    m["Subject"] = subject
    m["Date"] = email.utils.formatdate(localtime=True)
    m["Message-ID"] = email.utils.make_msgid(domain="gmail.com")
    m.set_content(body)
    for path in a.attach:
        f = pathlib.Path(path)
        kind = mimetypes.guess_type(f.name)[0] or "application/octet-stream"
        maintype, subtype = kind.split("/", 1)
        m.add_attachment(f.read_bytes(), maintype=maintype, subtype=subtype, filename=f.name)

    info = {"to": to, "cc": cc, "subject": subject, "message_id": m["Message-ID"],
            "in_reply_to": m.get("In-Reply-To"), "attachments": len(a.attach)}
    if a.dry_run:
        print(json.dumps({"status": "dry_run", **info}, ensure_ascii=False))
        print(body)
        return
    with smtplib.SMTP("smtp.gmail.com", 587, timeout=60) as s:
        s.starttls()
        s.login(ADDRESS, pw)
        s.send_message(m)
    print(json.dumps({"status": "sent", **info}, ensure_ascii=False))


if __name__ == "__main__":
    main()
