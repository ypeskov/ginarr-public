//! TestEndToEndWithFakeAgent and TestPoolEndToEnd: the real server, the real
//! MCP client and worker, and a fake agent that answers with the built
//! `peerq reply`.

use std::os::unix::fs::PermissionsExt;
use std::sync::Arc;
use std::time::{Duration, Instant};

use peerq::cli::{ApiClient, wait_cmd};
use peerq::config::{ClientConfig, Participant, ServeConfig, sha256_hex};
use peerq::gofmt::Logger;
use peerq::gotime::SECOND;
use peerq::store::{JOB_SUCCEEDED, Limits, Message, Store, job_id};
use peerq::worker::{WorkerConfig, run_worker};

const TOK_GINARR: &str = "ginarr-token";
const TOK_ALDAMAN: &str = "aldaman-token";
const BIN: &str = env!("CARGO_BIN_EXE_peerq");

struct TempDir(String);
impl TempDir {
    fn new() -> TempDir {
        let mut b = [0u8; 8];
        peerq::gofmt::rand_fill(&mut b);
        let p = std::env::temp_dir().join(format!("peerq-e2e-{}", peerq::gofmt::hex(&b)));
        std::fs::create_dir_all(&p).unwrap();
        TempDir(p.to_string_lossy().into_owned())
    }
    fn join(&self, s: &str) -> String {
        format!("{}/{s}", self.0)
    }
}
impl Drop for TempDir {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

struct Server {
    url: String,
    store: Arc<Store>,
    _stop: tokio::sync::watch::Sender<bool>,
    _dir: TempDir,
}

async fn test_server() -> Server {
    let dir = TempDir::new();
    let mut cfg = ServeConfig::default();
    cfg.participants.insert("ginarr".into(), Participant { token_sha256: sha256_hex(TOK_GINARR), worker: false });
    cfg.participants.insert("aldaman".into(), Participant { token_sha256: sha256_hex(TOK_ALDAMAN), worker: true });
    let store = Arc::new(Store::open(&dir.0, &["aldaman".to_string()], Limits::default()).unwrap());
    let app = Arc::new(peerq::server::App::new(cfg, store.clone(), Logger::discard()));
    let l = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", l.local_addr().unwrap());
    let (tx, rx) = tokio::sync::watch::channel(false);
    tokio::spawn(peerq::server::serve_on(l, app, rx));
    Server { url, store, _stop: tx, _dir: dir }
}

fn write_exec(path: &str, s: &str) {
    std::fs::write(path, s).unwrap();
    std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o755)).unwrap();
}

async fn wait(url: &str, thread: &str) -> i32 {
    let api = ApiClient::new(ClientConfig { url: url.into(), token: TOK_GINARR.into() });
    let (_tx, rx) = tokio::sync::watch::channel(false);
    let (code, err) = wait_cmd(&api, thread, 1, 20 * SECOND, rx, &mut |_| {}, &mut |_| {}).await;
    assert!(err.is_none(), "wait: {err:?}");
    code
}

#[tokio::test]
async fn end_to_end_with_fake_agent() {
    let ts = test_server().await;
    let ginarr = ClientConfig { url: ts.url.clone(), token: TOK_GINARR.into() };
    // Ginarr asks over MCP.
    let out = peerq::mcp::call_tool(
        &ginarr,
        "ask",
        serde_json::json!({"to": "aldaman", "subject": "Check this", "kind": "question", "body": "Is 2+2 four?", "request_id": "q1"}),
    )
    .await
    .unwrap();
    let asked: Message = serde_json::from_value(out.clone()).unwrap();
    assert!(!asked.thread.is_empty(), "ask result: {out}");
    // A tool error comes back as an error, with the reason.
    let e = peerq::mcp::call_tool(&ginarr, "read", serde_json::json!({"thread": "nope"})).await.unwrap_err();
    assert!(e.contains("not found"), "read unknown thread: {e}");

    // The fake agent: reads the prompt, answers with `peerq reply` over MCP.
    let dir = TempDir::new();
    let agent = dir.join("fake-codex");
    write_exec(
        &agent,
        &format!(
            r#"#!/bin/sh
prompt=$(cat)
thread=$(printf '%s\n' "$prompt" | sed -n 's/^Thread: //p')
seq=$(printf '%s\n' "$prompt" | sed -n 's/^Message to answer: seq //p')
echo '{{"type":"thread.started","thread_id":"fake-session-1"}}'
printf 'Yes, four.' | PEERQ_URL='{}' "{BIN}" reply "$thread" -in-reply-to "$seq" -request-id "$thread#$seq"
"#,
            ts.url
        ),
    );
    let wcfg = WorkerConfig {
        codex: agent,
        workdir: dir.join("work"),
        state: dir.join("state"),
        timeout: "20s".into(),
        mcp_name: "peerq".into(),
        args: vec!["exec".into()],
        resume: vec!["exec".into(), "resume".into()],
        ..Default::default()
    };
    let (stop, rx) = tokio::sync::watch::channel(false);
    let state = wcfg.state.clone();
    let worker = tokio::spawn(run_worker(
        wcfg,
        ClientConfig { url: ts.url.clone(), token: TOK_ALDAMAN.into() },
        Logger::discard(),
        rx,
    ));

    // Ginarr waits like `peerq wait` does.
    assert_eq!(wait(&ts.url, &asked.thread).await, 0);
    let v = ts.store.read(&asked.thread, "ginarr", 0, 0).unwrap();
    assert!(
        v.messages.len() == 2 && v.messages[1].body == "Yes, four." && v.messages[1].from == "aldaman",
        "{:?}",
        v.messages
    );
    let deadline = Instant::now() + Duration::from_secs(5);
    while ts.store.job(&job_id(&asked.thread, 1)).unwrap().state != JOB_SUCCEEDED && Instant::now() < deadline {
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    assert_eq!(ts.store.job(&job_id(&asked.thread, 1)).unwrap().state, JOB_SUCCEEDED);
    // The worker records the session once the agent exits, after the reply.
    let mut b = String::new();
    while Instant::now() < deadline {
        b = std::fs::read_to_string(format!("{state}/sessions.json")).unwrap_or_default();
        if b.contains("fake-session-1") {
            break;
        }
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    assert!(b.contains("fake-session-1"), "session not remembered: {b}");
    let _ = stop.send(true);
    let _ = worker.await;
}

/// Two slots, two asks, a fake agent that takes a second: both answered in
/// well under two seconds.
#[tokio::test]
async fn pool_end_to_end() {
    let ts = test_server().await;
    let ginarr = ClientConfig { url: ts.url.clone(), token: TOK_GINARR.into() };
    let mut threads = Vec::new();
    for q in ["one", "two"] {
        let out = peerq::mcp::call_tool(
            &ginarr,
            "ask",
            serde_json::json!({"to": "aldaman", "subject": q, "body": q, "request_id": q}),
        )
        .await
        .unwrap();
        threads.push(serde_json::from_value::<Message>(out).unwrap().thread);
    }
    let dir = TempDir::new();
    let agent = dir.join("fake-codex");
    write_exec(
        &agent,
        &format!(
            r#"#!/bin/sh
prompt=$(cat)
thread=$(printf '%s\n' "$prompt" | sed -n 's/^Thread: //p')
seq=$(printf '%s\n' "$prompt" | sed -n 's/^Message to answer: seq //p')
echo "{{\"type\":\"thread.started\",\"thread_id\":\"s-$CODEX_HOME\"}}"
sleep 1
printf "from $CODEX_HOME" | PEERQ_URL='{}' "{BIN}" reply "$thread" -in-reply-to "$seq" -request-id "$thread#$seq"
"#,
            ts.url
        ),
    );
    let mut homes = Vec::new();
    for h in [".codex-peerq-1", ".codex-peerq-2"] {
        let p = dir.join(h);
        std::fs::create_dir_all(&p).unwrap();
        std::fs::write(format!("{p}/auth.json"), "{}").unwrap();
        homes.push(p);
    }
    let wcfg = WorkerConfig {
        codex: agent,
        workdir: dir.0.clone(),
        state: dir.join("state"),
        timeout: "20s".into(),
        mcp_name: "peerq".into(),
        args: vec!["exec".into()],
        resume: vec!["exec".into(), "resume".into()],
        homes,
        ..Default::default()
    };
    let (stop, rx) = tokio::sync::watch::channel(false);
    let start = Instant::now();
    let worker = tokio::spawn(run_worker(
        wcfg,
        ClientConfig { url: ts.url.clone(), token: TOK_ALDAMAN.into() },
        Logger::discard(),
        rx,
    ));
    let mut seen = std::collections::HashSet::new();
    for th in &threads {
        assert_eq!(wait(&ts.url, th).await, 0, "wait {th}");
        let v = ts.store.read(th, "ginarr", 1, 0).unwrap();
        seen.insert(v.messages[0].body.clone());
    }
    let took = start.elapsed();
    assert!(took < Duration::from_millis(1900), "two one-second jobs on two homes took {took:?}");
    assert_eq!(seen.len(), 2, "both answers from one home: {seen:?}");
    let _ = stop.send(true);
    let _ = worker.await;
}

/// `peerq serve -é` reports an unknown flag and exits 2, like Go; it used to
/// panic slicing the name (exit 134).
#[test]
fn non_ascii_flag_exits_2() {
    let out = std::process::Command::new(BIN).args(["serve", "-é"]).output().unwrap();
    let err = String::from_utf8_lossy(&out.stderr);
    assert_eq!(out.status.code(), Some(2), "{err}");
    assert!(err.starts_with("flag provided but not defined: -é\n"), "{err}");
}
