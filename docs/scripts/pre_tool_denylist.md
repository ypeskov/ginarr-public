# pre_tool_denylist.py

Layer 1 of SPEC.v3 §"Secrets and PII" — a runtime-level access-control hook. Runs on every `PreToolUse` event and denies the tool call when it targets a path on the denylist. Denied secrets never enter the model context, so they cannot leak via a reply or thinking trace.

## Wiring

`.claude/settings.json`:

```json
"PreToolUse": [
  {"matcher": "Read|Edit|Write|Bash|NotebookEdit|Grep",
   "hooks": [{"type": "command", "command": "python3 \"$CLAUDE_PROJECT_DIR/.claude/scripts/pre_tool_denylist.py\""}]}
]
```

The matcher scopes the hook to tools that can actually read or write file contents. `Grep` is one of them: with `output_mode: content` it prints matching lines, so it joined the matcher on 2026-10-20. `Glob` lists names only and passes through, as do `WebFetch` and the rest.

## Denylist

From SPEC.v3 §"Secrets and PII":

- **Basename patterns:** `.env*`, `*.pem`, `*.key`, `id_rsa*`, `credentials*`.
- **Directory prefixes:** `~/.ssh/`, `~/.aws/`, `~/.config/gcloud/`.
- **Exact file:** `~/.kube/config`.

### `.env.example` exception

`.env.example` is an explicit allowlist override: committed template, no secrets, documented in [`configuration.md`](../configuration.md). All other `.env*` variants are denied.

## Behaviour by tool

| Tool                      | Field checked                              | Notes |
|---------------------------|--------------------------------------------|-------|
| `Read` / `Edit` / `Write` | `tool_input.file_path`                     | Path normalised: `~` expanded, relative paths resolved against `hook_input.cwd`. |
| `NotebookEdit`            | `tool_input.notebook_path` or `file_path`  | Same normalisation. |
| `Bash`                    | `tool_input.command`                       | Token regex scan. Any token that looks like a path (contains `/`, or starts with `~` / `.`) is checked via the same matcher. Pure regex — no shell parsing. Best-effort defense in depth; complex shell constructs like `$(…)` can still slip through. |
| `Grep`                    | `tool_input.path`, `tool_input.glob`       | Denied when `path` is a denied file or inside a denied directory, or when any basename in `glob` (braces split) is a denied basename, e.g. `**/*.pem`. |

### Shell spelling of the same path (since 2026-10-20)

An audit found that ordinary shell spelling walked past the token scan: `cat $HOME/.aws/config`, `"$HOME"/.ssh/…`, `cd ~ && cat .ssh/known_hosts`, `tar -C ~ .ssh`, `~/.s""sh/config`. Before tokenising, the hook now expands `$HOME` / `${HOME}` to the real home directory and drops remaining quotes and backslashes (they only split words; the shell joins them back). Every relative token is checked against `hook_input.cwd` and also against `~`, because an in-command `cd ~` or `-C ~` moves the base the hook cannot follow. The cost is a deny for `cat .ssh/x` in any directory, which never names a legitimate file here. Other variables (`$X/.ssh` with `X=~`), `$(…)` and `eval` still slip through; the layer stays best-effort.

### Quoted globs are patterns, not paths (since 2026-10-17)

The token regex drops `*`, so `find … -name '*.key'` used to reduce to the token `.key` and was denied, although listing names reads no file contents. A glob inside quotes (`'*.key'`, `"id_rsa*"`, `--include='*.pem'`) is now treated as a pattern handed to a program: the shell does not expand it, so its basename part is not matched. Only its literal directory prefix (text before the first glob character, up to the last `/`) is checked, so `--include '~/.ssh/*'` is still denied. Unquoted globs keep the old behaviour, because the shell expands them into real files: `cat *.pem` and `cat /tmp/*.key` are denied. Quoted strings without glob characters are scanned as before (`cat '/tmp/host.key'` is denied).

A side effect worth knowing: a heredoc or inline script that merely mentions a denied path (for example a test string with `~/.ssh/`) is still denied as a whole `Bash` call. Edit such files with `Edit` / `Write`, which check only `file_path`.

## Output

On match, stdout is a single JSON object; exit code stays 0:

```json
{"hookSpecificOutput": {
  "hookEventName": "PreToolUse",
  "permissionDecision": "deny",
  "permissionDecisionReason": "[REDACTED: path in denylist]"
}}
```

Claude Code surfaces `permissionDecisionReason` to the model as the denied result, so the model sees only the stub — never the file contents.

On no match (or any internal exception) the script produces no output and exits 0, letting the runtime continue. Failing closed would break the bot over parsing quirks; failing open is consistent with the hook's "defense in depth" role alongside Layer 2+ redaction.

## Self-test

```
python3 .claude/scripts/pre_tool_denylist.py --self-test
```

Covers 49 cases: basename globs, directory prefixes, the `.env.example` override, unknown tools (pass-through), Bash deny + allow (including quoted vs unquoted globs, `$HOME` spellings, relative paths after `cd ~`), Grep path and glob filters, empty input.

## Degraded fallback

On a runtime without pre-tool interception (migration targets that lack `PreToolUse`), Layer 1 degrades to a convention: skill authors must avoid reading denylisted paths. Enforcement then falls back to Layers 2–4 only. See SPEC.v3 §"Layer 1 — path denylist".
