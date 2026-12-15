# Svitok deploy scripts

Production scripts and copies of the unit and Caddy config for the Svitok install on the server. This folder is the source of truth; `~/svitok/deploy/` holds symlinks to these files (plus the staged binary `vaultd.new`, not in git), so `sudo bash ~/svitok/deploy/<script>` keeps working. What each script does and when it is used: [`docs/svitok.md`](../../docs/svitok.md).
