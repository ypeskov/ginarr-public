//! stagec_test.go: a pool of CODEX_HOMEs, threads bound to the home that
//! holds their Codex session.

use super::peerq::test_slot;
use super::*;
use crate::cli::{ApiClient, stalled};
use crate::config::ClientConfig;
use crate::gotime::{HOUR, MINUTE, SECOND};
use crate::store::{CLASS_AUTH, CLASS_RATE_LIMIT, ReplyIn, Status, WorkerInfo, WorkerView};
use crate::worker::{WorkerConfig, load_worker_config, make_slots};

fn reply(s: &Store, from: &str, thread: &str, body: &str) {
    s.reply(ReplyIn { from: from.into(), thread: thread.into(), body: body.into(), ..Default::default() }).unwrap();
}

#[test]
fn thread_bound_to_home() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    let m = ask(&s, "");
    let j = claim_as(&s, "codex-peerq-2", false).unwrap();
    assert_eq!(j.home, "codex-peerq-2");
    reply(&s, "aldaman", &m.thread, "answer");
    finish_run(&s, &j, "", 0);
    reply(&s, "ginarr", &m.thread, "follow-up");
    assert!(claim_as(&s, "codex-peerq-1", true).is_none(), "follow-up went to another home");
    assert!(claim_as(&s, "", false).is_none(), "follow-up went to a worker without homes");
    let w = s.status().waiting;
    assert!(w.len() == 1 && w[0].seq == 3 && w[0].home == "codex-peerq-2", "{w:?}");
    s.close();
    let (s2, _) = clocked_store(dir.path());
    assert!(claim_as(&s2, "codex-peerq-1", true).is_none(), "binding lost on replay");
    assert_eq!(claim_as(&s2, "codex-peerq-2", false).map(|j| j.seq), Some(3));
}

/// A thread claimed before the pool has its session in the primary home.
#[test]
fn legacy_thread_goes_to_primary() {
    let dir = TempDir::new();
    let (s, _) = clocked_store(dir.path());
    let m = ask(&s, "");
    let j = claim_now(&s).unwrap(); // no home: a single-home worker
    reply(&s, "aldaman", &m.thread, "answer");
    finish_run(&s, &j, "", 0);
    reply(&s, "ginarr", &m.thread, "follow-up");
    assert!(claim_as(&s, "codex-peerq-2", false).is_none(), "legacy thread went to a secondary home");
    assert_eq!(claim_as(&s, "codex-peerq-1", true).map(|j| j.seq), Some(3));
}

#[test]
fn homes_run_in_parallel() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    ask(&s, "one");
    clock.add(SECOND);
    ask(&s, "two");
    let a = claim_as(&s, "codex-peerq-1", true).unwrap();
    let b = claim_as(&s, "codex-peerq-2", false).unwrap();
    assert_ne!(a.thread, b.thread);
    assert_eq!(s.status().runs.len(), 2);
}

/// auth_required belongs to one login; a rate limit to the whole account.
#[test]
fn hold_per_home_cooldown_shared() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    ask(&s, "one");
    clock.add(SECOND);
    ask(&s, "two");
    let a = claim_as(&s, "codex-peerq-1", true).unwrap();
    finish_run(&s, &a, CLASS_AUTH, 0);
    assert!(claim_as(&s, "codex-peerq-1", true).is_none(), "held home claimed");
    let b = claim_as(&s, "codex-peerq-2", false).expect("a hold on one home stopped the other");
    assert!(s.status().workers["aldaman"].holds["codex-peerq-1"].starts_with("auth_required"));
    finish_run(&s, &b, CLASS_RATE_LIMIT, 5 * MINUTE);
    s.hello("aldaman", WorkerInfo::default()).unwrap();
    for h in ["codex-peerq-1", "codex-peerq-2"] {
        assert!(claim_as(&s, h, h == "codex-peerq-1").is_none(), "{h} claimed during the shared cooldown");
    }
    clock.add(6 * MINUTE);
    assert!(claim_as(&s, "codex-peerq-1", true).is_some(), "hello should have lifted the hold");
}

#[test]
fn make_slots_cases() {
    let dir = TempDir::new();
    let home = |name: &str, login: bool| {
        let h = dir.join(name);
        std::fs::create_dir_all(&h).unwrap();
        if login {
            std::fs::write(format!("{h}/auth.json"), "{}").unwrap();
        }
        h
    };
    let state = dir.join("state");
    std::fs::create_dir_all(&state).unwrap();
    std::fs::write(format!("{state}/sessions.json"), r#"{"old":"sess-old"}"#).unwrap();
    let homes = vec![home(".codex-peerq-1", true), home(".codex-peerq-2", false), home(".codex-peerq-3", true)];
    let cfg = Arc::new(WorkerConfig { state: state.clone(), homes: homes.clone(), ..Default::default() });
    let cli = ApiClient::new(ClientConfig { url: String::new(), token: "t".into() });
    let log = Logger::discard();
    let (slots, locks) = make_slots(&cfg, &cli, MINUTE, &log).unwrap();
    assert!(
        slots.len() == 2
            && slots[0].home == "codex-peerq-1"
            && slots[0].primary
            && slots[1].home == "codex-peerq-3"
            && !slots[1].primary,
        "slots: {:?}",
        slots.iter().map(|s| (&s.home, s.primary)).collect::<Vec<_>>()
    );
    assert_eq!(slots[0].session("old").unwrap(), "sess-old", "the single-home map should move to the primary home");
    assert_eq!(slots[1].session("old").unwrap(), "", "a secondary home sees the primary's sessions");
    assert!(slots[1].agent_env().join(" ").contains(&format!("CODEX_HOME={}", homes[2])));
    // A second worker (another state dir) cannot take a home in use.
    let other_state = TempDir::new();
    let other = Arc::new(WorkerConfig {
        state: other_state.path().into(),
        homes: vec![homes[2].clone()],
        ..Default::default()
    });
    let e = make_slots(&other, &cli, MINUTE, &log).err().expect("home shared by two workers");
    assert!(e.contains("in use"), "{e}");
    drop(locks);
    // Back to a single home after a pool: refused, the maps are per home now.
    let single = Arc::new(WorkerConfig { state: state.clone(), ..Default::default() });
    assert!(make_slots(&single, &cli, MINUTE, &log).is_err(), "pool state silently dropped");
    let alias = dir.join(".codex-peerq-alias");
    std::os::unix::fs::symlink(&homes[0], &alias).unwrap();
    let c = Arc::new(WorkerConfig { state: state.clone(), homes: vec![homes[0].clone(), alias], ..Default::default() });
    let e = make_slots(&c, &cli, MINUTE, &log).err().expect("symlinked alias accepted");
    assert!(e.contains("same directory"), "{e}");
    let c = Arc::new(WorkerConfig {
        state: state.clone(),
        homes: vec![homes[0].clone(), homes[0].clone()],
        ..Default::default()
    });
    assert!(make_slots(&c, &cli, MINUTE, &log).is_err(), "duplicate home accepted");
    let c = Arc::new(WorkerConfig {
        state: state.clone(),
        homes: vec![home(".codex-peerq-9", false)],
        ..Default::default()
    });
    assert!(make_slots(&c, &cli, MINUTE, &log).is_err(), "no home with a login, but the worker would start");
    let too_many = dir.join("w.json");
    std::fs::write(&too_many, r#"{"homes":["a","b","c","d","e","f","g"]}"#).unwrap();
    assert!(load_worker_config(&too_many).is_err(), "seven homes accepted");
    let _ = test_slot;
}

/// A home leaving the pool finishes its own threads and takes no new ones.
#[test]
fn draining_home() {
    let dir = TempDir::new();
    let (s, clock) = clocked_store(dir.path());
    let m = ask(&s, "old");
    let j = claim_as(&s, "codex-peerq-2", false).unwrap();
    reply(&s, "aldaman", &m.thread, "answer");
    finish_run(&s, &j, "", 0);
    reply(&s, "ginarr", &m.thread, "follow-up");
    clock.add(SECOND);
    ask(&s, "new");
    let drain = || {
        s.try_claim(&ClaimIn { worker: "aldaman".into(), home: "codex-peerq-2".into(), primary: false, drain: true })
            .unwrap()
    };
    assert_eq!(drain().map(|c| c.thread), Some(m.thread.clone()), "draining home should take its own follow-up");
    assert!(drain().is_none(), "draining home took a new thread");
    let c = claim_as(&s, "codex-peerq-1", true).expect("the new thread goes to an active home");
    assert_ne!(c.thread, m.thread);
}

#[test]
fn wait_stalled() {
    let now = Time::now();
    let th = "t1";
    let base = || {
        let mut st = Status::default();
        st.workers.insert("aldaman".into(), WorkerView { homes: vec!["h1".into(), "h2".into()], ..Default::default() });
        st.waiting =
            vec![Job { id: "t1#3".into(), thread: th.into(), seq: 3, worker: "aldaman".into(), ..Default::default() }];
        st
    };
    assert_eq!(stalled(&base(), th, 1, now).0, 0, "plain pending job");
    let mut st = base();
    st.workers.get_mut("aldaman").unwrap().cooldown_until = now.add(HOUR);
    let (code, why) = stalled(&st, th, 1, now);
    assert!(code == 3 && why.contains("rate-limited"), "cooldown: {code} {why}");
    let mut st = base();
    st.workers.get_mut("aldaman").unwrap().holds.insert("h1".into(), "auth_required: x".into());
    assert_eq!(stalled(&st, th, 1, now).0, 0, "one held home of two: the other can take an unbound job");
    st.waiting[0].home = "h1".into();
    assert_eq!(stalled(&st, th, 1, now).0, 3, "bound to the held home");
    let mut st = base();
    let w = st.workers.get_mut("aldaman").unwrap();
    w.holds.insert("h1".into(), "a".into());
    w.holds.insert("h2".into(), "b".into());
    assert_eq!(stalled(&st, th, 1, now).0, 3, "every home held");
    let mut st = base();
    st.waiting.clear();
    st.failed = vec![Job {
        id: "t1#3".into(),
        thread: th.into(),
        seq: 3,
        reason: "terminal: 400".into(),
        ..Default::default()
    }];
    let (code, why) = stalled(&st, th, 1, now);
    assert!(code == 1 && why.contains("400"), "failed: {code} {why}");
    assert_eq!(stalled(&st, th, 5, now).0, 0, "an older failed job is not the one awaited");
}
