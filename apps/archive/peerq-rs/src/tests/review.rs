//! review_regression_test.go: Aldaman's review of peerq v1 (2026-10-21).
//! Each one failed on the reviewed snapshot; the replay test is adapted to
//! the chosen fix (an unterminated tail is dropped, not completed).

use super::peerq::{run_logs, test_slot, write_exec};
use super::*;
use crate::config::ClientConfig;
use crate::gotime::{MILLISECOND, SECOND};
use crate::store::{CLASS_NO_REPLY, EV_MESSAGE, ErrKind, Event, ReplyIn, job_id};
use crate::worker::WorkerConfig;

#[test]
fn replay_complete_json_without_newline() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    let prior = ask(&s, "first");
    s.close();
    let path = dir.join("events.jsonl");
    let mut b = std::fs::read(&path).unwrap();
    // Preserve the acknowledged prefix. Model an unacknowledged second ask
    // whose JSON reached disk before a crash, but whose newline did not.
    let tail = Event {
        n: 2,
        ts: Time::now(),
        kind_: EV_MESSAGE.into(),
        thread: "torn-tail".into(),
        seq: 1,
        from: "ginarr".into(),
        to: "aldaman".into(),
        kind: "question".into(),
        subject: "tail".into(),
        body: "unacknowledged ask".into(),
        ..Default::default()
    };
    b.extend_from_slice(crate::gofmt::marshal(&tail).as_bytes());
    std::fs::write(&path, b).unwrap();
    let s = test_store(dir.path());
    assert_eq!(
        s.read("torn-tail", "ginarr", 0, 0).unwrap_err().kind,
        ErrKind::NotFound,
        "unacknowledged tail resurrected"
    );
    let after = s
        .reply(ReplyIn {
            from: "aldaman".into(),
            thread: prior.thread.clone(),
            in_reply_to: 1,
            body: "acknowledged reply".into(),
            ..Default::default()
        })
        .unwrap();
    s.close();
    let s = test_store(dir.path());
    let v = s.read(&prior.thread, "ginarr", 0, 0).unwrap();
    assert!(v.messages.len() == 2 && v.messages[1].body == after.body, "acknowledged history lost: {v:?}");
}

fn ask_subject(s: &Store, body: &str, req: &str) -> Result<Message, crate::store::StoreError> {
    s.ask(
        AskIn {
            from: "ginarr".into(),
            to: "aldaman".into(),
            subject: "same subject".into(),
            body: body.into(),
            request_id: req.into(),
            ..Default::default()
        },
        &participants(),
    )
}

/// The 4-byte suffix repeats once: the second ask must get a fresh id, not
/// land in the first thread.
#[test]
fn thread_id_collision_retries() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    s.set_clock(|| Time::from_unix(1_792_584_000, 0)); // 2026-10-21T12:00:00Z
    crate::gofmt::set_test_rand(Some(vec![0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1]));
    let a = ask_subject(&s, "first body", "first");
    let b = ask_subject(&s, "second body", "second");
    crate::gofmt::set_test_rand(None);
    let (a, b) = (a.unwrap(), b.unwrap());
    assert!(a.thread != b.thread && b.body == "second body" && s.lock().jobs.len() == 2, "merged: {a:?} {b:?}");
    assert!(b.thread.ends_with("-00000001"), "second id {} did not come from the retry", b.thread);
}

#[test]
fn review_thread_id_collision() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    s.set_clock(|| Time::from_unix(1_792_584_000, 0));
    crate::gofmt::set_test_rand(Some(vec![0, 0, 0, 0, 0, 1, 0, 2, 0, 3]));
    let a = ask_subject(&s, "first body", "first");
    let b = ask_subject(&s, "second body", "second");
    crate::gofmt::set_test_rand(None);
    let a = a.unwrap();
    let Ok(b) = b else { return }; // an explicit collision rejection is safe too
    assert!(a.thread != b.thread && b.body == "second body", "merged: {a:?} {b:?}");
}

#[test]
fn review_retry_closed_thread() {
    let dir = TempDir::new();
    let s = test_store(dir.path());
    let m = ask(&s, "close-retry");
    s.close_thread(&m.thread, "ginarr").unwrap();
    match s.retry(&job_id(&m.thread, 1)) {
        Err(e) => assert_eq!(e.kind, ErrKind::Conflict),
        Ok(()) => panic!("retry accepted closed thread; claim={:?}", claim_now(&s)),
    }
}

#[test]
fn review_exclusive_store_writer() {
    let dir = TempDir::new();
    let s1 = test_store(dir.path());
    let m = ask(&s1, "single-writer");
    let Ok(s2) = Store::open(dir.path(), &["aldaman".to_string()], Limits::default()) else { return };
    let r = |s: &Store, b: &str| {
        s.reply(ReplyIn {
            from: "aldaman".into(),
            thread: m.thread.clone(),
            in_reply_to: 1,
            body: b.into(),
            ..Default::default()
        })
    };
    let (e1, e2) = (r(&s1, "answer A"), r(&s2, "answer B"));
    assert!(e1.is_err() || e2.is_err(), "two writers accepted duplicate seq");
}

#[tokio::test]
async fn review_wait_total_deadline() {
    // A server that answers every request only after 350 ms.
    let l = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", l.local_addr().unwrap());
    tokio::spawn(async move {
        loop {
            let Ok((mut c, _)) = l.accept().await else { return };
            tokio::spawn(async move {
                tokio::time::sleep(std::time::Duration::from_millis(350)).await;
                let _ = tokio::io::AsyncWriteExt::write_all(&mut c, b"HTTP/1.1 204 No Content\r\n\r\n").await;
            });
        }
    });
    let api = crate::cli::ApiClient::new(ClientConfig { url, token: "test".into() });
    let (_tx, rx) = tokio::sync::watch::channel(false);
    let start = std::time::Instant::now();
    let (code, err) = crate::cli::wait_cmd(&api, "test", 1, 20 * MILLISECOND, rx, &mut |_| {}, &mut |_| {}).await;
    let elapsed = start.elapsed();
    assert!(code == 2 && err.is_none(), "code={code} err={err:?}");
    assert!(
        elapsed < std::time::Duration::from_millis(200),
        "20ms total timeout took {elapsed:?}; request has no deadline"
    );
}

#[tokio::test]
async fn review_manual_retry_preserves_run_logs() {
    let dir = TempDir::new();
    let state = dir.join("state");
    std::fs::create_dir_all(format!("{state}/runs")).unwrap();
    let agent = dir.join("fake-agent");
    write_exec(&agent, "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$REVIEW_MARKER\"\n");
    let mk = |marker: &str| WorkerConfig {
        codex: agent.clone(),
        workdir: dir.path().into(),
        state: state.clone(),
        mcp_name: "peerq".into(),
        env: vec![format!("REVIEW_MARKER={marker}")],
        args: Vec::new(),
        resume: Vec::new(),
        model: String::new(),
        effort: String::new(),
        ..Default::default()
    };
    let (_tx, rx) = tokio::sync::watch::channel(false);
    let j = Job { id: "thread#1".into(), thread: "thread".into(), seq: 1, ..Default::default() };
    let w = test_slot(mk("FIRST_ATTEMPT"), SECOND);
    assert_eq!(w.run_agent(&j, 1, &w.log, rx.clone()).await.class, CLASS_NO_REPLY);
    // Store.retry resets the attempt to zero, so the next claim uses attempt 1.
    let w = test_slot(mk("AFTER_MANUAL_RETRY"), SECOND);
    assert_eq!(w.run_agent(&j, 1, &w.log, rx.clone()).await.class, CLASS_NO_REPLY);
    let all: String = run_logs(&state, "").iter().map(|f| std::fs::read_to_string(f).unwrap()).collect();
    assert!(all.contains("FIRST_ATTEMPT"), "original run log overwritten by manual retry: {all:?}");
}
