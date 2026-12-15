# peerq-rs — Rust port of peerq (archived)

`apps/archive/peerq-rs/` is a Rust port of [`peerq`](peerq.md), kept for the record. It is **not deployed** and not maintained: on 2026-10-22 the owner decided the Go build stays the production version (`/usr/local/bin/peerq`, both systemd units). Go-side changes are not mirrored here; the port matches Go as of commit 550cf9b.

The goal is the same contracts, not the same bytes: CLI commands, flags and exit codes, config files, the JSON API, the MCP tools (names, arguments, results, error conditions), bearer and loopback checks, and the `events.jsonl` format. Go and Rust can replace each other over the same data and worker state dirs.

## How it is built

- MCP is the official Rust SDK, `rmcp` 3.6. The five tools are defined once with its macros: the argument structs give both the input schema (schemars) and the argument check (serde), the result types the output schema. A tool with bad arguments answers with an `isError` result, as the Go SDK does, not with a protocol error.
- Server: hyper 1 on one loopback listener. `/mcp` goes to rmcp's streamable HTTP service, which is a plain tower service, so there is no web framework (axum) in between. The Go checks run first for every path: `Origin` and `Host` must be loopback, and the bearer token names the participant. That identity reaches the tools through the request's extensions. A session is bound to the token that opened it; another token gets 403. Same listen address and path as Go.
- Client (`ask`, `reply`, `inbox`, `close`): rmcp's client over its reqwest transport, plain HTTP only (no TLS features). The JSON API client (`wait`, `read`, `status`, `retry`, the worker) is a small hyper client.
- Runtime: tokio with one thread. File work runs on tokio's blocking pool: journal appends with their fsync, `state.json`, run logs, and `sessions.json`. A stalled disk then cannot stop timers, signals or other slots. The store's lock still orders the journal, and a caller hears "accepted" only after the fsync.
- Build: `apps/archive/peerq-rs/build.sh` (needs `~/.cargo/bin`, rustup in the home dir). Release profile: `opt-level="s"`, LTO, one codegen unit, strip, `panic=abort`.

## Tests

- `cargo test`: the 50 ported Go tests, checks of the Go-compatibility helpers, regression tests for the 2026-10-22 review below (`src/tests/rustfix.rs`), and `tests/e2e.rs`, which runs the real server, the rmcp client, the worker and a fake agent. One ported test changed: `wait_sees_earlier_reply` follows the store's new `wait_for(…, deadline)` signature. No test had asserted byte-identical MCP output.
- `tests/contract.rs` drives a server binary with rmcp's client and with raw HTTP. It checks the handshake (server name, instructions, negotiated version, capabilities), `tools/list` (the same five tools, argument types, required arguments, `additionalProperties: false`, output schemas), the success and error paths of every tool, notifications, ping, `logging/setLevel`, sessions (the owner's token only, 404 for unknown or deleted ones, the GET stream), 401 and loopback 403s, the version header, the 2026-07-28 probe, and a client that keeps working across a server restart. It always runs against the Rust build. With `PEERQ_GO_BIN=<Go build>` it runs the same checks against the Go server, and both pass.

## Deviations from the Go server

Everything a client acts on in normal use matches. What differs, all on malformed or unusual input:

- **Protocol versions**: both serve 2024-11-05 to 2025-11-25. A `server/discover` probe for 2026-07-28 gets JSON-RPC error -32022 (HTTP 400). Go answers it with a list of the older versions instead. Either way the client falls back to `initialize`; Claude Code does. An `initialize` that asks for 2026-07-28 is negotiated down to 2025-11-25 here; Go refuses it with -32022.
- **Error texts**: tool argument errors read `invalid arguments: …` (a type check from the schema, then serde), not jsonschema-go's wording. The CLI's MCP transport errors are worded differently too (`calling "initialize": …`). Exit codes are the same.
- **Status codes for refusals**: an unknown method gets JSON-RPC -32601 in HTTP 200 (Go: HTTP 400). Arguments that are not an object, or `tools/call` without params, get -32601 (Go: an `isError` result or HTTP 400). A body that is not JSON, a JSON-RPC batch, a null id or a wrong `jsonrpc` tag gets 415 (Go: 400). rmcp does not take batches at all; Go takes them before 2025-06-18, and no client of ours sends them. A request without the right `Accept` header gets 406 (Go: 400).
- **Sessions**: ids are UUIDs. `DELETE` answers 202 (Go: 204). Without a session, everything except `initialize` gets HTTP 400; Go answers `ping` and sends JSON-RPC errors for the rest. A second `initialize` inside a session is answered rather than refused. Sessions idle for an hour are dropped; Go keeps them until `DELETE`. The hour is a leak guard well past the 25-minute lease. Streams carry rmcp's priming events and 15-second keep-alives. The Rust CLI also opens the standalone GET stream, which the Go CLI turns off.
- **Output schemas** are schemars' (draft 2020-12, `format: int64`, `default` keys, fewer `required` fields), not the Go SDK's. They describe the same objects, and the structured content is the same.
- Older ones: some malformed-JSON error texts in the JSON API, case-sensitive config keys, no HTTP path cleaning, a plain-HTTP client only.

## Review fixes (Aldaman, 2026-10-22)

- If a child of the agent keeps stderr open, the reader is now stopped and awaited after `WaitDelay` (10 s), so its pipe closes. When the agent otherwise exited 0, the run ends as `exec: WaitDelay expired before I/O complete` (transient), like Go's `cmd.Wait`.
- Blocking file I/O no longer runs on the runtime thread (see Runtime above). A claim that has been written to the journal is always handed out: the long-poll deadline is checked only between attempts, never during one.
- `peerq serve -é` reports an unknown flag and exits 2. It used to panic (exit 134).
- `null` for a scalar or struct field in `serve.json` or `worker.json` keeps its default, e.g. `{"timeout": null}` keeps 20m. A `null` slice or map is empty. This is how Go's `json.Unmarshal` treats a value that holds the defaults.

## Verified

- The Go-Rust swap scenarios (Go only, Rust only, Go-Rust-Go, Rust-Go-Rust over one data dir and one worker state dir; a fake agent replies with the other build's CLI, so each MCP client talks to the other build's server) all pass.
- CLI cases: the Go CLI prints the same output and exit codes against either server. The Rust CLI differs from the Go CLI only in MCP transport error texts and the version string.
- The same 48 raw MCP requests were sent to both servers, with each answer reduced to what a client acts on. 31 match, including `tools/list`, every tool result and the session rules. The 17 that differ are listed under Deviations.
- Claude Code 2.1.300 as a real MCP client, against a test Rust server on a spare port. It probed `server/discover`, fell back on -32022, then ran `initialize` (2025-11-25), `tools/list` and `tools/call read`, and got the thread back.
- Codex CLI 0.163.0, the worker's version, with an empty `CODEX_HOME` under `ginarr`. It ran `initialize`, `initialized`, the GET stream, `tools/list` and `DELETE` against the test server. It never called a tool, because no model login was used; Aldaman's own Codex is not readable from `ginarr`.
- Not verified: Codex calling `read` or `reply` on the Rust server, systemd units, long-running memory, and a real disk stall (the test holds the store's lock to simulate one).

## Measurements (2026-10-22, this host, aarch64)

| | Go | Rust, hand-written MCP | Rust, rmcp |
|---|---|---|---|
| stripped binary | 9.1 MB | 2.56 MB | 4.59 MB |
| cold release build (deps fetched) | 13 s | 44.2 s | 98.7 s |
| one-file rebuild, committed profile | 0.7 s | 34.3 s | 67.0 s |
| one-file rebuild, default release | | 8.3 s | 18.3 s |
| `cargo test`, warm / after a one-file change | | 1.6 s / 4.2 s | 3.1 s / 8.3 s |
| serve RSS, threads after 20 jobs (idle) | 15.5 MB, 13 (10.3 MB, 7) | 4.0 MB, 1 | 9.8 MB, 2 (7.0 MB, 2) |
| worker RSS, threads after 20 jobs (idle) | 12.3 MB, 10 (9.7 MB, 8) | 3.9 MB, 1 | 9.1 MB, 3 (4.7 MB, 1) |
| non-test lines | | 6,057 | 5,809 (MCP: 893 + `tools.json` → 385) |
| crates compiled | | 48 | 131 |

Go's build times are from the earlier run the same day; everything else was measured again. Most of the RSS growth is glibc's per-thread malloc arenas in the blocking pool's threads. With `MALLOC_ARENA_MAX=1`, serve is 6.0 MB and the worker 5.0 MB after 20 jobs. About 25 of the added crates (url, idna, ICU, tower-http) come from reqwest, the HTTP client under rmcp's client transport. An rmcp `StreamableHttpClient` implemented on the existing hyper client would drop them; that was not tried. Twenty ask/answer jobs took 0.80 s on Rust and 1.07 s on Go.
