//! peerq_test.go

use super::*;
use crate::config::ClientConfig;
use crate::gotime::{MINUTE, SECOND};
use crate::store::{
    CLASS_NO_REPLY, CLASS_TRANSIENT, ErrKind, JOB_FAILED, JOB_PENDING, JOB_RUNNING, JOB_SUCCEEDED, ReplyIn, job_id,
};
use crate::worker::{Slot, WorkerConfig, load_worker_config};

fn reply(
    s: &Store,
    from: &str,
    thread: &str,
    irt: i64,
    body: &str,
    req: &str,
) -> Result<Message, crate::store::StoreError> {
    s.reply(ReplyIn {
        from: from.into(),
        thread: thread.into(),
        in_reply_to: irt,
        body: body.into(),
        request_id: req.into(),
        ..Default::default()
    })
}

#[test]
fn ask_reply_and_replay() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    let m = ask(&s, "r1");
    assert!(m.seq == 1 && m.thread.contains("review-the-briefing-peer-section"), "bad ask: {m:?}");
    // Same request id, same content: same message, no duplicate.
    let again = ask(&s, "r1");
    assert!(again.thread == m.thread && again.seq == 1);
    // Same id, different content: conflict.
    let e = s
        .ask(
            AskIn {
                from: "ginarr".into(),
                to: "aldaman".into(),
                subject: "x".into(),
                body: "other".into(),
                request_id: "r1".into(),
                ..Default::default()
            },
            &participants(),
        )
        .unwrap_err();
    assert_eq!(e.kind, ErrKind::Conflict);
    // The author cannot answer his own message.
    assert_eq!(reply(&s, "ginarr", &m.thread, 0, "self", "").unwrap_err().kind, ErrKind::Invalid);
    // Outsiders see nothing.
    assert_eq!(s.read(&m.thread, "tgbot", 0, 0).unwrap_err().kind, ErrKind::Forbidden);
    let r = reply(&s, "aldaman", &m.thread, 1, "Looks fine.", "j1").unwrap();
    assert!(r.seq == 2 && r.to == "ginarr", "bad reply: {r:?}");
    assert_eq!(reply(&s, "aldaman", &m.thread, 1, "Twice.", "").unwrap_err().kind, ErrKind::Conflict);
    assert_eq!(s.job(&job_id(&m.thread, 1)).unwrap().state, JOB_SUCCEEDED);

    // Views exist and the log replays to the same state.
    let mut files = Vec::new();
    for y in std::fs::read_dir(dir.join("threads")).unwrap() {
        for mo in std::fs::read_dir(y.unwrap().path()).unwrap() {
            let t = mo.unwrap().path().join(&m.thread);
            for f in std::fs::read_dir(t).unwrap() {
                files.push(f.unwrap().file_name().to_string_lossy().into_owned());
            }
        }
    }
    files.sort();
    assert_eq!(files, vec!["001-ginarr.md", "002-aldaman.md"]);
    s.close();
    let s2 = test_store(dir.path());
    let v = s2.read(&m.thread, "ginarr", 0, 0).unwrap();
    assert!(v.messages.len() == 2 && v.status == "answered", "replay: {v:?}");
    assert_eq!(ask(&s2, "r1").thread, m.thread, "request ids lost on replay");
}

#[test]
fn torn_last_line() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    let m = ask(&s, "");
    s.close();
    let mut f = std::fs::OpenOptions::new().append(true).open(dir.join("events.jsonl")).unwrap();
    std::io::Write::write_all(&mut f, br#"{"n":99,"type":"mess"#).unwrap();
    drop(f);
    let s2 = test_store(dir.path());
    assert_eq!(s2.read(&m.thread, "ginarr", 0, 0).unwrap().messages.len(), 1);
    reply(&s2, "aldaman", &m.thread, 0, "ok", "").unwrap();
}

#[test]
fn limits() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    let n = s.lock().limits.max_new_threads_per_day;
    for i in 0..n {
        ask_with(&s, "s", &i.to_string()).unwrap();
    }
    assert_eq!(ask_with(&s, "s", "one too many").unwrap_err().kind, ErrKind::Limit);
    // Aldaman's own budget is separate.
    let m = s
        .ask(
            AskIn {
                from: "aldaman".into(),
                to: "ginarr".into(),
                subject: "s".into(),
                body: "q".into(),
                ..Default::default()
            },
            &participants(),
        )
        .unwrap();
    // Six messages per thread, then the owner decides.
    let from = ["ginarr", "aldaman"];
    for i in 0..5 {
        reply(&s, from[i % 2], &m.thread, 0, "x", "").unwrap_or_else(|e| panic!("reply {i}: {e}"));
    }
    assert_eq!(reply(&s, "aldaman", &m.thread, 0, "x", "").unwrap_err().kind, ErrKind::Limit);
}

#[test]
fn job_lease_retry_and_failure() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    let m = ask(&s, "");
    let j = claim_now(&s).unwrap();
    assert!(j.attempt == 1 && !j.run.is_empty(), "claim: {j:?}");
    // Exit 0 without a reply is not success: back to pending, after a backoff.
    let j2 = finish_run(&s, &j, CLASS_NO_REPLY, 0);
    assert!(j2.state == JOB_PENDING && !j2.not_before.is_zero() && j2.run.is_empty(), "{j2:?}");
    clock.add(MINUTE);
    // Second attempt, lease expires.
    let j1 = j;
    let j = claim_now(&s).expect("no second claim");
    clock.add(30 * MINUTE);
    let j2run = j;
    let j = claim_now(&s).unwrap();
    assert!(j.attempt == 3 && j.run != j2run.run, "third claim after lease expiry: {j:?}");
    // Late finishes from runs 1 and 2 are ignored.
    let got = finish_run(&s, &j1, CLASS_TRANSIENT, 0);
    assert!(got.state == JOB_RUNNING && got.run == j.run, "stale finish changed state: {got:?}");
    assert_eq!(finish_run(&s, &j2run, CLASS_TRANSIENT, 0).state, JOB_RUNNING);
    assert_eq!(finish_run(&s, &j, CLASS_TRANSIENT, 0).state, JOB_FAILED);
    assert_eq!(s.status().failed.len(), 1);
    // Owner retry gives a fresh budget.
    s.retry(&j.id).unwrap();
    let j = claim_now(&s).unwrap();
    assert_eq!(j.attempt, 1);
    // A late reply from any attempt settles the job once; finish then only releases.
    reply(&s, "aldaman", &m.thread, 0, "done", "").unwrap();
    let got = finish_run(&s, &j, CLASS_NO_REPLY, 0);
    assert!(got.state == JOB_SUCCEEDED && got.run.is_empty(), "{got:?}");
}

#[tokio::test]
async fn wait_sees_earlier_reply() {
    let dir = TempDir::new();
    let s = Arc::new(test_store(dir.path()));
    let m = ask(&s, "");
    reply(&s, "aldaman", &m.thread, 0, "early", "").unwrap();
    let soon = || std::time::Instant::now() + std::time::Duration::from_secs(5);
    let got = s.wait_for(&m.thread, "ginarr", 1, soon()).await.unwrap().unwrap();
    assert_eq!(got.body, "early");
    // And one that arrives later.
    let (s2, th) = (s.clone(), m.thread.clone());
    tokio::spawn(async move {
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        reply(&s2, "ginarr", &th, 0, "follow-up", "").unwrap();
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        reply(&s2, "aldaman", &th, 0, "late", "").unwrap();
    });
    let got = s.wait_for(&m.thread, "ginarr", 3, soon()).await.unwrap().unwrap();
    assert_eq!(got.body, "late");
}

#[tokio::test]
async fn http_auth_and_origin() {
    let ts = test_server().await;
    let get = |token: &'static str, origin: &'static str| {
        let url = format!("{}/api/status", ts.url);
        async move {
            let auth = format!("Bearer {token}");
            let mut h: Vec<(&str, &str)> = Vec::new();
            if !token.is_empty() {
                h.push(("Authorization", &auth));
            }
            if !origin.is_empty() {
                h.push(("Origin", origin));
            }
            crate::http::request("GET", &url, &h, None, None).await.unwrap().status
        }
    };
    assert_eq!(get("", "").await, 401, "no token");
    assert_eq!(get("wrong", "").await, 401, "bad token");
    assert_eq!(get(TOK_GINARR, "https://evil.example").await, 403, "foreign origin");
    assert_eq!(get(TOK_GINARR, "http://localhost:3000").await, 200, "loopback origin");
}

/// TestModelArgs: a model or effort named in the message reaches Codex; a
/// message that names none runs on the worker default (Sol, medium).
#[tokio::test]
async fn model_args() {
    let sdir = TempDir::new();
    let st = test_store(sdir.path());
    let quote = st.ask(
        AskIn {
            from: "ginarr".into(),
            to: "aldaman".into(),
            subject: "s".into(),
            body: "b".into(),
            model: r#"x" -c y="z"#.into(),
            ..Default::default()
        },
        &participants(),
    );
    assert_eq!(quote.unwrap_err().kind, ErrKind::Invalid);
    let m = st
        .ask(
            AskIn {
                from: "ginarr".into(),
                to: "aldaman".into(),
                subject: "s".into(),
                body: "b".into(),
                model: "gpt-6-luna".into(),
                effort: "low".into(),
                ..Default::default()
            },
            &participants(),
        )
        .unwrap();
    let j = st.job(&job_id(&m.thread, 1)).unwrap();
    assert!(j.model == "gpt-6-luna" && j.effort == "low", "{j:?}");

    let dir = TempDir::new();
    let state = dir.join("state");
    std::fs::create_dir_all(format!("{state}/runs")).unwrap();
    let agent = dir.join("fake-agent");
    write_exec(&agent, "#!/bin/sh\ncat >/dev/null\necho \"ARGS $*\" >&2\n");
    let mut cfg = load_worker_config(&dir.join("missing.json")).unwrap();
    cfg.codex = agent;
    cfg.workdir = dir.path().into();
    cfg.state = state.clone();
    let w = test_slot(cfg, 5 * SECOND);
    let (_tx, rx) = tokio::sync::watch::channel(false);
    for (name, model, effort, want_m, want_e) in [
        ("named", "gpt-6-luna", "low", "gpt-6-luna", "low"),
        ("default", "", "", "gpt-6.1-sol", "medium"),
        ("effort-only", "", "high", "gpt-6.1-sol", "high"),
    ] {
        let j = Job {
            id: format!("{name}#1"),
            thread: name.into(),
            seq: 1,
            model: model.into(),
            effort: effort.into(),
            ..Default::default()
        };
        let o = w.run_agent(&j, 1, &w.log, rx.clone()).await;
        assert_eq!(o.class, CLASS_NO_REPLY, "{name}: {o:?}");
        let logs = run_logs(&state, &format!("{name}_1-"));
        assert_eq!(logs.len(), 1, "{name}: run logs {logs:?}");
        let a = std::fs::read_to_string(&logs[0]).unwrap();
        assert!(
            a.contains(&format!("model=\"{want_m}\"")) && a.contains(&format!("model_reasoning_effort=\"{want_e}\"")),
            "{name}: {a}"
        );
    }
}

#[test]
fn agent_env_codex_home() {
    let cfg = WorkerConfig { codex_home: "/h/.codex-peerq-1".into(), ..Default::default() };
    let w = test_slot(cfg, SECOND);
    assert!(w.agent_env().contains(&"CODEX_HOME=/h/.codex-peerq-1".to_string()), "{:?}", w.agent_env());
    let w = test_slot(WorkerConfig { codex_home: String::new(), ..Default::default() }, SECOND);
    assert!(!w.agent_env().iter().any(|e| e.starts_with("CODEX_HOME=")));
}

pub fn write_exec(path: &str, script: &str) {
    use std::os::unix::fs::PermissionsExt;
    std::fs::write(path, script).unwrap();
    std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o700)).unwrap();
}

pub fn run_logs(state: &str, prefix: &str) -> Vec<String> {
    let mut v: Vec<String> = std::fs::read_dir(format!("{state}/runs"))
        .unwrap()
        .map(|e| e.unwrap().path().to_string_lossy().into_owned())
        .filter(|p| crate::gofmt::base(p).starts_with(prefix))
        .collect();
    v.sort();
    v
}

pub fn test_slot(cfg: WorkerConfig, timeout: Dur) -> Slot {
    let cli = crate::cli::ApiClient::new(ClientConfig { url: "http://127.0.0.1:1".into(), token: "test".into() });
    Slot::new(Arc::new(cfg), cli, timeout, Logger::discard())
}
