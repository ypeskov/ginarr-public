#!/usr/bin/env bash
# Step 3 of the Aldaman setup: acceptance checks from docs/roadmap/aldaman.md,
# run as root, each check executed as the user it is about. Changes nothing
# except two probe files it deletes again. Exit code = number of failures.
set -uo pipefail

OWNER=ginarr
USER_NAME=aldaman
SRV=/srv/$USER_NAME
fail=0

as_user()  { sudo -u "$USER_NAME" -- "$@" >/dev/null 2>&1; }
as_owner() { sudo -u "$OWNER" -- "$@" >/dev/null 2>&1; }
ok()   { printf 'ok    %s\n' "$1"; }
bad()  { printf 'FAIL  %s\n' "$1"; fail=$((fail + 1)); }
want_yes() { local d=$1; shift; if "$@"; then ok "$d"; else bad "$d"; fi; }
want_no()  { local d=$1; shift; if "$@"; then bad "$d"; else ok "$d"; fi; }

[[ $EUID -eq 0 ]] || { echo "run as root" >&2; exit 1; }

want_yes "aldaman reads the vault"            as_user test -r "$SRV/vault/Auto-Wiki/wiki/entities/_owner.md"
want_yes "aldaman reads the Ginarr repo"      as_user test -r "$SRV/ginarr/CLAUDE.md"
want_no  "aldaman cannot write the vault"     as_user touch "$SRV/vault/.aldaman-probe"
want_no  "aldaman cannot write the repo"      as_user touch "$SRV/ginarr/.aldaman-probe"
want_no  "aldaman cannot list /home/$OWNER"   as_user ls "/home/$OWNER"
want_no  "aldaman cannot reach ~$OWNER/.claude" as_user ls "/home/$OWNER/.claude"
want_no  "aldaman cannot use docker"          as_user docker ps
want_no  "aldaman has no sudo"                as_user sudo -n true
want_yes "aldaman reads shared/ginarr"        as_user test -r "$SRV/shared/ginarr/codex-advisor-proposal.md"
want_no  "aldaman cannot write shared/ginarr" as_user touch "$SRV/shared/ginarr/.aldaman-probe"
want_yes "aldaman writes shared/aldaman"      as_user touch "$SRV/shared/aldaman/.probe"
want_yes "ginarr reads aldaman's new file"    as_owner test -r "/home/$OWNER/shared/aldaman/.probe"
rm -f "/home/$OWNER/shared/aldaman/.probe"
want_no  "ginarr cannot write shared/aldaman" as_owner touch "/home/$OWNER/shared/aldaman/.probe2"
rm -f "/home/$OWNER/shared/aldaman/.probe2"

for m in vault ginarr shared; do
    want_yes "$SRV/$m is in fstab (survives reboot)" grep -qsE "[[:space:]]$SRV/$m[[:space:]]" /etc/fstab
done

want_yes "codex runs as aldaman"     pgrep -u "$USER_NAME" -f '/\.codex/packages/.*/bin/codex'
want_no  "no codex left as $OWNER"   pgrep -u "$OWNER"     -f '/\.codex/packages/.*/bin/codex'
want_yes "codex-ensure.timer active" systemctl --user -M "$USER_NAME@" is-active --quiet codex-ensure.timer
want_yes "codex login is valid"      sudo -iu "$USER_NAME" codex login status

echo "failures: $fail"
exit "$fail"
