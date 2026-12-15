//! The worker runs under the participant's own Unix user. It claims jobs from
//! the server and starts that participant's agent (Codex) for each one. The
//! agent answers through the peer-queue MCP tool `reply`; the worker never
//! writes the history itself.

use regex::Regex;
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::fs::{File, OpenOptions};
use std::io::Write as _;
use std::os::unix::fs::OpenOptionsExt;
use std::os::unix::process::ExitStatusExt;
use std::process::{ExitStatus, Stdio};
use std::sync::{Arc, LazyLock, Mutex};
use std::time::{Duration, Instant};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::sync::watch;

use crate::cli::ApiClient;
use crate::config::{ClientConfig, LoadErr, load_json};
use crate::gofmt::{
    self, Logger, expand_home, go_list, go_quote, is_not_exist, join, nullable, path_err, query_escape,
};
use crate::gotime::{Dur, GoDur, HOUR, MILLISECOND, MINUTE, SECOND, Time, fmt_dur, parse_dur, round_dur};
use crate::store::{
    CLASS_AUTH, CLASS_NO_REPLY, CLASS_RATE_LIMIT, CLASS_RESUME, CLASS_TERMINAL, CLASS_TIMEOUT, CLASS_TRANSIENT,
    JOB_SUCCEEDED, Job, WorkerInfo, lock_dir, lock_file, mkdir_all, write_atomic,
};

#[derive(Deserialize, Serialize, Clone, Debug)]
#[serde(default)]
pub struct WorkerConfig {
    #[serde(deserialize_with = "nullable")]
    pub codex: String,
    #[serde(deserialize_with = "nullable")]
    pub workdir: String,
    #[serde(deserialize_with = "nullable")]
    pub state: String,
    #[serde(deserialize_with = "nullable")]
    pub timeout: String,
    #[serde(deserialize_with = "nullable")]
    pub mcp_name: String,
    /// New session: codex <args...> -
    #[serde(deserialize_with = "nullable")]
    pub args: Vec<String>,
    /// Follow-up: codex <resume_args...> <session> -
    #[serde(rename = "resume_args", deserialize_with = "nullable")]
    pub resume: Vec<String>,
    /// Extra KEY=VALUE pairs for the agent.
    #[serde(deserialize_with = "nullable")]
    pub env: Vec<String>,
    /// The queue's own CODEX_HOME with its own login, so the worker never
    /// shares auth.json with the interactive chat (roadmap peerq-v2, stage
    /// A). Empty means the agent's default home.
    #[serde(deserialize_with = "nullable")]
    pub codex_home: String,
    /// The pool (stage C′): one slot per CODEX_HOME, each with its own login
    /// and session map, one agent at a time each. The first is the primary:
    /// it inherits threads begun before the pool. Empty: codex_home.
    #[serde(deserialize_with = "nullable")]
    pub homes: Vec<String>,
    /// Leaving the pool: their slots finish the threads bound to them and
    /// take no new ones. Remove a home from here once status shows none of
    /// its threads waiting.
    #[serde(deserialize_with = "nullable")]
    pub drain_homes: Vec<String>,
    /// Used when the message does not name a model or effort.
    #[serde(deserialize_with = "nullable")]
    pub model: String,
    #[serde(deserialize_with = "nullable")]
    pub effort: String,
}

const CODEX_POLICY: [&str; 12] = [
    "-c",
    r#"sandbox_mode="read-only""#,
    "-c",
    r#"approval_policy="never""#,
    "-c",
    r#"mcp_servers.peerq.tools.read.approval_mode="approve""#,
    "-c",
    r#"mcp_servers.peerq.tools.reply.approval_mode="approve""#,
    // Live web search runs on the model side; the shell keeps no network.
    "-c",
    r#"web_search="live""#,
    // ChatGPT account connectors (Gmail, Drive, Sites...) are on by default;
    // the queue agent gets peerq read/reply only (stage A probe, 2026-10-22).
    "-c",
    "features.apps=false",
];

fn with_policy(head: &[&str]) -> Vec<String> {
    head.iter().chain(CODEX_POLICY.iter()).map(|s| s.to_string()).collect()
}

impl Default for WorkerConfig {
    fn default() -> Self {
        WorkerConfig {
            codex: "~/.local/bin/codex".into(),
            workdir: "~/peerq-work".into(),
            state: "~/.local/share/peerq-worker".into(),
            timeout: "20m".into(),
            mcp_name: "peerq".into(),
            // `exec resume` has no --sandbox flag, so both set it through -c.
            // MCP tool calls need approval by default and approval_policy=never
            // rejects them, so read and reply of this server are pre-approved
            // (Aldaman's self-test, 2026-10-21).
            args: with_policy(&["exec", "--json", "--skip-git-repo-check"]),
            resume: with_policy(&["exec", "resume", "--json", "--skip-git-repo-check"]),
            env: Vec::new(),
            codex_home: String::new(),
            homes: Vec::new(),
            drain_homes: Vec::new(),
            model: "gpt-6.1-sol".into(),
            effort: "medium".into(),
        }
    }
}

/// A configuration cap, not a measured capacity (roadmap peerq-v2).
pub const MAX_HOMES: usize = 6;

pub fn load_worker_config(path: &str) -> Result<WorkerConfig, String> {
    let mut c = match load_json::<WorkerConfig>(path) {
        Ok(c) => c,
        Err(LoadErr { not_exist: true, .. }) => WorkerConfig::default(),
        Err(e) => return Err(e.msg),
    };
    c.codex = expand_home(&c.codex);
    c.workdir = expand_home(&c.workdir);
    c.state = expand_home(&c.state);
    c.codex_home = expand_home(&c.codex_home);
    for h in c.homes.iter_mut().chain(c.drain_homes.iter_mut()) {
        *h = expand_home(h);
    }
    let n = c.homes.len() + c.drain_homes.len();
    if n > MAX_HOMES {
        return Err(format!("homes: {n}, at most {MAX_HOMES}"));
    }
    if !c.drain_homes.is_empty() && c.homes.is_empty() {
        return Err("drain_homes needs homes".into());
    }
    Ok(c)
}

/// home_id names a CODEX_HOME on the server: its base name without the dot.
pub fn home_id(path: &str) -> String {
    if path.is_empty() {
        return String::new();
    }
    let b = gofmt::base(path);
    b.strip_prefix('.').unwrap_or(&b).to_string()
}

/// One slot: one CODEX_HOME, one agent at a time.
pub struct Slot {
    pub cfg: Arc<WorkerConfig>,
    pub cli: ApiClient,
    pub timeout: Dur,
    pub log: Logger,
    /// Id sent with claims; empty without a pool.
    pub home: String,
    /// Empty: cfg.codex_home.
    pub codex_home: String,
    /// Where sessions.json lives; empty: cfg.state.
    pub state: String,
    pub primary: bool,
    pub drain: bool,
    /// sessions.json read-modify-write; never held while an agent runs.
    smu: Arc<Mutex<()>>,
}

impl Slot {
    pub fn new(cfg: Arc<WorkerConfig>, cli: ApiClient, timeout: Dur, log: Logger) -> Slot {
        Slot {
            cfg,
            cli,
            timeout,
            log,
            home: String::new(),
            codex_home: String::new(),
            state: String::new(),
            primary: false,
            drain: false,
            smu: Arc::new(Mutex::new(())),
        }
    }
}

/// The finish report.
#[derive(Serialize)]
struct FinishReq<'a> {
    job: &'a str,
    run: &'a str,
    attempt: i64,
    class: &'a str,
    reason: &'a str,
    #[serde(rename = "retry_after_s", skip_serializing_if = "crate::gofmt::is_zero_i64")]
    retry_after: i64,
}

async fn sleep(cancel: &mut watch::Receiver<bool>, d: Dur) {
    tokio::select! {
        _ = crate::gofmt::cancelled(cancel) => {}
        _ = tokio::time::sleep(Duration::from_nanos(d.max(0) as u64)) => {}
    }
}

fn cancelled(cancel: &watch::Receiver<bool>) -> bool {
    *cancel.borrow()
}

/// File work (the run log, sessions.json with its fsync) runs on tokio's
/// blocking pool, never on a runtime thread: a stalled disk must not stop
/// the kill timers, signals and claim loops of the other slots.
async fn off_executor<T: Send + 'static>(f: impl FnOnce() -> T + Send + 'static) -> T {
    match tokio::task::spawn_blocking(f).await {
        Ok(v) => v,
        Err(e) => std::panic::resume_unwind(e.into_panic()),
    }
}

/// Go's exec.ErrWaitDelay: the agent's output pipes stayed open (a child
/// holding them) for WaitDelay after it was done.
const WAIT_DELAY_ERR: &str = "exec: WaitDelay expired before I/O complete";
const WAIT_DELAY: Duration = Duration::from_secs(if cfg!(test) { 1 } else { 10 });

pub async fn run_worker(
    cfg: WorkerConfig,
    cc: ClientConfig,
    log: Logger,
    cancel: watch::Receiver<bool>,
) -> Result<(), String> {
    let d = parse_dur(&cfg.timeout).map_err(|e| format!("timeout: {e}"))?;
    for dir in [cfg.workdir.clone(), join(&[&cfg.state, "runs"])] {
        mkdir_all(&dir)?;
    }
    // One worker per state dir: two would resume the same Codex sessions.
    let _lock = lock_dir(&cfg.state)?;
    let cfg = Arc::new(cfg);
    let (slots, _locks) = make_slots(&cfg, &ApiClient::new(cc.clone()), d, &log)?;
    let mut info = WorkerInfo {
        model: cfg.model.clone(),
        effort: cfg.effort.clone(),
        version: crate::VERSION.into(),
        ..Default::default()
    };
    if cfg.homes.is_empty() {
        info.home = if cfg.codex_home.is_empty() { "default".into() } else { cfg.codex_home.clone() };
    }
    for w in &slots {
        if !w.home.is_empty() {
            info.homes.push(w.home.clone());
        }
    }
    log.info("worker started", &[("server", &cc.url), ("home", &info.home), ("homes", &go_list(&info.homes))]);
    // hello clears auth holds: the owner restarts the worker after a new login.
    let mut backoff = SECOND;
    let mut cancel_rx = cancel.clone();
    loop {
        let r = tokio::select! {
            r = slots[0].cli.post::<serde_json::Value>("/api/hello", Some(&info), None) => r,
            _ = crate::gofmt::cancelled(&mut cancel_rx) => return Ok(()),
        };
        match r {
            Ok(_) => break,
            Err(e) => {
                log.warn("hello failed", &[("err", &e), ("retry_in", &GoDur(backoff))]);
            }
        }
        sleep(&mut cancel_rx, backoff).await;
        if cancelled(&cancel_rx) {
            return Ok(());
        }
        backoff = (backoff * 2).min(MINUTE);
    }
    let info = Arc::new(info);
    let mut tasks = Vec::new();
    for w in slots {
        let info = info.clone();
        let cancel = cancel.clone();
        tasks.push(tokio::spawn(async move { w.run_loop(&info, cancel).await }));
    }
    for t in tasks {
        let _ = t.await;
    }
    Ok(())
}

/// make_slots builds one slot per home that has a login. A home without one
/// is left out with an error in the log, so one broken login does not stop
/// the others; with none left the worker refuses to start. Each slot holds a
/// flock in its CODEX_HOME for the worker's lifetime: one agent per home,
/// also across workers with different state dirs.
pub fn make_slots(
    cfg: &Arc<WorkerConfig>,
    cli: &ApiClient,
    timeout: Dur,
    log: &Logger,
) -> Result<(Vec<Arc<Slot>>, Vec<File>), String> {
    if cfg.homes.is_empty() {
        // Back from a pool: the session maps live per home now, and threads
        // are bound to homes; keep homes: [<home 1>] instead.
        if std::fs::metadata(join(&[&cfg.state, "homes"])).is_ok() {
            return Err(format!(
                "{} has per-home state from a pool; set homes to keep at least the first home",
                cfg.state
            ));
        }
        if !cfg.codex_home.is_empty() {
            // Without a login every job would fail; refuse to claim any.
            let auth = join(&[&cfg.codex_home, "auth.json"]);
            if let Err(e) = std::fs::metadata(&auth) {
                return Err(format!(
                    "codex_home {} has no login (run codex login --device-auth with CODEX_HOME set): {}",
                    cfg.codex_home,
                    path_err("stat", &auth, &e)
                ));
            }
        }
        return Ok((vec![Arc::new(Slot::new(cfg.clone(), cli.clone(), timeout, log.clone()))], Vec::new()));
    }
    let mut slots = Vec::new();
    let mut locks: Vec<File> = Vec::new();
    let mut seen = std::collections::HashSet::new();
    let mut real: BTreeMap<String, String> = BTreeMap::new();
    let all: Vec<String> = cfg.homes.iter().chain(cfg.drain_homes.iter()).cloned().collect();
    for (i, h) in all.iter().enumerate() {
        let id = home_id(h);
        if !seen.insert(id.clone()) {
            return Err(format!("homes: {id} twice"));
        }
        let auth = join(&[h, "auth.json"]);
        if let Err(e) = std::fs::metadata(&auth) {
            log.error("home has no login; not started", &[("home", h), ("err", &path_err("stat", &auth, &e))]);
            continue;
        }
        let rp = std::fs::canonicalize(h).map_err(|e| path_err("lstat", h, &e))?.to_string_lossy().into_owned();
        if let Some(other) = real.get(&rp) {
            return Err(format!("homes: {other} and {h} are the same directory"));
        }
        real.insert(rp.clone(), h.clone());
        let lock = lock_file(&join(&[&rp, "peerq-worker.lock"])).map_err(|e| format!("home {h}: {e}"))?;
        locks.push(lock);
        let state = join(&[&cfg.state, "homes", &id]);
        mkdir_all(&state)?;
        if i == 0 {
            // The single-home map belongs to the primary home (stage A used it).
            let old = join(&[&cfg.state, "sessions.json"]);
            let cur = join(&[&state, "sessions.json"]);
            if std::fs::symlink_metadata(&cur).is_err_and(|e| is_not_exist(&e))
                && let Err(e) = std::fs::rename(&old, &cur)
                && !is_not_exist(&e)
            {
                return Err(format!("rename {old} {cur}: {}", gofmt::errno_text(&e)));
            }
        }
        let mut s = Slot::new(cfg.clone(), cli.clone(), timeout, log.with("home", &id));
        s.home = id;
        s.codex_home = h.clone();
        s.state = state;
        s.primary = i == 0;
        s.drain = i >= cfg.homes.len();
        slots.push(Arc::new(s));
    }
    if slots.is_empty() {
        return Err(format!("no home in {} has a login", go_list(&all)));
    }
    Ok((slots, locks))
}

/// How a run ended, as the worker saw it.
#[derive(Default, Debug, Clone)]
pub struct RunEnd {
    pub timed_out: bool,
    /// Go's exec error text: "exit status 1", "signal: killed"; None for success.
    pub exit_err: Option<String>,
    /// Last structured error from the JSON events.
    pub agent_err: String,
    /// Tail of stderr: config and early resume failures land only here.
    pub stderr: String,
    pub scan_err: Option<String>,
    pub resumed: bool,
    pub timeout: Dur,
}

#[derive(Default, Debug, Clone, PartialEq)]
pub struct Outcome {
    pub class: String,
    pub reason: String,
    pub retry_after: Dur,
}

fn outcome(class: &str, reason: impl Into<String>) -> Outcome {
    Outcome { class: class.into(), reason: reason.into(), retry_after: 0 }
}

/// The part of a lease kept for stopping the agent and reporting.
const LEASE_MARGIN: Dur = 3 * MINUTE;
/// The least worth starting an agent for.
const MIN_RUN: Dur = MINUTE;

// Patterns over the agent's error text. The auth ones include Codex
// 0.163.0's refresh failures (login/src/auth/manager.rs); the terminal ones
// its config errors, printed to stderr before any JSON event
// (exec/src/lib.rs); "Session not found" is its failed resume. Go's \b, \d,
// \D and \s are ASCII-only, hence the explicit classes.
static AUTH_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)(?-u:\b)401(?-u:\b)|unauthori[sz]ed|refresh[ _]token|could not be refreshed|sign in again|log out and sign in|signed in to another account|not logged in|log ?in again|token (has )?expired|invalid_grant").unwrap()
});
static RATE_RE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"(?i)(?-u:\b)429(?-u:\b)|rate[ _]limit|usage limit|too many requests|quota").unwrap());
static RESUME_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)session not found|thread not found|no session|cannot resume|failed to resume|rollout").unwrap()
});
static TERM_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)(?-u:\b)40[03](?-u:\b)|invalid_request_error|not supported|unsupported|unknown model|model_not_found|invalid value|unknown variant|forbidden|permission denied|error loading config|error parsing -c|error loading rules").unwrap()
});
static WAIT_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)(?:retry[- ]after|try again in)[^0-9]{0,3}([0-9]+)[\t\n\f\r ]*(ms|s|sec|seconds?|m|min|minutes?|h|hours?)?(?-u:\b)").unwrap()
});
// Codex formats a known reset as local time: "3:04 PM", or
// "Oct 23rd, 2026 3:04 PM" when it is not today (protocol/src/error.rs).
static RESET_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(
        r"(?i)try again at ((?:([A-Z][a-z]{2}) ([0-9]{1,2})(?:st|nd|rd|th), ([0-9]{4}) )?([0-9]{1,2}:[0-9]{2} [AP]M))",
    )
    .unwrap()
});

/// classify turns how the agent ended into a failure class for the server.
/// Order matters: a 429 is not a terminal 4xx, an auth failure is not a
/// network blip. Exit 0 without a reply is no_reply; the server ignores the
/// class when the reply already settled the job.
pub fn classify(r: &RunEnd) -> Outcome {
    if r.timed_out {
        return outcome(CLASS_TIMEOUT, format!("agent timed out after {}", fmt_dur(r.timeout)));
    }
    let mut msg = r.agent_err.clone();
    if msg.is_empty() && r.exit_err.is_some() {
        msg = last_lines(&r.stderr, 5);
    }
    if msg.is_empty() && r.exit_err.is_none() && r.scan_err.is_none() {
        return outcome(CLASS_NO_REPLY, "agent exited without replying");
    }
    let mut reason = msg.clone();
    if reason.is_empty() {
        reason = match (&r.scan_err, &r.exit_err) {
            (Some(s), _) => format!("reading agent events: {s}"),
            (None, Some(e)) => format!("agent: {e}"),
            (None, None) => String::new(),
        };
    }
    let mut o = outcome("", reason);
    if AUTH_RE.is_match(&msg) {
        o.class = CLASS_AUTH.into();
    } else if RATE_RE.is_match(&msg) {
        o.class = CLASS_RATE_LIMIT.into();
        o.retry_after = retry_after(&msg, &jiff::Zoned::now());
    } else if r.resumed && RESUME_RE.is_match(&msg) {
        o.class = CLASS_RESUME.into();
    } else if TERM_RE.is_match(&msg) {
        o.class = CLASS_TERMINAL.into();
    } else {
        o.class = CLASS_TRANSIENT.into();
    }
    o
}

/// The last n non-empty lines of s.
pub fn last_lines(s: &str, n: usize) -> String {
    let mut out: Vec<&str> = Vec::new();
    for l in s.trim().split('\n').rev() {
        if out.len() == n {
            break;
        }
        let l = l.trim();
        if !l.is_empty() {
            out.push(l);
        }
    }
    out.reverse();
    out.join("\n")
}

fn month(abbr: &str) -> Option<i8> {
    const M: [&str; 12] = ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"];
    M.iter().position(|m| *m == abbr.to_lowercase()).map(|i| i as i8 + 1)
}

/// "3:04 PM" -> (hour, minute), the way Go's time.Parse reads it.
fn clock(s: &str) -> Option<(i8, i8)> {
    let (hm, ampm) = s.split_once(' ')?;
    let (h, m) = hm.split_once(':')?;
    let mut h: i8 = h.parse().ok()?;
    let m: i8 = m.parse().ok()?;
    if !(0..=12).contains(&h) || !(0..=59).contains(&m) {
        return None;
    }
    match ampm.to_uppercase().as_str() {
        "PM" if h < 12 => h += 12,
        "AM" if h == 12 => h = 0,
        _ => {}
    }
    Some((h, m))
}

/// retry_after reads the wait a rate-limit error names: "retry after 30s",
/// "try again in 5 minutes", or Codex's absolute local reset time, read in
/// now's time zone.
pub fn retry_after(msg: &str, now: &jiff::Zoned) -> Dur {
    if let Some(c) = RESET_RE.captures(msg) {
        let tz = now.time_zone().clone();
        let at = (|| {
            let (h, mi) = clock(&c[5])?;
            if let Some(mon) = c.get(2) {
                let mo = month(mon.as_str())?;
                let d: i8 = c[3].parse().ok()?;
                let y: i16 = c[4].parse().ok()?;
                let dt = jiff::civil::Date::new(y, mo, d).ok()?; // Go: day out of range
                dt.at(h, mi, 0, 0).to_zoned(tz).ok()
            } else {
                let at = now.date().at(h, mi, 0, 0).to_zoned(tz).ok()?;
                if at < *now {
                    // minutes are rounded down; a reset never lies in the past
                    return at.checked_add(jiff::SignedDuration::from_mins(1)).ok();
                }
                Some(at)
            }
        })();
        if let Some(at) = at
            && at > *now
        {
            return at.timestamp().duration_since(now.timestamp()).as_nanos().clamp(0, i64::MAX as i128) as i64;
        }
    }
    let Some(c) = WAIT_RE.captures(msg) else { return 0 };
    let n: i64 = c[1].parse().unwrap_or(0);
    let u = c.get(2).map(|m| m.as_str().to_lowercase()).unwrap_or_default();
    let unit = if u == "ms" {
        MILLISECOND
    } else if u.starts_with('m') {
        MINUTE
    } else if u.starts_with('h') {
        HOUR
    } else {
        SECOND
    };
    n.wrapping_mul(unit)
}

/// Go's (*exec.ExitError).Error() for a status.
fn exit_text(st: ExitStatus) -> Option<String> {
    if st.success() {
        return None;
    }
    if let Some(code) = st.code() {
        return Some(format!("exit status {code}"));
    }
    let sig = st.signal().unwrap_or(0);
    let name = match sig {
        libc::SIGHUP => "hangup",
        libc::SIGINT => "interrupt",
        libc::SIGQUIT => "quit",
        libc::SIGILL => "illegal instruction",
        libc::SIGTRAP => "trace/breakpoint trap",
        libc::SIGABRT => "aborted",
        libc::SIGBUS => "bus error",
        libc::SIGFPE => "floating point exception",
        libc::SIGKILL => "killed",
        libc::SIGUSR1 => "user defined signal 1",
        libc::SIGSEGV => "segmentation fault",
        libc::SIGUSR2 => "user defined signal 2",
        libc::SIGPIPE => "broken pipe",
        libc::SIGALRM => "alarm clock",
        libc::SIGTERM => "terminated",
        _ => "",
    };
    let mut s = if name.is_empty() { format!("signal {sig}") } else { format!("signal: {name}") };
    if st.core_dumped() {
        s.push_str(" (core dumped)");
    }
    Some(s)
}

/// Keeps the last max bytes written to it.
struct TailBuf {
    max: usize,
    b: Vec<u8>,
}

impl TailBuf {
    fn write(&mut self, p: &[u8]) {
        self.b.extend_from_slice(p);
        if self.b.len() > self.max {
            let cut = self.b.len() - self.max;
            self.b.drain(..cut);
        }
    }
}

#[derive(Deserialize, Default)]
#[serde(default)]
struct AgentEvent {
    #[serde(rename = "type")]
    kind: String,
    thread_id: String,
    session_id: String,
    message: String,
    error: Option<AgentErr>,
}

#[derive(Deserialize, Default)]
#[serde(default)]
struct AgentErr {
    message: String,
}

/// The max line bufio.Scanner takes with the 16 MiB buffer.
const MAX_LINE: usize = 16 << 20;

/// Reads the agent's JSONL events, line by line like bufio.Scanner. It
/// reports the session id the moment "thread.started" carries it, and keeps
/// the last error the agent printed ("error" message, "turn.failed"
/// error.message).
pub struct EventScanner {
    buf: Vec<u8>,
    seen: bool,
    pub agent_err: String,
    pub err: Option<String>,
}

impl EventScanner {
    pub fn new() -> EventScanner {
        EventScanner { buf: Vec::new(), seen: false, agent_err: String::new(), err: None }
    }

    fn line(&mut self, line: &[u8], on_session: &mut dyn FnMut(&str)) {
        let line = line.strip_suffix(b"\r").unwrap_or(line);
        let Ok(ev) = serde_json::from_slice::<AgentEvent>(line) else { return };
        let id = if ev.thread_id.is_empty() { &ev.session_id } else { &ev.thread_id };
        if !id.is_empty() && !self.seen {
            self.seen = true;
            on_session(id);
        }
        if ev.kind == "error" && !ev.message.is_empty() {
            self.agent_err = ev.message;
        } else if let Some(e) = ev.error.filter(|e| !e.message.is_empty()) {
            self.agent_err = e.message;
        }
    }

    /// Feed a chunk; after a read error (a line over 16 MiB) the rest is ignored.
    pub fn feed(&mut self, chunk: &[u8], on_session: &mut dyn FnMut(&str)) {
        if self.err.is_some() {
            return;
        }
        // The pending bytes hold no newline: look only at the new ones.
        let mut from = self.buf.len();
        self.buf.extend_from_slice(chunk);
        let mut start = 0;
        while let Some(i) = self.buf[from..].iter().position(|&c| c == b'\n') {
            let end = from + i;
            let line = self.buf[start..end].to_vec();
            self.line(&line, on_session);
            start = end + 1;
            from = start;
        }
        self.buf.drain(..start);
        if self.buf.len() >= MAX_LINE {
            self.err = Some("bufio.Scanner: token too long".into());
            self.buf = Vec::new();
        }
    }

    /// EOF: the last line without a newline counts too.
    pub fn finish(&mut self, on_session: &mut dyn FnMut(&str)) {
        if self.err.is_none() && !self.buf.is_empty() {
            let line = std::mem::take(&mut self.buf);
            self.line(&line, on_session);
        }
    }
}

impl Default for EventScanner {
    fn default() -> Self {
        Self::new()
    }
}

/// scan_events over a complete byte string (tests).
pub fn scan_events(data: &[u8], on_session: &mut dyn FnMut(&str)) -> (String, Option<String>) {
    let mut s = EventScanner::new();
    s.feed(data, on_session);
    s.finish(on_session);
    (s.agent_err, s.err)
}

fn safe_name(s: &str) -> String {
    s.chars().map(|c| if c == '/' || c == '#' || c == ' ' { '_' } else { c }).collect()
}

/// create_run_log opens a new log for one agent run. A manual retry restarts
/// the attempt count, so the name carries the start time as well, and the
/// file is created exclusively: an earlier run's log is never overwritten.
pub fn create_run_log(dir: &str, job: &str, attempt: i64) -> Result<(File, String), String> {
    let now = Time::now();
    let d = jiff::tz::TimeZone::UTC.to_datetime(now.0);
    let base = format!(
        "{}-{attempt}-{:04}{:02}{:02}T{:02}{:02}{:02}Z",
        safe_name(job),
        d.year(),
        d.month(),
        d.day(),
        d.hour(),
        d.minute(),
        d.second()
    );
    let mut i = 0;
    loop {
        let name = if i > 0 { format!("{base}.{i}.jsonl") } else { format!("{base}.jsonl") };
        let path = join(&[dir, &name]);
        match OpenOptions::new().write(true).create_new(true).mode(0o600).open(&path) {
            Ok(f) => return Ok((f, path)),
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists && i < 99 => i += 1,
            Err(e) => return Err(path_err("open", &path, &e)),
        }
    }
}

impl Slot {
    /// The claim loop for this slot's home until cancel.
    pub async fn run_loop(self: Arc<Self>, info: &WorkerInfo, mut cancel: watch::Receiver<bool>) {
        let mut path = "/api/claim?timeout=50s".to_string();
        if !self.home.is_empty() {
            path += &format!("&home={}", query_escape(&self.home));
            if self.primary {
                path += "&primary=1";
            }
            if self.drain {
                path += "&drain=1";
            }
        }
        let mut backoff = SECOND;
        while !cancelled(&cancel) {
            // info again: the server may have restarted
            let r = tokio::select! {
                r = self.cli.post::<Job>(&path, Some(info), None) => r,
                _ = crate::gofmt::cancelled(&mut cancel) => return,
            };
            match r {
                Err(e) => {
                    self.log.warn("claim failed", &[("err", &e), ("retry_in", &GoDur(backoff))]);
                    sleep(&mut cancel, backoff).await;
                    backoff = (backoff * 2).min(MINUTE);
                    continue;
                }
                Ok(j) => {
                    backoff = SECOND;
                    if let Some(j) = j {
                        self.handle(&j, cancel.clone()).await;
                    }
                }
            }
        }
    }

    pub async fn handle(&self, j: &Job, mut cancel: watch::Receiver<bool>) {
        let attempt = j.attempt; // Claim returns the attempt being started, counted from 1
        let log = self.log.with("job", &j.id).with("attempt", attempt).with("run", &j.run);
        log.info("job claimed", &[]);
        let out = self.run_agent(j, attempt, &log, cancel.clone()).await;
        if out.class == CLASS_RESUME {
            // Before the report: a lost finish must not leave the broken session in place.
            if let Err(e) = self.forget_session_async(&j.thread).await {
                log.error("forget broken session", &[("err", &e)]);
            }
        }
        // Always report, after the agent has exited: that releases the thread.
        // The server ignores the class when the reply already settled the job.
        let req = FinishReq {
            job: &j.id,
            run: &j.run,
            attempt,
            class: &out.class,
            reason: &out.reason,
            retry_after: out.retry_after / SECOND,
        };
        let mut after = Job::default();
        for t in 0.. {
            match self.cli.post::<Job>("/api/finish", Some(&req), None).await {
                Ok(j) => {
                    after = j.unwrap_or_default();
                    break;
                }
                Err(e) => {
                    if t == 4 {
                        // the lease frees the thread in the end
                        log.error("finish failed", &[("err", &e)]);
                        return;
                    }
                }
            }
            sleep(&mut cancel, (t + 1) * 2 * SECOND).await;
        }
        if after.state == JOB_SUCCEEDED {
            log.info("job answered", &[]);
        } else {
            log.warn("job not answered", &[("class", &out.class), ("reason", &out.reason), ("state", &after.state)]);
        }
    }

    pub fn prompt(&self, j: &Job, attempt: i64) -> String {
        let (t, s, a, mcp, id) = (go_quote(&j.thread), j.seq, attempt, &self.cfg.mcp_name, go_quote(&j.id));
        format!(
            "You were started by peer-queue for one job.

Thread: {thread}
Message to answer: seq {s}
Attempt: {a}

1. Call the {mcp} tool \"read\" with thread={t} to see the conversation.
2. Do what message {s} asks, within your own rules.
3. Answer exactly once with the {mcp} tool \"reply\": thread={t}, in_reply_to={s},
   request_id={id}, body=<your answer>.
   If reply says the message was already answered, stop: the job is done.
If you cannot do the task, still reply and say why. The history keeps what
you send; it is never edited. Do not write files for this job.",
            thread = j.thread
        )
    }

    /// run_timeout keeps the agent inside its lease, with room to stop it and
    /// report, so a run never outlives the server's idea of it. ok is false
    /// when the lease is too short for that: the agent is not started at all.
    pub fn run_timeout(&self, j: &Job) -> (Dur, bool) {
        let mut d = self.timeout;
        if j.lease_until.is_zero() {
            return (d, true);
        }
        d = d.min(j.lease_until.until() - LEASE_MARGIN);
        (d, d >= MIN_RUN.min(self.timeout))
    }

    /// agent_env is explicit: no bot tokens or Telegram state leak into the agent.
    pub fn agent_env(&self) -> Vec<String> {
        let mut env = vec![format!("PEERQ_TOKEN={}", self.cli.cfg.token)];
        for k in ["HOME", "USER", "LOGNAME", "PATH", "LANG", "LC_ALL", "TZ", "XDG_RUNTIME_DIR"] {
            if let Some(v) = std::env::var_os(k) {
                env.push(format!("{k}={}", v.to_string_lossy()));
            }
        }
        let h = if self.codex_home.is_empty() { &self.cfg.codex_home } else { &self.codex_home };
        if !h.is_empty() {
            env.push(format!("CODEX_HOME={h}"));
        }
        env.extend(self.cfg.env.iter().cloned());
        env
    }

    pub async fn run_agent(&self, j: &Job, attempt: i64, log: &Logger, cancel: watch::Receiver<bool>) -> Outcome {
        let (timeout, ok) = self.run_timeout(j);
        if !ok {
            return outcome(
                CLASS_TRANSIENT,
                format!("lease leaves {} to run, under {}", fmt_dur(round_dur(timeout, SECOND)), fmt_dur(MIN_RUN)),
            );
        }
        let cfg = &self.cfg;
        let mcp_args = vec![
            "-c".to_string(),
            format!(
                "mcp_servers.{}.url={}",
                cfg.mcp_name,
                go_quote(&format!("{}/mcp", self.cli.cfg.url.trim_end_matches('/')))
            ),
            "-c".to_string(),
            format!("mcp_servers.{}.bearer_token_env_var={}", cfg.mcp_name, go_quote("PEERQ_TOKEN")),
        ];
        let model = if j.model.is_empty() { &cfg.model } else { &j.model };
        let effort = if j.effort.is_empty() { &cfg.effort } else { &j.effort };
        let mut model_args = Vec::new();
        if !model.is_empty() {
            model_args.extend(["-c".to_string(), format!("model={}", go_quote(model))]);
        }
        if !effort.is_empty() {
            model_args.extend(["-c".to_string(), format!("model_reasoning_effort={}", go_quote(effort))]);
        }
        let session = match self.session_async(&j.thread).await {
            Ok(s) => s,
            // Starting fresh would orphan the old session; a broken map needs a person.
            Err(e) => return outcome(CLASS_TERMINAL, e),
        };
        let mut args: Vec<String> = if session.is_empty() { cfg.args.clone() } else { cfg.resume.clone() };
        args.extend(model_args);
        args.extend(mcp_args);
        if !session.is_empty() {
            args.push(session.clone());
        }
        args.push("-".into());

        let (runs, jid) = (join(&[&cfg.state, "runs"]), j.id.clone());
        let (out, run_log) = match off_executor(move || create_run_log(&runs, &jid, attempt)).await {
            Ok(x) => x,
            Err(e) => return outcome(CLASS_TRANSIENT, e),
        };
        // The run log is written by a task on the blocking pool; stdout and
        // stderr hand it their chunks in the order they are read.
        let (out_tx, mut out_rx) = tokio::sync::mpsc::unbounded_channel::<Vec<u8>>();
        let writer = tokio::task::spawn_blocking(move || {
            let mut out = out;
            while let Some(b) = out_rx.blocking_recv() {
                let _ = out.write_all(&b);
            }
        });
        let mut cmd = tokio::process::Command::new(&cfg.codex);
        cmd.args(&args).current_dir(&cfg.workdir).env_clear();
        for kv in self.agent_env() {
            if let Some((k, v)) = kv.split_once('=') {
                cmd.env(k, v);
            }
        }
        // Own process group, so the timeout takes the agent's children too.
        cmd.process_group(0).stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped()).kill_on_drop(true);
        log.info(
            "agent start",
            &[
                ("model", model),
                ("effort", effort),
                ("resume", &!session.is_empty()),
                ("timeout", &GoDur(timeout)),
                ("log", &run_log),
            ],
        );
        let mut child = match cmd.spawn() {
            Ok(c) => c,
            Err(e) => return outcome(CLASS_TRANSIENT, format!("fork/exec {}: {}", cfg.codex, gofmt::errno_text(&e))),
        };
        let pid = child.id().map(|p| p as i32).unwrap_or(0);
        let start = Instant::now();
        let deadline = start + Duration::from_nanos(timeout.max(0) as u64);

        let prompt = self.prompt(j, attempt);
        let mut stdin = child.stdin.take();
        let stdin_task = tokio::spawn(async move {
            if let Some(si) = stdin.as_mut() {
                let _ = si.write_all(prompt.as_bytes()).await;
            }
            drop(stdin);
        });
        let tail = Arc::new(Mutex::new(TailBuf { max: 8 << 10, b: Vec::new() }));
        let mut stderr = child.stderr.take();
        let (out2, tail2) = (out_tx.clone(), tail.clone());
        let mut stderr_task = tokio::spawn(async move {
            let Some(se) = stderr.as_mut() else { return };
            let mut buf = vec![0u8; 32 << 10];
            loop {
                match se.read(&mut buf).await {
                    Ok(0) | Err(_) => return,
                    Ok(n) => {
                        let _ = out2.send(buf[..n].to_vec());
                        tail2.lock().unwrap_or_else(|e| e.into_inner()).write(&buf[..n]);
                    }
                }
            }
        });

        let mut stdout = child.stdout.take();
        let mut scanner = EventScanner::new();
        let remember = session.is_empty();
        let mut started: Option<String> = None;
        // Saved at once, off the executor: a crash later must not lose it.
        // Awaited before the outcome, so it lands before the finish report.
        let mut save: Option<tokio::task::JoinHandle<Result<(), String>>> = None;
        enum Ev {
            Read(std::io::Result<usize>),
            Limit,
            Cancel,
        }
        let mut warned = false;
        let mut cancel_rx = cancel.clone();
        let mut killed_at: Option<Instant> = None;
        let mut cancelled_first = false;
        let mut buf = vec![0u8; 64 << 10];
        let mut drain_err = false;
        // Read events to EOF; on the deadline or cancel kill the process group
        // and keep draining for at most 10 s more (Go's WaitDelay).
        if let Some(so) = stdout.as_mut() {
            loop {
                let limit = match killed_at {
                    Some(k) => k + Duration::from_secs(10),
                    None => deadline,
                };
                let ev = tokio::select! {
                    r = so.read(&mut buf) => Ev::Read(r),
                    _ = tokio::time::sleep_until(limit.into()) => Ev::Limit,
                    _ = crate::gofmt::cancelled(&mut cancel_rx), if killed_at.is_none() => Ev::Cancel,
                };
                match ev {
                    Ev::Read(Ok(0)) | Ev::Read(Err(_)) => break,
                    Ev::Read(Ok(n)) => {
                        let _ = out_tx.send(buf[..n].to_vec());
                        scanner.feed(&buf[..n], &mut |id| started = Some(id.to_string()));
                        if let Some(id) = started.take().filter(|_| remember && save.is_none()) {
                            save = Some(self.remember_session_task(&j.thread, &id));
                        }
                        if let (Some(e), false) = (&scanner.err, warned) {
                            // Keep the pipe drained, or the agent blocks writing and wait never returns.
                            log.warn("agent events", &[("err", e)]);
                            warned = true;
                        }
                    }
                    Ev::Limit | Ev::Cancel if killed_at.is_none() => {
                        cancelled_first = matches!(ev, Ev::Cancel);
                        // SAFETY: signalling the agent's own process group.
                        unsafe { libc::kill(-pid, libc::SIGKILL) };
                        killed_at = Some(Instant::now());
                    }
                    _ => {
                        drain_err = true; // WaitDelay expired
                        break;
                    }
                }
            }
        }
        scanner.finish(&mut |id| started = Some(id.to_string()));
        if let Some(id) = started.take().filter(|_| remember && save.is_none()) {
            save = Some(self.remember_session_task(&j.thread, &id));
        }
        let status = if killed_at.is_some() {
            child.wait().await.ok()
        } else {
            tokio::select! {
                s = child.wait() => s.ok(),
                _ = tokio::time::sleep_until(deadline.into()) => {
                    // SAFETY: as above.
                    unsafe { libc::kill(-pid, libc::SIGKILL) };
                    child.wait().await.ok()
                }
                _ = crate::gofmt::cancelled(&mut cancel_rx) => {
                    cancelled_first = true;
                    // SAFETY: as above.
                    unsafe { libc::kill(-pid, libc::SIGKILL) };
                    child.wait().await.ok()
                }
            }
        };
        // Go's WaitDelay: stderr gets 10 s to reach EOF after the agent is
        // gone. Past that the reader is stopped and awaited, so its pipe is
        // closed now rather than whenever the last holder exits.
        if tokio::time::timeout(WAIT_DELAY, &mut stderr_task).await.is_err() {
            stderr_task.abort();
            let _ = stderr_task.await;
            drain_err = true;
        }
        stdin_task.abort();
        let _ = stdin_task.await;
        drop(out_tx);
        if tokio::time::timeout(WAIT_DELAY, writer).await.is_err() {
            log.warn("run log still being written", &[("log", &run_log)]);
        }
        if let Some(h) = save
            && let Ok(Err(e)) = h.await
        {
            log.error("save session", &[("err", &e)]);
        }
        let mut exit_err = match status {
            Some(s) => exit_text(s),
            None => Some("wait: no child process".into()),
        };
        if drain_err && exit_err.is_none() {
            // as cmd.Wait: an exit error wins, else the unfinished I/O
            exit_err = Some(WAIT_DELAY_ERR.into());
        }
        let timed_out = !cancelled_first && Instant::now() >= deadline;
        let stderr_text = String::from_utf8_lossy(&tail.lock().unwrap_or_else(|e| e.into_inner()).b).into_owned();
        classify(&RunEnd {
            timed_out,
            exit_err,
            agent_err: scanner.agent_err,
            stderr: stderr_text,
            scan_err: scanner.err,
            resumed: !session.is_empty(),
            timeout,
        })
    }

    fn sessions_path(&self) -> String {
        join(&[if self.state.is_empty() { &self.cfg.state } else { &self.state }, "sessions.json"])
    }

    pub fn session(&self, thread: &str) -> Result<String, String> {
        let _g = self.smu.lock().unwrap_or_else(|e| e.into_inner());
        Ok(load_sessions(&self.sessions_path())?.get(thread).cloned().unwrap_or_default())
    }

    pub fn remember_session(&self, thread: &str, id: &str) -> Result<(), String> {
        let (t, id) = (thread.to_string(), id.to_string());
        edit_sessions(&self.sessions_path(), &self.smu, move |m| {
            m.insert(t, id);
            true
        })
    }

    pub fn forget_session(&self, thread: &str) -> Result<(), String> {
        let t = thread.to_string();
        edit_sessions(&self.sessions_path(), &self.smu, move |m| m.remove(&t).is_some())
    }

    /// session, read on the blocking pool.
    pub async fn session_async(&self, thread: &str) -> Result<String, String> {
        let (p, smu, t) = (self.sessions_path(), self.smu.clone(), thread.to_string());
        off_executor(move || {
            let _g = smu.lock().unwrap_or_else(|e| e.into_inner());
            Ok(load_sessions(&p)?.get(&t).cloned().unwrap_or_default())
        })
        .await
    }

    /// remember_session started on the blocking pool.
    fn remember_session_task(&self, thread: &str, id: &str) -> tokio::task::JoinHandle<Result<(), String>> {
        let (p, smu, t, id) = (self.sessions_path(), self.smu.clone(), thread.to_string(), id.to_string());
        tokio::task::spawn_blocking(move || {
            edit_sessions(&p, &smu, move |m| {
                m.insert(t, id);
                true
            })
        })
    }

    /// forget_session on the blocking pool.
    pub async fn forget_session_async(&self, thread: &str) -> Result<(), String> {
        let (p, smu, t) = (self.sessions_path(), self.smu.clone(), thread.to_string());
        off_executor(move || edit_sessions(&p, &smu, move |m| m.remove(&t).is_some())).await
    }
}

/// load_sessions reads the thread -> session map. A missing file is an empty
/// map; a broken one is an error, never an empty map that the next save would
/// write over the old entries. Caller holds the slot's smu.
fn load_sessions(p: &str) -> Result<BTreeMap<String, String>, String> {
    match std::fs::read(p) {
        Err(e) if is_not_exist(&e) => Ok(BTreeMap::new()),
        Err(e) => Err(path_err("open", p, &e)),
        Ok(b) => serde_json::from_slice::<Option<BTreeMap<String, String>>>(&b)
            .map(Option::unwrap_or_default)
            .map_err(|e| format!("{p}: {e}")),
    }
}

/// A read-modify-write of sessions.json under smu, saved atomically (fsync,
/// rename) when edit reports a change.
fn edit_sessions(
    p: &str,
    smu: &Mutex<()>,
    edit: impl FnOnce(&mut BTreeMap<String, String>) -> bool,
) -> Result<(), String> {
    let _g = smu.lock().unwrap_or_else(|e| e.into_inner());
    let mut m = load_sessions(p)?;
    if !edit(&mut m) {
        return Ok(());
    }
    write_atomic(p, gofmt::marshal_indent(&m).as_bytes(), 0o600)
}
