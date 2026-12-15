#!/usr/bin/env python3
"""Send a text file to the owner on Telegram through the Bot API.

The file is plain text; blocks fenced with ``` lines are sent as <pre> so
tables keep their columns. Everything else is HTML-escaped. Long messages are
split at blank lines (never inside a fenced block) into parts of at most
4000 characters. A part Telegram rejects as HTML is resent as plain text.

Usage:
  python3 tg_send.py <file> [chat_id]

The bot token is read from .claude/channels/telegram/.env (TELEGRAM_BOT_TOKEN).
Default chat_id: the owner's DM, `OWNER_CHAT_ID` from the environment or .claude/.env. Prints one `sent message_id=N` line per part.
Exit codes: 0 all parts sent, 1 a part failed, 2 empty or missing file / no token.
"""
import html
import json
import os
import sys
import urllib.parse
import urllib.request

LIMIT = 4000
REPO_ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
TOKEN_FILE = os.path.join(REPO_ROOT, ".claude", "channels", "telegram", ".env")
REPO_ENV = os.path.join(REPO_ROOT, ".claude", ".env")


def env_value(path, key):
    try:
        with open(path, encoding="utf-8") as fh:
            for line in fh:
                if line.startswith(key + "="):
                    return line.split("=", 1)[1].strip()
    except OSError:
        pass
    return ""


OWNER_CHAT_ID = os.environ.get("OWNER_CHAT_ID") or env_value(REPO_ENV, "OWNER_CHAT_ID")


def read_token():
    try:
        with open(TOKEN_FILE, encoding="utf-8") as fh:
            for line in fh:
                if line.startswith("TELEGRAM_BOT_TOKEN="):
                    return line.split("=", 1)[1].strip()
    except OSError:
        pass
    return ""


def blocks(text):
    """Split text into (kind, body) blocks: 'pre' for fenced, 'text' for paragraphs."""
    out, buf, in_pre = [], [], False
    for line in text.splitlines():
        if line.strip().startswith("```"):
            if in_pre:
                out.append(("pre", "\n".join(buf)))
            elif buf:
                out.extend(("text", p) for p in "\n".join(buf).split("\n\n") if p.strip())
            buf, in_pre = [], not in_pre
            continue
        buf.append(line)
    if buf:
        kind = "pre" if in_pre else "text"
        if kind == "pre":
            out.append(("pre", "\n".join(buf)))
        else:
            out.extend(("text", p) for p in "\n".join(buf).split("\n\n") if p.strip())
    return out


def render(kind, body, as_html):
    if not as_html:
        return body
    return f"<pre>{html.escape(body)}</pre>" if kind == "pre" else html.escape(body)


def sections(block_list):
    """Group blocks into sections; a separator line (━━━ or ---) opens a new one."""
    out = []
    for block in block_list:
        kind, body = block
        if not out or (kind == "text" and body.strip()[:3] in ("━━━", "---")):
            out.append([])
        out[-1].append(block)
    return out


def parts(text):
    """Group blocks into messages under LIMIT, keeping a section whole when it fits."""
    def cost(block):
        return len(render(block[0], block[1], True)) + 2

    result, current, size = [], [], 0
    for section in sections(blocks(text)):
        section_cost = sum(cost(b) for b in section)
        if current and size + section_cost > LIMIT:
            result.append(current)
            current, size = [], 0
        for block in section:
            # Only a section longer than LIMIT on its own is split inside.
            if current and size + cost(block) > LIMIT:
                result.append(current)
                current, size = [], 0
            current.append(block)
            size += cost(block)
    if current:
        result.append(current)
    return result


def send(token, chat_id, text, as_html):
    data = {"chat_id": chat_id, "text": text, "disable_web_page_preview": "true"}
    if as_html:
        data["parse_mode"] = "HTML"
    req = urllib.request.Request(
        f"https://api.telegram.org/bot{token}/sendMessage",
        data=urllib.parse.urlencode(data).encode(),
    )
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            return json.loads(resp.read())
    except urllib.error.HTTPError as exc:
        return json.loads(exc.read() or b"{}")
    except Exception as exc:
        return {"ok": False, "description": str(exc)}


def main():
    if len(sys.argv) < 2:
        print(__doc__, file=sys.stderr)
        return 2
    path = sys.argv[1]
    chat_id = sys.argv[2] if len(sys.argv) > 2 else OWNER_CHAT_ID
    try:
        with open(path, encoding="utf-8") as fh:
            text = fh.read().strip()
    except OSError:
        text = ""
    if not text:
        print("empty or missing message file, nothing sent")
        return 2
    token = read_token()
    if not token:
        print("no bot token, nothing sent")
        return 2

    failed = False
    for part in parts(text):
        resp = send(token, chat_id, "\n\n".join(render(k, b, True) for k, b in part), True)
        if not resp.get("ok"):
            print(f"HTML rejected ({resp.get('description', '?')[:200]}), resending as plain text")
            resp = send(token, chat_id, "\n\n".join(render(k, b, False) for k, b in part), False)
        if resp.get("ok"):
            print(f"sent message_id={resp['result']['message_id']}")
        else:
            print(f"send failed: {resp.get('description', '?')[:300]}")
            failed = True
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
