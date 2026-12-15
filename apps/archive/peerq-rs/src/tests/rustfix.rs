//! Regression tests for the review of the Rust port (Aldaman, 2026-10-22):
//! the stderr reader past WaitDelay, file I/O on the runtime thread, a
//! non-ASCII flag, and null in a config file.

use super::stageb::{job, run, worker_with};
use super::*;
use crate::config::{ServeConfig, from_json_go};
use crate::flag::FlagSet;
use crate::store::CLASS_TRANSIENT;
use crate::worker::WorkerConfig;
use std::time::{Duration, Instant};

/// A child of the agent keeps stderr open after the agent exited 0. Go's
/// cmd.Wait gives up after WaitDelay and reports ErrWaitDelay; the reader
/// must be stopped (not left behind holding the pipe) and the outcome must
/// say so instead of a plain no_reply.
#[tokio::test]
async fn stderr_held_open_ends_at_wait_delay() {
    let (w, _d, _) = worker_with("(exec sleep 30 >/dev/null) &\necho '{\"type\":\"turn.started\"}'\nexit 0\n");
    let start = Instant::now();
    let o = run(&w, &job("t#1", "t", 1)).await;
    let took = start.elapsed();
    assert!(took < Duration::from_secs(4), "run took {took:?}, past WaitDelay (1 s in tests)");
    assert!(o.class == CLASS_TRANSIENT && o.reason.contains("WaitDelay expired"), "{o:?}");
}

/// The store's lock is held across the journal fsync. While another thread
/// holds it (a stalled disk), the runtime thread must keep running timers.
#[tokio::test]
async fn store_calls_leave_the_runtime_free() {
    let dir = TempDir::new();
    let s = Arc::new(test_store(dir.path()));
    let (held_tx, held_rx) = std::sync::mpsc::channel();
    let s2 = s.clone();
    let holder = std::thread::spawn(move || {
        let _g = s2.lock();
        held_tx.send(()).unwrap();
        std::thread::sleep(Duration::from_millis(600));
    });
    held_rx.recv().unwrap();
    let start = Instant::now();
    let status = tokio::spawn({
        let s = s.clone();
        async move { s.blocking(|s| s.status()).await }
    });
    tokio::time::sleep(Duration::from_millis(50)).await;
    let ticked = start.elapsed();
    assert!(ticked < Duration::from_millis(300), "a 50 ms timer took {ticked:?} while the store was locked");
    let st = status.await.unwrap();
    assert!(start.elapsed() >= Duration::from_millis(400) && st.events == 0);
    holder.join().unwrap();
}

/// `peerq serve -é` used to panic slicing the flag name (exit 134).
#[test]
fn non_ascii_flag_is_unknown() {
    let mut fs = FlagSet::new("serve");
    fs.string("config", "", "server config");
    let e = fs.parse(&["-é".to_string()]).unwrap_err();
    assert_eq!(e.0, "flag provided but not defined: -é");
    let mut fs = FlagSet::new("serve");
    fs.string("config", "", "server config");
    assert!(fs.parse(&["-é=x".to_string()]).is_err());
}

/// json.Unmarshal leaves a field alone on null when it is a string, number,
/// bool or struct, and sets a slice or map to nil.
#[test]
fn null_keeps_config_defaults() {
    let w: WorkerConfig =
        from_json_go(br#"{"timeout":null,"codex":null,"model":null,"args":null,"env":null,"workdir":"/w"}"#).unwrap();
    let d = WorkerConfig::default();
    assert_eq!((w.timeout.as_str(), w.codex.as_str(), w.model.as_str()), ("20m", d.codex.as_str(), "gpt-6.1-sol"));
    assert!(w.args.is_empty() && w.env.is_empty() && w.workdir == "/w");
    assert_eq!(w.resume, d.resume, "an absent field keeps its default");
    let s: ServeConfig =
        from_json_go(br#"{"listen":null,"limits":null,"participants":{"a":{"token_sha256":null,"worker":null}}}"#)
            .unwrap();
    assert_eq!(s.listen, "127.0.0.1:7477");
    assert_eq!(s.limits.max_attempts, 0);
    assert!(!s.participants["a"].worker && s.participants["a"].token_sha256.is_empty());
    let s: ServeConfig = from_json_go(br#"{"limits":{"lease":null,"max_attempts":4}}"#).unwrap();
    assert_eq!((s.limits.lease.as_str(), s.limits.max_attempts), ("", 4));
}
