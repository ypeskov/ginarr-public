#!/usr/bin/env python3
"""Fetch emails from multiple IMAP mailboxes and output as JSON.

Usage:
  python3 scripts/fetch_emails.py [--mode unread|hours] [--hours N]

Mailboxes come from config, never from the code: a JSON list in
$EMAIL_DIGEST_ACCOUNTS, else the file $EMAIL_DIGEST_CONFIG (default
~/.config/ginarr/email-digest.json). Each entry:

  {"email": "owner@example.com", "server": "imap.example.com"}
  {"email": "owner@outlook.example", "server": "outlook.office365.com", "oauth": "microsoft"}

Passwords are read here from the `pass` store (entry `email/<address>`), so
they never pass through the agent's tool output or the chat log. Outlook.com
accepts no passwords over IMAP: such an account (`"oauth": "microsoft"`) uses
OAuth (XOAUTH2) with a refresh token in `email-oauth/<address>`, rotated in
place on every run.

Modes:
  unread  — only UNSEEN emails (default)
  hours   — all emails from the last N hours

Output: JSON array of email objects to stdout.
  Each object: {account, from, subject, date, body} or {account, error}.
Exit codes: 0 = success, 1 = all mailboxes failed, 2 = invalid arguments or config.
"""

import imaplib
import email
from email.header import decode_header
from datetime import datetime, timezone, timedelta
import json
import os
import sys
import argparse
import re
import subprocess
import urllib.parse
import urllib.request

CONFIG = os.path.expanduser(os.environ.get("EMAIL_DIGEST_CONFIG",
                                           "~/.config/ginarr/email-digest.json"))


def die(msg):
    print(msg, file=sys.stderr)
    sys.exit(2)


def load_accounts():
    """Mailbox list from $EMAIL_DIGEST_ACCOUNTS (inline JSON) or the config file."""
    raw = os.environ.get("EMAIL_DIGEST_ACCOUNTS")
    if not raw:
        try:
            with open(CONFIG, encoding="utf-8") as f:
                raw = f.read()
        except OSError:
            die(f"no mailboxes configured: set EMAIL_DIGEST_ACCOUNTS or create {CONFIG}")
    try:
        accounts = json.loads(raw)
    except ValueError as e:
        die(f"bad mailbox config: {e}")
    if not isinstance(accounts, list) or not all(
            isinstance(a, dict) and a.get("email") and a.get("server") for a in accounts):
        die("bad mailbox config: expected a list of {email, server[, oauth]}")
    return accounts

# Public client ID of Thunderbird: personal Microsoft accounts can no longer
# register their own apps outside a directory, so the token was issued to it.
MS_CLIENT_ID = "9e5f94bc-e8a4-4e73-b8be-63364c29d753"
MS_SCOPE = "https://outlook.office.com/IMAP.AccessAsUser.All offline_access"
MS_TOKEN_URL = "https://login.microsoftonline.com/consumers/oauth2/v2.0/token"


def decode_str(s):
    if s is None:
        return ""
    parts = decode_header(s)
    result = []
    for part, charset in parts:
        if isinstance(part, bytes):
            result.append(part.decode(charset or "utf-8", errors="replace"))
        else:
            result.append(part)
    return " ".join(result)


def get_body(msg, max_len=500):
    body = ""
    if msg.is_multipart():
        for part in msg.walk():
            ct = part.get_content_type()
            if ct == "text/plain":
                payload = part.get_payload(decode=True)
                if payload:
                    charset = part.get_content_charset() or "utf-8"
                    body = payload.decode(charset, errors="replace")
                    break
            elif ct == "text/html" and not body:
                payload = part.get_payload(decode=True)
                if payload:
                    charset = part.get_content_charset() or "utf-8"
                    body = payload.decode(charset, errors="replace")
    else:
        payload = msg.get_payload(decode=True)
        if payload:
            charset = msg.get_content_charset() or "utf-8"
            body = payload.decode(charset, errors="replace")
    body = re.sub(r"<[^>]+>", " ", body)
    body = re.sub(r"\s+", " ", body).strip()
    return body[:max_len]


def get_password(address):
    out = subprocess.run(["pass", "show", f"email/{address}"], capture_output=True,
                         text=True, timeout=30, check=True).stdout
    return out.splitlines()[0] if out else ""


def ms_access_token(address):
    """Trade the stored refresh token for an access token; store the rotated one."""
    entry = f"email-oauth/{address}"
    refresh = subprocess.run(["pass", "show", entry], capture_output=True, text=True,
                             timeout=30, check=True).stdout.splitlines()[0]
    body = urllib.parse.urlencode({"client_id": MS_CLIENT_ID, "grant_type": "refresh_token",
                                   "refresh_token": refresh, "scope": MS_SCOPE}).encode()
    with urllib.request.urlopen(MS_TOKEN_URL, body, timeout=30) as resp:
        tok = json.load(resp)
    new = tok.get("refresh_token")
    if new and new != refresh:
        subprocess.run(["pass", "insert", "-m", "-f", entry], input=new + "\n", text=True,
                       capture_output=True, timeout=30, check=True)
    return tok["access_token"]


def imap_login(acc):
    m = imaplib.IMAP4_SSL(acc["server"], 993)
    if acc.get("oauth") == "microsoft":
        token = ms_access_token(acc["email"])
        auth = f"user={acc['email']}\x01auth=Bearer {token}\x01\x01".encode()
        m.authenticate("XOAUTH2", lambda _: auth)
    else:
        m.login(acc["email"], get_password(acc["email"]))
    return m


def fetch_mailbox(acc, mode, hours):
    results = []
    try:
        m = imap_login(acc)
        m.select("INBOX", readonly=True)
        if mode == "unread":
            status, data = m.search(None, "UNSEEN")
        else:
            since = datetime.now(timezone.utc) - timedelta(hours=hours)
            since_imap = since.strftime("%d-%b-%Y")
            status, data = m.search(None, f"(SINCE {since_imap})")
        if status == "OK" and data[0]:
            ids = data[0].split()
            for mid in ids[-50:]:
                status2, msg_data = m.fetch(mid, "(BODY.PEEK[])")
                if status2 == "OK":
                    msg = email.message_from_bytes(msg_data[0][1])
                    results.append({
                        "account": acc["email"],
                        "from": decode_str(msg.get("From", "")),
                        "subject": decode_str(msg.get("Subject", "")),
                        "date": msg.get("Date", ""),
                        "body": get_body(msg),
                    })
        m.logout()
    except Exception as e:
        results.append({"account": acc["email"], "error": str(e)})
    return results


def main():
    parser = argparse.ArgumentParser(description="Fetch emails from IMAP mailboxes")
    parser.add_argument("--mode", choices=["unread", "hours"], default="unread",
                        help="Fetch mode (default: unread)")
    parser.add_argument("--hours", type=int, default=24,
                        help="Hours to look back when mode=hours (default: 24)")
    args = parser.parse_args()

    accounts = load_accounts()
    all_emails = []
    errors = 0
    for acc in accounts:
        result = fetch_mailbox(acc, args.mode, args.hours)
        if result and "error" in result[0]:
            errors += 1
        all_emails.extend(result)

    print(json.dumps(all_emails, ensure_ascii=False, indent=2))
    sys.exit(1 if errors == len(accounts) else 0)


if __name__ == "__main__":
    main()
