//! Ports of the Go tests (peerq_test.go, review_regression_test.go,
//! stageb_test.go, stagec_test.go) plus checks of the Go-compatibility
//! helpers. The two end-to-end tests that need the built binary live in
//! tests/e2e.rs.

mod gocompat;
mod peerq;
mod review;
mod rustfix;
mod stageb;
mod stagec;

use std::collections::HashSet;
use std::sync::{Arc, Mutex};

use crate::config::{Participant, ServeConfig, sha256_hex};
use crate::gofmt::{Logger, rand_fill};
use crate::gotime::{Dur, Time};
use crate::store::{AskIn, ClaimIn, FinishIn, Job, Limits, Message, Store};

pub const TOK_GINARR: &str = "ginarr-token";
pub const TOK_ALDAMAN: &str = "aldaman-token";

/// A directory removed on drop (t.TempDir).
pub struct TempDir(pub String);

impl TempDir {
    pub fn new() -> TempDir {
        let mut r = [0u8; 8];
        rand_fill(&mut r);
        let p = std::env::temp_dir().join(format!("peerq-test-{}", crate::gofmt::hex(&r)));
        std::fs::create_dir_all(&p).unwrap();
        TempDir(p.to_string_lossy().into_owned())
    }
    pub fn path(&self) -> &str {
        &self.0
    }
    pub fn join(&self, s: &str) -> String {
        format!("{}/{s}", self.0)
    }
}

impl Drop for TempDir {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

pub fn participants() -> HashSet<String> {
    ["ginarr", "aldaman"].into_iter().map(String::from).collect()
}

pub fn test_store(dir: &str) -> Store {
    open_store(dir, Limits::default())
}

/// Store::open, retried briefly while "in use": a parallel test that forks a
/// fake agent holds a copy of the lock's descriptor until the child execs.
pub fn open_store(dir: &str, limits: Limits) -> Store {
    for _ in 0..200 {
        match Store::open(dir, &["aldaman".to_string()], limits.clone()) {
            Err(e) if e.contains("in use") => std::thread::sleep(std::time::Duration::from_millis(10)),
            r => return r.unwrap(),
        }
    }
    panic!("{dir} stays locked")
}

pub fn ask(s: &Store, req_id: &str) -> Message {
    s.ask(
        AskIn {
            from: "ginarr".into(),
            to: "aldaman".into(),
            kind: "review".into(),
            subject: "Review the briefing peer section".into(),
            body: "Please review.".into(),
            request_id: req_id.into(),
            ..Default::default()
        },
        &participants(),
    )
    .unwrap()
}

pub fn ask_with(s: &Store, subject: &str, body: &str) -> Result<Message, crate::store::StoreError> {
    s.ask(
        AskIn {
            from: "ginarr".into(),
            to: "aldaman".into(),
            subject: subject.into(),
            body: body.into(),
            ..Default::default()
        },
        &participants(),
    )
}

/// A settable clock shared with a store.
#[derive(Clone)]
pub struct Clock(Arc<Mutex<Time>>);

impl Clock {
    pub fn get(&self) -> Time {
        *self.0.lock().unwrap()
    }
    pub fn set(&self, t: Time) {
        *self.0.lock().unwrap() = t;
    }
    pub fn add(&self, d: Dur) {
        let t = self.get().add(d);
        self.set(t);
    }
    pub fn attach(&self, s: &Store) {
        let c = self.0.clone();
        s.set_clock(move || *c.lock().unwrap());
    }
}

pub fn clocked_store(dir: &str) -> (Store, Clock) {
    let s = test_store(dir);
    let c = Clock(Arc::new(Mutex::new(Time::now())));
    c.attach(&s);
    (s, c)
}

pub fn claim_now(s: &Store) -> Option<Job> {
    s.try_claim(&ClaimIn { worker: "aldaman".into(), ..Default::default() }).unwrap()
}

pub fn claim_as(s: &Store, home: &str, primary: bool) -> Option<Job> {
    s.try_claim(&ClaimIn { worker: "aldaman".into(), home: home.into(), primary, drain: false }).unwrap()
}

pub fn finish_run(s: &Store, j: &Job, class: &str, retry_after: Dur) -> Job {
    s.finish(&FinishIn {
        worker: "aldaman".into(),
        job: j.id.clone(),
        run: j.run.clone(),
        class: class.into(),
        reason: "test".into(),
        retry_after,
    })
    .unwrap()
}

pub fn serve_config() -> ServeConfig {
    let mut cfg = ServeConfig::default();
    cfg.participants.insert("ginarr".into(), Participant { token_sha256: sha256_hex(TOK_GINARR), worker: false });
    cfg.participants.insert("aldaman".into(), Participant { token_sha256: sha256_hex(TOK_ALDAMAN), worker: true });
    cfg
}

/// httptest.NewServer with the real handler; drop the guard to stop it.
pub struct TestServer {
    pub url: String,
    pub store: Arc<Store>,
    _stop: tokio::sync::watch::Sender<bool>,
    _dir: TempDir,
}

pub async fn test_server() -> TestServer {
    let dir = TempDir::new();
    let store = Arc::new(test_store(dir.path()));
    let app = Arc::new(crate::server::App::new(serve_config(), store.clone(), Logger::discard()));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let (tx, rx) = tokio::sync::watch::channel(false);
    tokio::spawn(crate::server::serve_on(listener, app, rx));
    TestServer { url, store, _stop: tx, _dir: dir }
}
