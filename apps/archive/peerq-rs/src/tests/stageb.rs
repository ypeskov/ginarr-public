//! stageb_test.go: run ownership, failure classes, the start window and the
//! worker's session map, all on one slot.

use super::peerq::{test_slot, write_exec};
use super::*;
use crate::config::ClientConfig;
use crate::gotime::{HOUR, MINUTE, SECOND};
use crate::store::{
    CLASS_AUTH, CLASS_NO_REPLY, CLASS_RATE_LIMIT, CLASS_RESUME, CLASS_TERMINAL, CLASS_TIMEOUT, CLASS_TRANSIENT,
    EV_CLAIM, Event, JOB_FAILED, JOB_PENDING, JOB_RUNNING, JOB_SUCCEEDED, PRIORITY_AGING, ReplyIn, WorkerInfo, job_id,
    lock_dir,
};
use crate::worker::{RunEnd, Slot, WorkerConfig, classify, retry_after};

fn reply(s: &Store, from: &str, thread: &str, body: &str) {
    s.reply(ReplyIn { from: from.into(), thread: thread.into(), body: body.into(), ..Default::default() }).unwrap();
}

/// A reply settles the job at once, but the follow-up waits until the agent
/// that wrote it has exited and the worker released the run.
#[test]
fn follow_up_waits_for_release() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    let m = ask(&s, "");
    let j = claim_now(&s).unwrap();
    reply(&s, "aldaman", &m.thread, "answer");
    let got = s.job(&j.id).unwrap();
    assert!(got.state == JOB_SUCCEEDED && got.run == j.run, "reply should settle the job and keep the run: {got:?}");
    reply(&s, "ginarr", &m.thread, "follow-up");
    assert!(claim_now(&s).is_none(), "follow-up handed out while the run is active");
    let got = finish_run(&s, &j, CLASS_NO_REPLY, 0);
    assert!(got.state == JOB_SUCCEEDED && got.run.is_empty(), "finish after reply should only release: {got:?}");
    assert_eq!(claim_now(&s).map(|j| j.seq), Some(3));
}

#[test]
fn expired_lease_frees_thread() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    let m = ask(&s, "");
    claim_now(&s);
    reply(&s, "aldaman", &m.thread, "answer");
    reply(&s, "ginarr", &m.thread, "follow-up");
    clock.add(26 * MINUTE); // the worker died without a finish
    assert_eq!(claim_now(&s).map(|j| j.seq), Some(3), "lease expiry should free the thread");
}

/// Manual retry restarts the attempt count; the old run's finish must not
/// touch the new hand-out even though both are attempt 1.
#[test]
fn late_finish_after_manual_retry() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    ask(&s, "");
    let r1 = claim_now(&s).unwrap();
    let got = finish_run(&s, &r1, CLASS_TERMINAL, 0);
    assert!(got.state == JOB_FAILED && got.attempt == 1, "terminal should fail at once: {got:?}");
    s.retry(&r1.id).unwrap();
    let r2 = claim_now(&s).unwrap();
    assert!(r2.attempt == 1 && r2.run != r1.run, "{r2:?}");
    let got = finish_run(&s, &r1, CLASS_NO_REPLY, 0);
    assert!(got.state == JOB_RUNNING && got.run == r2.run, "late finish of the old run changed the new one: {got:?}");
}

#[test]
fn run_ownership_survives_restart() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    let m = ask(&s, "");
    let j = claim_now(&s).unwrap();
    reply(&s, "aldaman", &m.thread, "answer");
    reply(&s, "ginarr", &m.thread, "follow-up");
    s.close();
    let s2 = test_store(dir.path());
    assert!(claim_now(&s2).is_none(), "restart forgot the active run");
    let runs = s2.status().runs;
    assert!(runs.len() == 1 && runs[0].run == j.run && runs[0].state == JOB_SUCCEEDED, "{runs:?}");
    finish_run(&s2, &j, "", 0);
    assert_eq!(claim_now(&s2).map(|j| j.seq), Some(3));
}

#[test]
fn transient_backoff() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    ask(&s, "");
    let j = claim_now(&s).unwrap();
    let got = finish_run(&s, &j, CLASS_TRANSIENT, 0);
    assert!(got.state == JOB_PENDING && !got.not_before.is_zero(), "{got:?}");
    let d = got.not_before.sub(clock.get());
    assert!((22 * SECOND..=38 * SECOND).contains(&d), "first backoff {d}, want 30s ±25%");
    assert!(claim_now(&s).is_none(), "claimed during backoff");
    assert_eq!(s.status().waiting.len(), 1);
    clock.set(got.not_before.add(SECOND));
    assert_eq!(claim_now(&s).map(|j| j.attempt), Some(2));
}

#[test]
fn rate_limit_cooldown() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    ask(&s, "a");
    let j = claim_now(&s).unwrap();
    let got = finish_run(&s, &j, CLASS_RATE_LIMIT, 5 * MINUTE);
    assert!(got.state == JOB_PENDING && got.attempt == 0, "rate limit should refund the attempt: {got:?}");
    clock.add(SECOND);
    ask(&s, "b"); // the cooldown is the worker's, not the job's
    assert!(claim_now(&s).is_none(), "claimed during cooldown");
    assert!(!s.status().workers["aldaman"].cooldown_until.is_zero());
    s.close();
    let s2 = test_store(dir.path());
    clock.attach(&s2);
    assert!(claim_now(&s2).is_none(), "restart forgot the cooldown");
    clock.add(5 * MINUTE + SECOND);
    let c = claim_now(&s2).unwrap();
    assert!(c.id == j.id && c.attempt == 1, "after cooldown: {c:?}");
}

#[test]
fn auth_hold_until_hello() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    ask(&s, "");
    let j = claim_now(&s).unwrap();
    finish_run(&s, &j, CLASS_AUTH, 0);
    assert!(claim_now(&s).is_none(), "claimed while auth is held");
    assert!(s.status().workers["aldaman"].holds["all"].starts_with("auth_required"));
    s.hello(
        "aldaman",
        WorkerInfo {
            home: "/h/.codex-peerq-1".into(),
            model: "gpt-6.1-sol".into(),
            effort: "medium".into(),
            ..Default::default()
        },
    )
    .unwrap();
    assert_eq!(claim_now(&s).map(|j| j.attempt), Some(1));
}

/// A reply that landed before the timeout wins over the timeout.
#[test]
fn timeout_with_accepted_reply() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    let m = ask(&s, "");
    let j = claim_now(&s).unwrap();
    reply(&s, "aldaman", &m.thread, "answer");
    let got = finish_run(&s, &j, CLASS_TIMEOUT, 0);
    assert!(got.state == JOB_SUCCEEDED && got.run.is_empty(), "{got:?}");
}

#[test]
fn start_window() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    s.lock().limits.max_starts_per_hour = 2;
    ask(&s, "");
    let first = clock.get();
    for i in 0..2 {
        let j = claim_now(&s).unwrap_or_else(|| panic!("claim {i}"));
        finish_run(&s, &j, CLASS_TRANSIENT, 0);
        clock.add(5 * MINUTE); // past the backoff
    }
    assert!(claim_now(&s).is_none(), "third start inside the hour");
    s.close();
    let lim = Limits { max_starts_per_hour: 2, ..Default::default() };
    let s2 = super::open_store(dir.path(), lim);
    let at = Clock(Arc::new(Mutex::new(clock.get())));
    at.attach(&s2);
    assert!(claim_now(&s2).is_none(), "restart reset the window");
    at.set(first.add(HOUR + SECOND));
    assert_eq!(claim_now(&s2).map(|j| j.attempt), Some(3));
}

#[test]
fn classify_cases() {
    let exit = || Some("exit status 1".to_string());
    let e = |agent: &str| RunEnd { exit_err: exit(), agent_err: agent.into(), ..Default::default() };
    let se = |stderr: &str| RunEnd { exit_err: exit(), stderr: stderr.into(), ..Default::default() };
    let cases: Vec<(RunEnd, &str)> = vec![
        (RunEnd { timed_out: true, exit_err: exit(), ..Default::default() }, CLASS_TIMEOUT),
        (RunEnd::default(), CLASS_NO_REPLY),
        (
            e(
                r#"unexpected status 400 Bad Request: {"error":{"type":"invalid_request_error","message":"The 'gpt-nonexistent-9' model is not supported when using Codex with a ChatGPT account."}}"#,
            ),
            CLASS_TERMINAL,
        ),
        (e("unexpected status 401 Unauthorized: refresh token was already used"), CLASS_AUTH),
        // Codex 0.163.0 refresh failures, verbatim (login/src/auth/manager.rs).
        (e("Your access token could not be refreshed. Please log out and sign in again."), CLASS_AUTH),
        (
            e(
                "Your access token could not be refreshed because your refresh token has expired. Please log out and sign in again.",
            ),
            CLASS_AUTH,
        ),
        (
            e(
                "Your access token could not be refreshed because you have since logged out or signed in to another account. Please sign in again.",
            ),
            CLASS_AUTH,
        ),
        (e("429 Too Many Requests: usage limit reached, try again in 12 minutes"), CLASS_RATE_LIMIT),
        (e("You’ve hit your usage limit. Try again at 3:04 PM."), CLASS_RATE_LIMIT),
        (e("stream disconnected before completion: connection reset by peer"), CLASS_TRANSIENT),
        (RunEnd { exit_err: exit(), ..Default::default() }, CLASS_TRANSIENT),
        // Config and resume failures reach only stderr (exec/src/lib.rs).
        (
            se("Error loading config.toml: unknown variant `hgh`, expected one of `low`, `medium`, `high`\n"),
            CLASS_TERMINAL,
        ),
        (se("Error parsing -c overrides: invalid value\n"), CLASS_TERMINAL),
        (
            RunEnd {
                exit_err: exit(),
                stderr: "Error: Session not found: 0199-abc\n".into(),
                resumed: true,
                ..Default::default()
            },
            CLASS_RESUME,
        ),
        (se("warning: slow\nconnection refused\n"), CLASS_TRANSIENT),
        // stderr does not override a clean exit, a read error does.
        (RunEnd { stderr: "Error loading rules: x".into(), ..Default::default() }, CLASS_NO_REPLY),
        (RunEnd { scan_err: Some("token too long".into()), ..Default::default() }, CLASS_TRANSIENT),
    ];
    for (end, want) in cases {
        let got = classify(&end);
        assert_eq!(got.class, want, "{end:?}: got {} ({})", got.class, got.reason);
    }
}

#[test]
fn retry_after_cases() {
    let tz = jiff::tz::TimeZone::fixed(jiff::tz::offset(3));
    let now = jiff::civil::date(2026, 10, 22).at(14, 0, 30, 0).to_zoned(tz).unwrap();
    for (msg, want) in [
        ("try again in 12 minutes", 12 * MINUTE),
        ("Retry-After: 30", 30 * SECOND),
        ("You’ve hit your usage limit. Try again at 3:04 PM.", HOUR + 3 * MINUTE + 30 * SECOND),
        (
            "Visit https://chatgpt.com/settings/usage to purchase more credits or try again at Oct 23rd, 2026 9:15 AM.",
            19 * HOUR + 14 * MINUTE + 30 * SECOND,
        ),
        ("You’ve hit your usage limit. Try again later.", 0),
    ] {
        assert_eq!(retry_after(msg, &now), want, "{msg:?}");
    }
}

pub(super) fn worker_with(script: &str) -> (Slot, TempDir, String) {
    let dir = TempDir::new();
    let state = dir.join("state");
    std::fs::create_dir_all(format!("{state}/runs")).unwrap();
    let agent = dir.join("fake-agent");
    write_exec(&agent, &format!("#!/bin/sh\ncat >/dev/null\n{script}"));
    let cfg = WorkerConfig {
        codex: agent,
        workdir: dir.path().into(),
        state: state.clone(),
        mcp_name: "peerq".into(),
        args: Vec::new(),
        resume: Vec::new(),
        model: String::new(),
        effort: String::new(),
        ..Default::default()
    };
    (test_slot(cfg, 5 * SECOND), dir, state)
}

pub(super) fn job(id: &str, thread: &str, seq: i64) -> Job {
    Job { id: id.into(), thread: thread.into(), seq, ..Default::default() }
}

pub(super) async fn run(w: &Slot, j: &Job) -> crate::worker::Outcome {
    let (_tx, rx) = tokio::sync::watch::channel(false);
    w.run_agent(j, 1, &w.log, rx).await
}

/// The order seen in the bogus-model run log: the session starts, then the
/// turn fails with HTTP 400. Terminal, and the session id is kept.
#[tokio::test]
async fn model_error_after_thread_started() {
    let (w, _d, _) = worker_with(
        r#"echo '{"type":"thread.started","thread_id":"sess-1"}'
echo '{"type":"turn.started"}'
echo '{"type":"error","message":"unexpected status 400 Bad Request: invalid_request_error: model is not supported"}'
echo '{"type":"turn.failed","error":{"message":"unexpected status 400 Bad Request: invalid_request_error: model is not supported"}}'
exit 1
"#,
    );
    let o = run(&w, &job("t#1", "t", 1)).await;
    assert!(o.class == CLASS_TERMINAL && o.reason.contains("400"), "{o:?}");
    assert_eq!(w.session("t").unwrap(), "sess-1");
}

#[test]
fn sessions_concurrent_edits() {
    let (w, _d, _) = worker_with("");
    std::thread::scope(|sc| {
        for i in 0..20 {
            let w = &w;
            sc.spawn(move || w.remember_session(&format!("t{i}"), &format!("s{i}")).unwrap());
        }
    });
    for i in 0..20 {
        assert_eq!(w.session(&format!("t{i}")).unwrap(), format!("s{i}"), "t{i} lost");
    }
}

#[tokio::test]
async fn broken_sessions_not_overwritten() {
    let (w, _d, state) = worker_with("");
    let path = format!("{state}/sessions.json");
    std::fs::write(&path, r#"{"old": "sess-old""#).unwrap();
    let _ = w.remember_session("new", "sess-new");
    assert_eq!(std::fs::read_to_string(&path).unwrap(), r#"{"old": "sess-old""#, "broken map was overwritten");
    assert_eq!(run(&w, &job("x#1", "x", 1)).await.class, CLASS_TERMINAL, "a broken map must stop the run");
}

#[test]
fn run_timeout_inside_lease() {
    let w = test_slot(WorkerConfig::default(), 20 * MINUTE);
    let (d, ok) = w.run_timeout(&Job { lease_until: Time::now().add(10 * MINUTE), ..Default::default() });
    assert!(ok && d <= 7 * MINUTE + SECOND, "timeout {d} outlives the lease minus margin");
    assert_eq!(w.run_timeout(&Job::default()), (20 * MINUTE, true));
    for left in [30 * SECOND, 2 * MINUTE, 3 * MINUTE + 59 * SECOND] {
        let (d, ok) = w.run_timeout(&Job { lease_until: Time::now().add(left), ..Default::default() });
        assert!(!ok, "{left} of lease left: would run for {d}");
    }
}

#[test]
fn worker_state_lock() {
    let dir = TempDir::new();
    let _l = lock_dir(dir.path()).unwrap();
    assert!(lock_dir(dir.path()).is_err(), "second worker on one state dir");
}

#[test]
fn priority_with_aging() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    let hi = |subject: &str, prio: &str| {
        s.ask(
            AskIn {
                from: "ginarr".into(),
                to: "aldaman".into(),
                subject: subject.into(),
                body: "b".into(),
                priority: prio.into(),
                ..Default::default()
            },
            &participants(),
        )
    };
    ask(&s, "old normal");
    clock.add(SECOND);
    hi("urgent", "high").unwrap();
    assert!(hi("x", "urgent!").is_err(), "bad priority accepted");
    let j = claim_now(&s).unwrap();
    assert_eq!(j.priority, "high", "high should go first");
    finish_run(&s, &j, CLASS_TERMINAL, 0);
    // A normal job that waited past the aging limit ranks with a fresh high one.
    clock.add(PRIORITY_AGING);
    hi("urgent 2", "high").unwrap();
    assert_eq!(claim_now(&s).unwrap().priority, "", "aged normal should beat a newer high");
}

/// A config error printed to stderr before any JSON event is terminal, not
/// three transient attempts.
#[tokio::test]
async fn stderr_only_config_error() {
    let (w, _d, _) = worker_with("echo 'Error loading config.toml: unknown variant `hgh`' >&2\nexit 1\n");
    let o = run(&w, &job("t#1", "t", 1)).await;
    assert!(o.class == CLASS_TERMINAL && o.reason.contains("hgh"), "{o:?}");
}

#[tokio::test]
async fn stderr_resume_failure() {
    let (w, _d, _) = worker_with("echo 'Error: Session not found: sess-gone' >&2\nexit 1\n");
    w.remember_session("t", "sess-gone").unwrap();
    assert_eq!(run(&w, &job("t#3", "t", 3)).await.class, CLASS_RESUME);
}

/// An event line over the scanner limit must not leave the agent blocked on
/// a full pipe: the rest is drained, the run ends, and the error is reported.
#[tokio::test]
async fn oversized_event_drained() {
    let (w, _d, _) = worker_with(
        "head -c 17000000 /dev/zero | tr '\\0' 'x'\necho\necho '{\"type\":\"thread.started\",\"thread_id\":\"late\"}'\nexit 0\n",
    );
    let o = tokio::time::timeout(std::time::Duration::from_secs(4), run(&w, &job("t#1", "t", 1)))
        .await
        .expect("agent blocked after an oversized event");
    assert!(o.class == CLASS_TRANSIENT && o.reason.contains("reading agent events"), "{o:?}");
}

#[tokio::test]
async fn lease_too_short_not_started() {
    let (w, _d, state) = worker_with("echo started >&2\n");
    let j = Job { lease_until: Time::now().add(2 * MINUTE), ..job("t#1", "t", 1) };
    assert_eq!(run(&w, &j).await.class, CLASS_TRANSIENT);
    assert_eq!(std::fs::read_dir(format!("{state}/runs")).unwrap().count(), 0, "agent was started");
}

/// Outcome and restriction are one journal line: no crash can leave a
/// refunded, runnable job without its hold or cooldown.
#[test]
fn restriction_in_same_event() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    ask(&s, "");
    let j = claim_now(&s).unwrap();
    finish_run(&s, &j, CLASS_AUTH, 0);
    s.close();
    let b = std::fs::read_to_string(dir.join("events.jsonl")).unwrap();
    let last = b.trim().lines().last().unwrap();
    assert!(last.contains(r#""type":"job_state""#) && last.contains(r#""hold":"auth_required"#), "last event: {last}");
    let s2 = test_store(dir.path());
    assert!(claim_now(&s2).is_none(), "hold lost on replay");
}

/// A v1 claim (no run id) replays with its lease and is not reissued early.
#[test]
fn legacy_claim_keeps_lease() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    let m = ask(&s, "");
    s.lock()
        .append_raw(Event {
            kind_: EV_CLAIM.into(),
            job: job_id(&m.thread, 1),
            worker: "aldaman".into(),
            attempt: 1,
            lease_until: clock.get().add(25 * MINUTE),
            ..Default::default()
        })
        .unwrap();
    s.close();
    let (s2, clock2) = clocked_store(dir.path());
    clock2.set(clock.get().add(MINUTE));
    assert!(claim_now(&s2).is_none(), "live v1 lease reissued");
    clock2.set(clock.get().add(26 * MINUTE));
    let c = claim_now(&s2).unwrap();
    assert!(c.attempt == 2 && !c.run.is_empty(), "{c:?}");
}

#[test]
fn concurrent_claims_one_job() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    ask(&s, "");
    let n = std::thread::scope(|sc| {
        let hs: Vec<_> = (0..8).map(|_| sc.spawn(|| claim_now(&s).is_some())).collect();
        hs.into_iter().map(|h| h.join().unwrap()).filter(|x| *x).count()
    });
    assert_eq!(n, 1, "{n} claims of one job");
}

#[test]
fn status_effective_model() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    s.hello(
        "aldaman",
        WorkerInfo {
            home: "/h/.codex-peerq-1".into(),
            model: "gpt-6.1-sol".into(),
            effort: "medium".into(),
            ..Default::default()
        },
    )
    .unwrap();
    ask(&s, "");
    claim_now(&s);
    let r = s.status().runs;
    assert!(
        r.len() == 1 && r[0].model == "gpt-6.1-sol" && r[0].effort == "medium" && r[0].home == "/h/.codex-peerq-1",
        "{r:?}"
    );
}

/// hello is not journalled; after a server restart the next claim restores
/// the worker's home and defaults in status.
#[tokio::test]
async fn claim_carries_worker_info() {
    let ts = test_server().await;
    let cli = crate::cli::ApiClient::new(ClientConfig { url: ts.url.clone(), token: TOK_ALDAMAN.into() });
    let info = WorkerInfo {
        home: "/h/.codex-peerq-1".into(),
        model: "gpt-6.1-sol".into(),
        effort: "medium".into(),
        ..Default::default()
    };
    cli.post::<Job>("/api/claim?timeout=10ms", Some(&info), None).await.unwrap();
    let w = ts.store.status().workers["aldaman"].clone();
    assert!(w.home == info.home && w.model == info.model, "{w:?}");
}
