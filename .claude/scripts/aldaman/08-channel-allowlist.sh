#!/usr/bin/env bash
# Allow the peerq-channel plugin as a Claude Code channel on this machine
# (docs/peerq.md, "Threads Aldaman opens"; owner decision). Run as
# root. Claude Code loads a channel plugin that is not on Anthropic's built-in
# list without a confirmation dialog only when managed settings allow it:
# /etc/claude-code/managed-settings.json -> channelsEnabled and
# allowedChannelPlugins. That list REPLACES the built-in one for every
# `claude` on this machine (Ginarr, its spares and cron runs, the Telegram bot), so
# it must name every channel plugin in use. It adds exactly two owner-approved
# entries (Telegram, peerq-channel) to whatever the file already allows.
# Channel plugins that running `claude` processes pass to --channels are only
# reported: argv is user-controlled and a requested channel is not an approved
# one, so anything else goes in by hand after the owner picks it (Aldaman's
# review, 2026-10-23).
#
# Merges, never clobbers: other keys and entries are kept; a changed file is
# backed up first; a file that does not parse stops the script untouched.
# Idempotent; prints the resulting file. Restart nothing: each claude reads
# it at its next start (ginarr-bot.sh adds the plugin once it is listed).
set -euo pipefail

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
DIR=/etc/claude-code
FILE=$DIR/managed-settings.json
install -d -m 0755 -o root -g root "$DIR"

python3 - "$FILE" <<'EOF'
import json, os, sys, time

path = sys.argv[1]
required = [
    {"marketplace": "claude-plugins-official", "plugin": "telegram"},  # Ginarr and the Telegram bot
    {"marketplace": "inline", "plugin": "peerq-channel"},              # --plugin-dir in ginarr-bot.sh
]

# Report only: channel plugins running claude processes request
# (--channels plugin:<name>@<marketplace> ...). Never merged.
seen = []
for pid in filter(str.isdigit, os.listdir("/proc")):
    try:
        with open(f"/proc/{pid}/comm") as f:
            if f.read().strip() != "claude":
                continue
        with open(f"/proc/{pid}/cmdline", "rb") as f:
            argv = [a.decode(errors="replace") for a in f.read().split(b"\0") if a]
    except OSError:
        continue
    for i, a in enumerate(argv):
        if a != "--channels":
            continue
        for e in argv[i + 1:]:
            if e.startswith("-"):
                break
            if e.startswith("plugin:") and "@" in e:
                name, market = e[len("plugin:"):].rsplit("@", 1)
                seen.append({"marketplace": market, "plugin": name})

cfg, before = {}, None
if os.path.exists(path):
    with open(path) as f:
        before = f.read()
    try:
        cfg = json.loads(before)
    except ValueError as e:
        sys.exit(f"{path} does not parse ({e}); fix it by hand, nothing changed")
    if not isinstance(cfg, dict):
        sys.exit(f"{path} is not a JSON object; nothing changed")

entries = cfg.get("allowedChannelPlugins")
if not isinstance(entries, list):
    entries = []
for e in required:
    if e not in entries:
        entries.append(e)
cfg["allowedChannelPlugins"] = entries
cfg["channelsEnabled"] = True

after = json.dumps(cfg, indent=2) + "\n"
if after == before:
    print(f"{path}: already up to date")
else:
    if before is not None:
        backup = f"{path}.bak-{time.strftime('%Y%m%dT%H%M%SZ', time.gmtime())}"
        with open(backup, "w") as f:
            f.write(before)
        print(f"backup: {backup}")
    tmp = path + ".tmp"
    with open(tmp, "w") as f:
        f.write(after)
        f.flush()
        os.fsync(f.fileno())
    os.chmod(tmp, 0o644)
    os.replace(tmp, path)
    print(f"wrote {path}")
unlisted = sorted({f"{e['plugin']}@{e['marketplace']}" for e in seen if e not in entries})
if unlisted:
    print("NOT allowed, requested by running claude processes (add by hand only if the owner approves):",
          ", ".join(unlisted))
EOF
chown root:root "$FILE"
echo "--- $FILE"
cat "$FILE"
echo "Each claude picks this up at its next start. Ginarr's main bot adds peerq-channel then;"
echo "restart it when convenient (docs/scripts/aldaman-setup.md, step 08)."
