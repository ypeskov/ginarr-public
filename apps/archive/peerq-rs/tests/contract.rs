//! Contract checks of the MCP endpoint, run against a server binary: the
//! Rust build always, the Go build too when PEERQ_GO_BIN names one (built
//! with ../../peerq/build.sh's flags). The same checks run against both. They
//! test what clients rely on, not bytes: the handshake, the tool set and its
//! arguments, results and errors of every tool, notifications, sessions,
//! bearer and origin checks, and a client riding out a server restart. The
//! client is rmcp's (the official Rust SDK), plus raw HTTP for the transport.

use rmcp::model::{CallToolRequestParams, CallToolResult, ClientCapabilities, ClientConfig, Implementation};
use rmcp::service::RunningService;
use rmcp::transport::StreamableHttpClientTransport;
use rmcp::transport::streamable_http_client::StreamableHttpClientTransportConfig;
use rmcp::{RoleClient, ServiceExt};
use serde_json::{Value, json};
use std::collections::{BTreeMap, BTreeSet};
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};

const TOK_G: &str = "ginarr-token";
const TOK_A: &str = "aldaman-token";
const RUST_BIN: &str = env!("CARGO_BIN_EXE_peerq");

// --- a server process ---------------------------------------------------------------

struct Server {
    bin: String,
    dir: String,
    port: u16,
    child: Option<tokio::process::Child>,
}

fn free_port() -> u16 {
    std::net::TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port()
}

impl Server {
    async fn start(bin: &str) -> Server {
        let mut b = [0u8; 8];
        peerq::gofmt::rand_fill(&mut b);
        let dir = std::env::temp_dir().join(format!("peerq-contract-{}", peerq::gofmt::hex(&b)));
        std::fs::create_dir_all(&dir).unwrap();
        let mut s = Server { bin: bin.into(), dir: dir.to_string_lossy().into_owned(), port: free_port(), child: None };
        let cfg = json!({
            "listen": format!("127.0.0.1:{}", s.port),
            "data": format!("{}/data", s.dir),
            "participants": {
                "ginarr": {"token_sha256": peerq::config::sha256_hex(TOK_G)},
                "aldaman": {"token_sha256": peerq::config::sha256_hex(TOK_A), "worker": true},
            },
        });
        std::fs::write(format!("{}/serve.json", s.dir), cfg.to_string()).unwrap();
        s.run().await;
        s
    }

    async fn run(&mut self) {
        let log =
            std::fs::OpenOptions::new().create(true).append(true).open(format!("{}/serve.log", self.dir)).unwrap();
        let child = tokio::process::Command::new(&self.bin)
            .args(["serve", "-config", &format!("{}/serve.json", self.dir)])
            .stderr(log)
            .kill_on_drop(true)
            .spawn()
            .unwrap();
        self.child = Some(child);
        for _ in 0..100 {
            if let Ok(r) = peerq::http::request("GET", &format!("{}/healthz", self.url()), &[], None, None).await
                && r.status == 200
            {
                return;
            }
            tokio::time::sleep(Duration::from_millis(30)).await;
        }
        panic!("{} serve did not come up", self.bin);
    }

    async fn stop(&mut self) {
        if let Some(mut c) = self.child.take() {
            // SAFETY: signalling our own child.
            unsafe { libc::kill(c.id().unwrap() as i32, libc::SIGTERM) };
            let _ = tokio::time::timeout(Duration::from_secs(10), c.wait()).await;
        }
    }

    fn url(&self) -> String {
        format!("http://127.0.0.1:{}", self.port)
    }
}

impl Drop for Server {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

// --- the rmcp client -------------------------------------------------------------------

type Client = RunningService<RoleClient, ClientConfig>;

async fn connect(url: &str, token: &str) -> Client {
    let mut tc = StreamableHttpClientTransportConfig::with_uri(format!("{url}/mcp"));
    tc.auth_header = Some(token.into());
    let info = ClientConfig::new(ClientCapabilities::default(), Implementation::new("contract", "1"));
    info.serve(StreamableHttpClientTransport::from_config(tc)).await.expect("connect")
}

async fn call(c: &Client, name: &str, args: Value) -> Result<CallToolResult, rmcp::ServiceError> {
    let args = match args {
        Value::Object(m) => m,
        _ => panic!("args must be an object"),
    };
    c.call_tool(CallToolRequestParams::new(name.to_string()).with_arguments(args)).await
}

/// A successful tool call's structured content.
async fn ok(c: &Client, name: &str, args: Value) -> Value {
    let r = call(c, name, args.clone()).await.unwrap_or_else(|e| panic!("{name} {args}: {e}"));
    assert_ne!(r.is_error, Some(true), "{name} {args}: {}", text(&r));
    r.structured_content.unwrap_or_else(|| panic!("{name}: no structured content"))
}

/// A tool error's text.
async fn tool_err(c: &Client, name: &str, args: Value) -> String {
    let r = call(c, name, args.clone()).await.unwrap_or_else(|e| panic!("{name} {args}: protocol error {e}"));
    assert_eq!(r.is_error, Some(true), "{name} {args} should fail, got {:?}", r.structured_content);
    text(&r)
}

fn text(r: &CallToolResult) -> String {
    r.content.iter().filter_map(|c| c.as_text().map(|t| t.text.clone())).collect::<Vec<_>>().join("; ")
}

// --- raw HTTP ---------------------------------------------------------------------------

struct Raw {
    status: u16,
    headers: BTreeMap<String, String>,
    body: String,
}

/// One HTTP/1.1 request written by hand, so Host and Origin can be anything.
/// The body is read until the server closes or `wait` passes (SSE streams).
async fn raw(port: u16, method: &str, headers: &[(&str, &str)], body: Option<&str>, wait: Duration) -> Raw {
    let mut s = tokio::net::TcpStream::connect(("127.0.0.1", port)).await.unwrap();
    let mut req = format!("{method} /mcp HTTP/1.1\r\nConnection: close\r\n");
    if !headers.iter().any(|(k, _)| k.eq_ignore_ascii_case("host")) {
        req += &format!("Host: 127.0.0.1:{port}\r\n");
    }
    for (k, v) in headers {
        req += &format!("{k}: {v}\r\n");
    }
    if let Some(b) = body {
        req += &format!("Content-Length: {}\r\n\r\n{b}", b.len());
    } else {
        req += "\r\n";
    }
    s.write_all(req.as_bytes()).await.unwrap();
    let mut buf = Vec::new();
    let _ = tokio::time::timeout(wait, s.read_to_end(&mut buf)).await;
    let text = String::from_utf8_lossy(&buf).into_owned();
    let (head, rest) = text.split_once("\r\n\r\n").unwrap_or((&text, ""));
    let mut lines = head.split("\r\n");
    let status = lines.next().and_then(|l| l.split(' ').nth(1)).and_then(|c| c.parse().ok()).unwrap_or(0);
    let headers =
        lines.filter_map(|l| l.split_once(':')).map(|(k, v)| (k.trim().to_lowercase(), v.trim().to_string())).collect();
    Raw { status, headers, body: rest.to_string() }
}

/// The JSON-RPC messages in a body, SSE or plain JSON (chunk sizes and SSE
/// framing are skipped by keeping only lines that parse as JSON objects).
fn messages(body: &str) -> Vec<Value> {
    let mut out = Vec::new();
    for l in body.lines() {
        let l = l.strip_prefix("data:").map(str::trim_start).unwrap_or(l);
        if let Ok(v @ Value::Object(_)) = serde_json::from_str::<Value>(l) {
            out.push(v);
        }
    }
    out
}

fn reply_to(body: &str, id: i64) -> Option<Value> {
    messages(body).into_iter().find(|m| m.get("id").and_then(Value::as_i64) == Some(id))
}

const ACCEPT: (&str, &str) = ("Accept", "application/json, text/event-stream");
const JSON: (&str, &str) = ("Content-Type", "application/json");
const PV: (&str, &str) = ("Mcp-Protocol-Version", "2025-11-25");

fn init_body(id: i64) -> String {
    json!({"jsonrpc": "2.0", "id": id, "method": "initialize",
        "params": {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "raw", "version": "1"}}})
    .to_string()
}

// --- the checks ------------------------------------------------------------------------------

/// What each tool's input schema must say: property -> JSON type, and the
/// required ones. The Go server's inferred schemas are the reference.
fn expected_tools() -> BTreeMap<&'static str, (BTreeMap<&'static str, &'static str>, BTreeSet<&'static str>)> {
    let s = "string";
    let i = "integer";
    BTreeMap::from([
        (
            "ask",
            (
                BTreeMap::from([
                    ("to", s),
                    ("subject", s),
                    ("kind", s),
                    ("body", s),
                    ("request_id", s),
                    ("model", s),
                    ("effort", s),
                    ("priority", s),
                ]),
                BTreeSet::from(["to", "subject", "body"]),
            ),
        ),
        (
            "reply",
            (
                BTreeMap::from([
                    ("thread", s),
                    ("in_reply_to", i),
                    ("body", s),
                    ("request_id", s),
                    ("model", s),
                    ("effort", s),
                    ("priority", s),
                ]),
                BTreeSet::from(["thread", "body"]),
            ),
        ),
        ("read", (BTreeMap::from([("thread", s), ("after_seq", i), ("limit", i)]), BTreeSet::from(["thread"]))),
        ("inbox", (BTreeMap::new(), BTreeSet::new())),
        ("close", (BTreeMap::from([("thread", s)]), BTreeSet::from(["thread"]))),
    ])
}

async fn check_handshake_and_tools(srv: &Server, g: &Client) {
    let info = g.peer_info().expect("server info");
    assert_eq!(info.server_info.as_ref().map(|s| s.name.as_str()), Some("peer-queue"));
    assert_eq!(info.instructions.as_deref(), Some(peerq::mcp::INSTRUCTIONS));
    assert_eq!(info.protocol_version.as_str(), "2025-11-25", "negotiated version");
    assert!(info.capabilities.tools.is_some() && info.capabilities.logging.is_some(), "{:?}", info.capabilities);

    let tools = g.list_all_tools().await.expect("tools/list");
    let got: BTreeSet<String> = tools.iter().map(|t| t.name.to_string()).collect();
    let want = expected_tools();
    assert_eq!(got, want.keys().map(|k| k.to_string()).collect(), "{}: tool set", srv.bin);
    for t in &tools {
        let (props, required) = &want[t.name.as_ref()];
        let schema = Value::Object((*t.input_schema).clone());
        assert_eq!(schema["type"], "object", "{}", t.name);
        assert_eq!(schema["additionalProperties"], false, "{}: extra arguments must be refused", t.name);
        let p = schema.get("properties").and_then(Value::as_object).cloned().unwrap_or_default();
        let types: BTreeMap<&str, &str> =
            p.iter().map(|(k, v)| (k.as_str(), v["type"].as_str().unwrap_or("?"))).collect();
        assert_eq!(&types, props, "{}: argument types", t.name);
        for (k, v) in &p {
            assert!(v["description"].as_str().is_some_and(|d| !d.is_empty()), "{}.{k}: no description", t.name);
        }
        let req: BTreeSet<&str> = schema
            .get("required")
            .and_then(Value::as_array)
            .map(|a| a.iter().filter_map(Value::as_str).collect())
            .unwrap_or_default();
        assert_eq!(&req, required, "{}: required arguments", t.name);
        assert!(t.description.as_deref().is_some_and(|d| !d.is_empty()), "{}: no description", t.name);
        let out = t.output_schema.as_ref().unwrap_or_else(|| panic!("{}: no output schema", t.name));
        assert_eq!(out.get("type"), Some(&json!("object")), "{}: output schema", t.name);
    }
}

/// Every tool's success and error paths; returns the thread opened.
async fn check_tools(g: &Client, a: &Client) -> String {
    let m = ok(g, "ask", json!({"to": "aldaman", "subject": "contract", "body": "q1", "request_id": "c1"})).await;
    let thread = m["thread"].as_str().unwrap().to_string();
    assert!(!thread.is_empty());
    assert_eq!(
        (&m["seq"], &m["from"], &m["to"], &m["kind"], &m["body"]),
        (&json!(1), &json!("ginarr"), &json!("aldaman"), &json!("question"), &json!("q1"))
    );
    assert!(m["created"].as_str().is_some_and(|c| c.contains('T')), "created: {m}");
    // request_id makes ask idempotent; the same id for other content is refused
    let again = ok(g, "ask", json!({"to": "aldaman", "subject": "contract", "body": "q1", "request_id": "c1"})).await;
    assert_eq!((&again["thread"], &again["seq"]), (&m["thread"], &m["seq"]));
    let e =
        tool_err(g, "ask", json!({"to": "aldaman", "subject": "contract", "body": "other", "request_id": "c1"})).await;
    assert!(e.contains("already used"), "{e}");

    let v = ok(g, "read", json!({"thread": thread})).await;
    assert_eq!(
        (&v["status"], &v["author"], &v["peer"], &v["subject"]),
        (&json!("open"), &json!("ginarr"), &json!("aldaman"), &json!("contract"))
    );
    assert_eq!(v["messages"].as_array().map(Vec::len), Some(1));
    let v = ok(g, "read", json!({"thread": thread, "after_seq": 1})).await;
    assert!(v["messages"].as_array().is_none_or(Vec::is_empty), "after_seq: {v}");

    let ib = ok(a, "inbox", json!({})).await;
    let items = ib["items"].as_array().expect("aldaman's inbox lists the question");
    assert!(items.iter().any(|i| i["thread"] == thread.as_str() && i["seq"] == 1 && i["from"] == "ginarr"), "{ib}");
    assert!(ok(g, "inbox", json!({})).await["items"].is_null(), "nothing waits for ginarr: items is null");

    let r = ok(a, "reply", json!({"thread": thread, "body": "a1"})).await;
    assert_eq!(
        (&r["seq"], &r["in_reply_to"], &r["to"], &r["from"]),
        (&json!(2), &json!(1), &json!("ginarr"), &json!("aldaman"))
    );
    let e = tool_err(a, "reply", json!({"thread": thread, "body": "a1 again", "in_reply_to": 1})).await;
    assert!(e.contains("already answered"), "{e}");
    assert!(ok(a, "inbox", json!({})).await["items"].is_null(), "answered: aldaman's inbox is empty");
    let r = ok(
        g,
        "reply",
        json!({"thread": thread, "body": "more", "in_reply_to": 2, "model": "gpt-x", "priority": "high"}),
    )
    .await;
    assert_eq!((&r["seq"], &r["model"], &r["priority"]), (&json!(3), &json!("gpt-x"), &json!("high")));
    let e = tool_err(g, "reply", json!({"thread": thread, "body": "self", "in_reply_to": 2})).await;
    assert!(e.contains("addressed to you") || e.contains("already answered"), "{e}");

    // errors from the store
    assert!(tool_err(g, "read", json!({"thread": "nope"})).await.contains("not found"));
    assert!(
        tool_err(g, "ask", json!({"to": "nobody", "subject": "s", "body": "b"})).await.contains("unknown recipient")
    );
    assert!(
        tool_err(g, "ask", json!({"to": "aldaman", "subject": "s", "body": "b", "kind": "weird"}))
            .await
            .contains("kind must be")
    );
    assert!(
        tool_err(g, "ask", json!({"to": "aldaman", "subject": "s", "body": "b", "priority": "urgent"}))
            .await
            .contains("priority")
    );
    assert!(tool_err(g, "ask", json!({"to": "aldaman", "subject": " ", "body": "b"})).await.contains("required"));
    // errors from the argument check: missing, wrong type, null, unknown
    for (name, args) in [
        ("ask", json!({"to": "aldaman", "subject": "s"})),
        ("reply", json!({"body": "b"})),
        ("read", json!({"thread": 5})),
        ("read", json!({"thread": thread, "after_seq": "1"})),
        ("read", json!({"thread": thread, "limit": null})),
        ("reply", json!({"thread": thread, "body": "b", "in_reply_to": 1.5})),
        ("ask", json!({"to": "aldaman", "subject": "s", "body": "b", "bogus": 1})),
        ("inbox", json!({"x": 1})),
        ("close", json!({})),
    ] {
        tool_err(g, name, args).await;
    }
    // an unknown tool is a protocol error, not a tool result
    assert!(call(g, "nope", json!({})).await.is_err(), "unknown tool");

    // close: the author only, idempotent, and the end of replies
    assert!(tool_err(a, "close", json!({"thread": thread})).await.contains("only the author"));
    let c = ok(g, "close", json!({"thread": thread})).await;
    assert_eq!(c, json!({}));
    ok(g, "close", json!({"thread": thread})).await;
    assert!(tool_err(a, "reply", json!({"thread": thread, "body": "late", "in_reply_to": 3})).await.contains("closed"));
    assert_eq!(ok(g, "read", json!({"thread": thread})).await["status"], "closed");
    thread
}

/// The transport: auth, origin and host, sessions, notifications, versions.
async fn check_transport(srv: &Server) {
    let p = srv.port;
    let w = Duration::from_secs(3);
    let bg = format!("Bearer {TOK_G}");
    let ba = format!("Bearer {TOK_A}");
    let auth_g = ("Authorization", bg.as_str());
    let auth_a = ("Authorization", ba.as_str());
    let init = init_body(1);

    let r = raw(p, "POST", &[ACCEPT, JSON], Some(&init), w).await;
    assert_eq!(r.status, 401, "no token");
    let r = raw(p, "POST", &[ACCEPT, JSON, ("Authorization", "Bearer wrong")], Some(&init), w).await;
    assert_eq!(r.status, 401, "bad token");
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, ("Origin", "http://evil.example")], Some(&init), w).await;
    assert_eq!(r.status, 403, "foreign origin");
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, ("Host", "evil.example")], Some(&init), w).await;
    assert_eq!(r.status, 403, "foreign host");
    let r = raw(p, "GET", &[auth_g, ("Host", "evil.example")], None, w).await;
    assert_eq!(r.status, 403, "foreign host, any method");

    // a session: initialize, initialized, a call, ping, then DELETE
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, ("Origin", "http://localhost:3000")], Some(&init), w).await;
    assert_eq!(r.status, 200, "initialize from a loopback origin: {}", r.body);
    let sid = r.headers.get("mcp-session-id").cloned().expect("Mcp-Session-Id on initialize");
    let res = reply_to(&r.body, 1).expect("initialize result");
    assert_eq!(res["result"]["protocolVersion"], "2025-11-25");
    let sh = ("Mcp-Session-Id", sid.as_str());
    let note = json!({"jsonrpc": "2.0", "method": "notifications/initialized"}).to_string();
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&note), w).await;
    assert_eq!(r.status, 202, "notification accepted");
    let list = json!({"jsonrpc": "2.0", "id": 2, "method": "tools/list"}).to_string();
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&list), w).await;
    assert_eq!(r.status, 200);
    let n = reply_to(&r.body, 2).and_then(|m| m["result"]["tools"].as_array().map(Vec::len));
    assert_eq!(n, Some(5), "tools/list in the session: {}", r.body);
    let ping = json!({"jsonrpc": "2.0", "id": 3, "method": "ping"}).to_string();
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&ping), w).await;
    assert_eq!(reply_to(&r.body, 3).map(|m| m["result"].clone()), Some(json!({})), "ping: {}", r.body);
    let level =
        json!({"jsonrpc": "2.0", "id": 4, "method": "logging/setLevel", "params": {"level": "info"}}).to_string();
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&level), w).await;
    assert!(reply_to(&r.body, 4).is_some_and(|m| m.get("result").is_some()), "logging/setLevel: {}", r.body);
    let cancel =
        json!({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": 99}}).to_string();
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&cancel), w).await;
    assert_eq!(r.status, 202, "notifications/cancelled");
    let unknown = json!({"jsonrpc": "2.0", "id": 5, "method": "no/such"}).to_string();
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&unknown), w).await;
    assert!(
        r.status >= 400 || reply_to(&r.body, 5).is_some_and(|m| m.get("error").is_some()),
        "unknown method: {} {}",
        r.status,
        r.body
    );
    // the standalone stream opens (headers only; it stays open)
    let r = raw(p, "GET", &[("Accept", "text/event-stream"), auth_g, PV, sh], None, Duration::from_millis(300)).await;
    assert_eq!(r.status, 200, "GET stream");
    assert!(r.headers.get("content-type").is_some_and(|c| c.starts_with("text/event-stream")));
    // the session belongs to ginarr's token
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_a, PV, sh], Some(&list), w).await;
    assert_eq!(r.status, 403, "another participant's session");
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, ("Mcp-Session-Id", "no-such-session")], Some(&list), w).await;
    assert_eq!(r.status, 404, "unknown session");
    let bad_pv = ("Mcp-Protocol-Version", "1999-01-01");
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, bad_pv, sh], Some(&list), w).await;
    assert_eq!(r.status, 400, "unsupported protocol version header");
    let r = raw(p, "DELETE", &[auth_a, PV, sh], None, w).await;
    assert_eq!(r.status, 403, "DELETE of another participant's session");
    let r = raw(p, "DELETE", &[auth_g, PV, sh], None, w).await;
    assert!((200..300).contains(&r.status), "DELETE: {}", r.status);
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g, PV, sh], Some(&list), w).await;
    assert_eq!(r.status, 404, "the deleted session is gone");

    // without a session only initialize is served
    let r = raw(p, "POST", &[ACCEPT, JSON, auth_g], Some(&list), w).await;
    assert!(reply_to(&r.body, 2).is_none_or(|m| m.get("result").is_none()), "tools/list without a session: {}", r.body);

    // A client probing the 2026-07-28 revision is not offered it: a stateful
    // server, it answers with the older versions or an error, and the client
    // falls back to initialize.
    let meta = json!({
        "io.modelcontextprotocol/protocolVersion": "2026-07-28",
        "io.modelcontextprotocol/clientCapabilities": {},
        "io.modelcontextprotocol/clientInfo": {"name": "probe", "version": "1"},
    });
    let discover =
        json!({"jsonrpc": "2.0", "id": 7, "method": "server/discover", "params": {"_meta": meta}}).to_string();
    let new_pv = ("Mcp-Protocol-Version", "2026-07-28");
    let r =
        raw(p, "POST", &[ACCEPT, JSON, auth_g, new_pv, ("Mcp-Method", "server/discover")], Some(&discover), w).await;
    if let Some(m) = reply_to(&r.body, 7)
        && let Some(v) = m["result"]["supportedVersions"].as_array()
    {
        assert!(!v.iter().any(|x| x == "2026-07-28"), "discover offers 2026-07-28: {}", r.body);
    }
}

/// A connected client survives a server restart: its next call finds the
/// session gone (404), opens a new one and goes on; the history is intact.
async fn check_restart(srv: &mut Server, thread: &str) {
    let g = connect(&srv.url(), TOK_G).await;
    assert_eq!(ok(&g, "read", json!({"thread": thread})).await["messages"].as_array().map(Vec::len), Some(3));
    srv.stop().await;
    srv.run().await;
    let v = ok(&g, "read", json!({"thread": thread})).await;
    assert_eq!((v["messages"].as_array().map(Vec::len), &v["status"]), (Some(3), &json!("closed")), "after restart");
    let m = ok(&g, "ask", json!({"to": "aldaman", "subject": "after restart", "body": "q"})).await;
    assert_eq!(m["seq"], 1);
    let _ = g.cancel().await;
}

async fn contract(bin: &str) {
    let mut srv = Server::start(bin).await;
    let g = connect(&srv.url(), TOK_G).await;
    let a = connect(&srv.url(), TOK_A).await;
    check_handshake_and_tools(&srv, &g).await;
    let thread = check_tools(&g, &a).await;
    check_transport(&srv).await;
    let _ = g.cancel().await;
    let _ = a.cancel().await;
    check_restart(&mut srv, &thread).await;
    srv.stop().await;
}

#[tokio::test]
async fn contract_rust() {
    contract(RUST_BIN).await;
}

/// The same checks against the Go server, when PEERQ_GO_BIN names a build.
#[tokio::test]
async fn contract_go() {
    match std::env::var("PEERQ_GO_BIN") {
        Ok(b) if !b.is_empty() => contract(&b).await,
        _ => eprintln!("contract_go: PEERQ_GO_BIN not set, skipped"),
    }
}
