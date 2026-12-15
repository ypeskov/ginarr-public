#!/usr/bin/env bash
# Step 2 follow-up: 02-codex.sh copied ~/.codex, but Codex stores absolute paths
# (rollout files, thread cwd, sandbox roots), so old chats failed to resume with
# "failed to resolve rollout path /home/ginarr/.codex/...". This script
# copies the Codex workspace (~/Documents/Codex) too and rewrites the three
# moved prefixes in aldaman's copy. Run as root. Idempotent. Backs up first.
set -euo pipefail

OWNER=ginarr
USER_NAME=aldaman
OLD=/home/$OWNER
NEW=/home/$USER_NAME
DST=$NEW/.codex

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }
[[ -d "$DST" ]] || { echo "$DST missing, run 02-codex.sh first" >&2; exit 1; }

user_ctl() { systemctl --user -M "$USER_NAME@" "$@"; }

# --- stop Codex under aldaman -------------------------------------------------
user_ctl stop codex-ensure.timer codex-ensure.service 2>/dev/null || true
pkill -u "$USER_NAME" -f '/\.codex/packages/.*/bin/codex' || true
for _ in $(seq 20); do
    pgrep -u "$USER_NAME" -f '/\.codex/packages/.*/bin/codex' >/dev/null || break
    sleep 1
done
pgrep -u "$USER_NAME" -f '/\.codex/packages/.*/bin/codex' >/dev/null && { echo "Codex still running" >&2; exit 1; }

# --- workspace ----------------------------------------------------------------
if [[ -d "$OLD/Documents/Codex" ]]; then
    mkdir -p "$NEW/Documents"
    rsync -a --ignore-existing "$OLD/Documents/Codex/" "$NEW/Documents/Codex/"
    chown -R "$USER_NAME:$USER_NAME" "$NEW/Documents"
    echo "workspace copied to $NEW/Documents/Codex"
fi

# --- rewrite paths --------------------------------------------------------------
stamp=$(date -u +%Y%m%dT%H%M%SZ)
backup="$NEW/.codex-backup-$stamp.tar.gz"
tar -C "$NEW" -czf "$backup" --exclude .codex/packages .codex
chown "$USER_NAME:$USER_NAME" "$backup"; chmod 0600 "$backup"
echo "backup: $backup"

python3 - "$DST" "$OLD" "$NEW" <<'EOF'
import glob, os, sqlite3, sys
dst, old, new = sys.argv[1:]
pairs = [(f"{old}/{p}", f"{new}/{p}") for p in (".codex/", "Documents/Codex", "Ginarr-codex")]

def fix(s):
    for a, b in pairs:
        s = s.replace(a, b)
    return s

# Text files: rollouts and indexes.
files = glob.glob(f"{dst}/sessions/**/*.jsonl", recursive=True) + glob.glob(f"{dst}/*.jsonl")
changed = 0
for f in files:
    with open(f, encoding="utf-8") as h:
        s = h.read()
    t = fix(s)
    if t != s:
        st = os.stat(f)
        with open(f, "w", encoding="utf-8") as h:
            h.write(t)
        os.chown(f, st.st_uid, st.st_gid)
        changed += 1
print(f"text files rewritten: {changed}")

# SQLite: every text column of every table.
for db in glob.glob(f"{dst}/*.sqlite"):
    con = sqlite3.connect(db)
    total = 0
    for (t,) in con.execute("select name from sqlite_master where type='table' and name not like 'sqlite_%'"):
        for col in [r[1] for r in con.execute(f'pragma table_info("{t}")')]:
            for a, b in pairs:
                cur = con.execute(
                    f'update "{t}" set "{col}" = replace("{col}", ?, ?) '
                    f'where typeof("{col}") = \'text\' and instr("{col}", ?) > 0', (a, b, a))
                total += cur.rowcount
    con.commit()
    con.execute("pragma wal_checkpoint(truncate)")
    con.close()
    if total:
        print(f"{os.path.basename(db)}: {total} cells")
EOF
chown -R "$USER_NAME:$USER_NAME" "$DST"

# --- check and restart ----------------------------------------------------------
left=$(grep -rl "$OLD/.codex/" "$DST/sessions" 2>/dev/null | wc -l || true)
echo "rollout files still pointing at $OLD/.codex: $left"
user_ctl start codex-ensure.timer
user_ctl start codex-ensure.service
user_ctl is-active codex-ensure.timer
echo "done; try resuming the old chat"
