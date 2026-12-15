#!/usr/bin/env bash
# Live check that log_event.py resets /nolog and /redact only when the main
# bot's own process starts (docs/scripts/log_event.md). Runs real `claude -p`
# sessions with the project hooks, on isolated fixtures: GINARR_CHANNELS_DIR
# and GINARR_VAULT_ROOT point into a fresh scratch dir, so the owner's live
# pause, redact list and day log are never touched. Costs a few Haiku turns.
#
#   log_event_reset_live_test.sh <parent-dir>   (a run dir is made inside it)
#
# Cases (fixtures re-seeded before each; the files are the reset oracle):
#   N1  plain claude -p, marker unset                    -> files kept
#   P1  marked start: export GINARR_MAIN_PID=$$; exec     -> files gone
#   P2  marked resume of P1's session (the bot's path)    -> files gone
#   N2  marked parent claude -p runs, through its Bash tool, a child claude -p
#       (startup, then --resume) that inherits the marker -> files kept
# Then every session start is asserted from a dump hook (source, marker, real
# process chain) and from the production logger's records in the scratch
# vault. Throwaway transcripts are deleted by session id on any exit.
set -uo pipefail

REPO=$(cd "$(dirname "$(readlink -f "$0")")/../.." && pwd)
PARENT=$(readlink -f "${1:?parent dir for the run}")
[[ $PARENT =~ ^/[A-Za-z0-9/._-]+$ ]] || { echo "use a plain absolute path (no spaces or shell characters)" >&2; exit 2; }
mkdir -p "$PARENT"
T=$(mktemp -d "$PARENT/reset-test.XXXXXX")
MODEL=${MODEL:-haiku}
mkdir -p "$T/channels" "$T/vault/logs" "$T/dumps"
export GINARR_CHANNELS_DIR=$T/channels GINARR_VAULT_ROOT=$T/vault DUMP_DIR=$T/dumps
unset GINARR_MAIN_PID
# A claude -p that inherits the bot's state dir starts a second Telegram poller.
unset TELEGRAM_STATE_DIR

sid() { python3 -c 'import uuid; print(uuid.uuid4())'; }
S1=$(sid); S2=$(sid); S3=$(sid); S4=$(sid)
PROJ="$HOME/.claude/projects/$(printf '%s' "$REPO" | tr / -)"
cleanup() {
    for s in "$S1" "$S2" "$S3" "$S4"; do rm -f "$PROJ/$s.jsonl"; rm -rf "${PROJ:?}/$s"; done
    echo "throwaway transcripts removed; diagnostics kept in $T"
}
trap cleanup EXIT
printf '%s\n' "N1=$S1" "P=$S2" "N2parent=$S3" "N2child=$S4" | tee "$T/sessions"

cat > "$T/dump.py" <<'EOF'
import json, os, sys, time
d = json.load(sys.stdin)
chain, pid = [], os.getppid()
while pid > 1 and len(chain) < 64:
    try:
        st = open(f"/proc/{pid}/stat").read()
    except OSError:
        break
    chain.append([pid, st[st.index("(") + 1:st.rindex(")")]])
    pid = int(st[st.rindex(")") + 2:].split()[1])
out = {"session_id": d.get("session_id"), "source": d.get("source"),
       "marker": os.environ.get("GINARR_MAIN_PID"), "chain": chain}
name = f"{time.time_ns()}-{d.get('session_id')}-{d.get('source')}.json"
with open(os.path.join(os.environ["DUMP_DIR"], name), "w") as f:
    f.write(json.dumps(out))
EOF
cat > "$T/settings.json" <<EOF
{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "python3 $T/dump.py"}]}]}}
EOF

seed() {
    printf 'paused\n' > "$T/channels/.nolog"
    printf 'on\n' > "$T/channels/.nolog.state"
    printf 'canary-%s\n' "$RANDOM$RANDOM" > "$T/channels/.redact-list"
    (cd "$T/channels" && sha256sum .nolog .nolog.state .redact-list) > "$T/seed.sum"
}
kept() { (cd "$T/channels" && sha256sum --quiet -c "$T/seed.sum") >/dev/null 2>&1; }
gone() { [[ ! -e $T/channels/.nolog && ! -e $T/channels/.nolog.state && ! -e $T/channels/.redact-list ]]; }

fails=0
case_result() {  # label, claude exit code, expectation (kept|gone)
    if [[ $2 -ne 0 ]]; then
        echo "FAIL $1: claude exited $2 (see $T/claude.log)"; fails=$((fails + 1))
    elif "$3"; then
        echo "PASS $1 ($3)"
    else
        echo "FAIL $1 (expected $3)"; fails=$((fails + 1))
    fi
}
export MODEL T S2 S3 S4
cd "$REPO"

seed
env -u GINARR_MAIN_PID claude -p "say ok" --model "$MODEL" --settings "$T/settings.json" --session-id "$S1" >> "$T/claude.log" 2>&1
case_result "N1 plain startup" $? kept

seed
bash -c 'export GINARR_MAIN_PID=$$; exec claude -p "say ok" --model "$MODEL" --settings "$T/settings.json" --session-id "$S2"' >> "$T/claude.log" 2>&1
case_result "P1 marked startup" $? gone

seed
bash -c 'export GINARR_MAIN_PID=$$; exec claude -p "say ok" --model "$MODEL" --settings "$T/settings.json" --resume "$S2"' >> "$T/claude.log" 2>&1
case_result "P2 marked resume" $? gone

# N2: seeds after the parent's own SessionStart, then starts and resumes a
# nested claude -p; each step records its exit code and the file check.
cat > "$T/nested.sh" <<EOF
#!/usr/bin/env bash
set -u
cd "$REPO"
C="$T/channels"
seed() {
    printf 'paused\\n' > "\$C/.nolog"; printf 'on\\n' > "\$C/.nolog.state"
    printf 'canary-%s\\n' "\$RANDOM\$RANDOM" > "\$C/.redact-list"
    (cd "\$C" && sha256sum .nolog .nolog.state .redact-list) > "$T/nested.sum"
}
kept() { (cd "\$C" && sha256sum --quiet -c "$T/nested.sum") >/dev/null 2>&1; }
echo "marker=\${GINARR_MAIN_PID:-unset}" > "$T/nested.result"
for step in startup resume; do
    seed
    if [[ \$step == startup ]]; then flag=(--session-id "$S4"); else flag=(--resume "$S4"); fi
    claude -p "say ok" --model "$MODEL" --settings "$T/settings.json" "\${flag[@]}" >> "$T/claude.log" 2>&1
    rc=\$?
    if kept; then k=kept; else k=CHANGED; fi
    echo "\$step exit=\$rc \$k" >> "$T/nested.result"
done
EOF
chmod +x "$T/nested.sh"
bash -c 'export GINARR_MAIN_PID=$$; exec claude -p "Run this exact command with the Bash tool, then reply done: bash $T/nested.sh" --model "$MODEL" --settings "$T/settings.json" --allowedTools Bash --session-id "$S3"' >> "$T/claude.log" 2>&1
prc=$?
cat "$T/nested.result" 2>/dev/null || echo "nested.result missing"
if [[ $prc -eq 0 ]] && grep -qx "startup exit=0 kept" "$T/nested.result" 2>/dev/null \
        && grep -qx "resume exit=0 kept" "$T/nested.result"; then
    echo "PASS N2 nested child under a marked parent (kept)"
else
    echo "FAIL N2 nested child (parent exit $prc)"; fails=$((fails + 1))
fi

# Every start must be what the case claims: source, marker and ancestry from
# the dumps, and the production logger's bot_started per session.
python3 - "$T" "$S1" "$S2" "$S3" "$S4" <<'EOF' || fails=$((fails + 1))
import json, os, sys
T, S1, S2, S3, S4 = sys.argv[1:]
dumps = {}
for f in sorted(os.listdir(f"{T}/dumps")):
    d = json.load(open(f"{T}/dumps/{f}"))
    dumps.setdefault(d["session_id"], []).append(d)
started, errors = {}, 0
for root, _, files in os.walk(f"{T}/vault/logs"):
    for f in files:
        if f.endswith(".jsonl"):
            for line in open(os.path.join(root, f)):
                e = json.loads(line)
                if e.get("content") == "bot_started":
                    s = (e.get("meta") or {}).get("session_id", "")
                    started[s] = started.get(s, 0) + 1
                errors += e.get("content") == "hook_error"
bad = []
def claudes(d):
    return [p for p, c in d["chain"] if c == "claude"]
def check(sid, label, sources, rule):
    ds = dumps.get(sid, [])
    got = sorted(d["source"] for d in ds)
    if got != sorted(sources):
        bad.append(f"{label}: sources {got}, want {sorted(sources)}")
    if started.get(sid, 0) != len(sources):
        bad.append(f"{label}: bot_started {started.get(sid, 0)}, want {len(sources)}")
    for d in ds:
        why = rule(d)
        if why:
            bad.append(f"{label} {d['source']}: {why}; chain {d['chain'][:6]}")
        print(f"{label:9} {d['source']:7} marker={d['marker']} claudes={claudes(d)}")
def unmarked(d):
    return "marker set" if d["marker"] else None
def marked_self(d):
    cs = claudes(d)
    if not (d["marker"] or "").isdigit():
        return "no marker"
    return None if cs and cs[0] == int(d["marker"]) else "closest claude is not the marker"
s3 = [d["marker"] for d in dumps.get(S3, [])]
def nested(d):
    cs = claudes(d)
    if not (d["marker"] or "").isdigit():
        return "marker not inherited"
    m = int(d["marker"])
    if not cs or cs[0] == m:
        return "closest claude equals the marker"
    if m not in cs[1:]:
        return "marked parent is not a farther ancestor"
    if [d["marker"]] != s3[:1]:
        return f"marker {d['marker']} differs from the parent's {s3}"
    return None
check(S1, "N1", ["startup"], unmarked)
check(S2, "P1/P2", ["startup", "resume"], marked_self)
check(S3, "N2parent", ["startup"], marked_self)
check(S4, "N2child", ["startup", "resume"], nested)
if errors:
    bad.append(f"hook_error records: {errors}")
for b in bad:
    print("FAIL", b)
print("PASS session starts, ancestry and logger records" if not bad else f"{len(bad)} start assertions failed")
sys.exit(1 if bad else 0)
EOF

[[ $fails -eq 0 ]] && echo "ALL PASS" || { echo "$fails FAILED"; exit 1; }
