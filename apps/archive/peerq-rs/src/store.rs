//! The store is the single writer of the exchange history. Every change is one
//! JSON line appended to events.jsonl and fsynced before the caller hears
//! "accepted". Everything else (in-memory state, state.json, the per-message
//! Markdown files) is a view rebuilt from that log on start.

use jiff::tz::TimeZone;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::{BTreeMap, HashMap, HashSet};
use std::fmt;
use std::fs::{File, OpenOptions};
use std::io::Write as _;
use std::os::fd::AsRawFd;
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};
use tokio::sync::watch;

use crate::gofmt::{
    self, err_out, go_quote, hex, is_false, is_not_exist, join, marshal, marshal_indent, nilvec, path_err, rand_fill,
    rand_float,
};
use crate::gotime::{Dur, GoDur, HOUR, MINUTE, SECOND, Time, round_dur};

// Event types in events.jsonl.
pub const EV_MESSAGE: &str = "message";
pub const EV_CLOSE: &str = "close";
pub const EV_CLAIM: &str = "claim";
pub const EV_JOB_STATE: &str = "job_state";
pub const EV_RETRY: &str = "retry";
/// A run's agent has exited; its thread is free again.
pub const EV_RELEASE: &str = "release";
/// No starts for a worker until Until (rate limit).
pub const EV_COOLDOWN: &str = "cooldown";
/// No starts for a worker until it says hello (Reason empty: cleared).
pub const EV_HOLD: &str = "hold";

// Failure classes a worker reports with finish (roadmap peerq-v2, stage B).
/// Bad model, effort or config, access denied: no retries.
pub const CLASS_TERMINAL: &str = "terminal";
/// The worker's login is broken: hold its starts.
pub const CLASS_AUTH: &str = "auth";
/// Shared cooldown, the attempt is refunded.
pub const CLASS_RATE_LIMIT: &str = "rate_limit";
/// Network or server trouble: retry after a backoff.
pub const CLASS_TRANSIENT: &str = "transient";
/// The agent ran out of time.
pub const CLASS_TIMEOUT: &str = "timeout";
/// The agent exited cleanly without replying.
pub const CLASS_NO_REPLY: &str = "no_reply";
/// Resuming the session failed: start a fresh one.
pub const CLASS_RESUME: &str = "resume";

fn is_empty(s: &str) -> bool {
    s.is_empty()
}
fn is_zero_int(n: &i64) -> bool {
    *n == 0
}
fn is_zero_time(t: &Time) -> bool {
    t.is_zero()
}

/// One line of events.jsonl. Field order and omissions follow the Go struct,
/// so both implementations write the same bytes.
#[derive(Serialize, Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Event {
    pub n: i64,
    pub ts: Time,
    #[serde(rename = "type")]
    pub kind_: String,

    // message
    #[serde(skip_serializing_if = "is_empty")]
    pub thread: String,
    #[serde(skip_serializing_if = "is_zero_int")]
    pub seq: i64,
    #[serde(skip_serializing_if = "is_empty")]
    pub from: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub to: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub kind: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub subject: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub body: String,
    #[serde(skip_serializing_if = "is_zero_int")]
    pub in_reply_to: i64,
    #[serde(skip_serializing_if = "is_empty")]
    pub request_id: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub req_hash: String,
    /// For the worker that answers; empty: its default.
    #[serde(skip_serializing_if = "is_empty")]
    pub model: String,
    /// Reasoning effort, likewise.
    #[serde(skip_serializing_if = "is_empty")]
    pub effort: String,
    /// "high" or empty (normal).
    #[serde(skip_serializing_if = "is_empty")]
    pub priority: String,

    // close: thread, from
    // claim / job_state
    #[serde(skip_serializing_if = "is_empty")]
    pub job: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub worker: String,
    #[serde(skip_serializing_if = "is_zero_int")]
    pub attempt: i64,
    #[serde(skip_serializing_if = "is_zero_time")]
    pub lease_until: Time,
    #[serde(skip_serializing_if = "is_empty")]
    pub state: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub reason: String,
    /// claim, job_state, release: one hand-out.
    #[serde(skip_serializing_if = "is_empty")]
    pub run: String,
    /// claim: the worker's CODEX_HOME id; binds the thread.
    #[serde(skip_serializing_if = "is_empty")]
    pub home: String,
    /// job_state: backoff before the next attempt.
    #[serde(skip_serializing_if = "is_zero_time")]
    pub not_before: Time,
    /// job_state: the attempt does not count.
    #[serde(skip_serializing_if = "is_false")]
    pub refund: bool,
    /// cooldown
    #[serde(skip_serializing_if = "is_zero_time")]
    pub until: Time,
    // job_state may carry the worker restriction its outcome causes, so the
    // outcome and the restriction land in one fsynced line.
    #[serde(skip_serializing_if = "is_empty")]
    pub hold: String,
    #[serde(skip_serializing_if = "is_zero_time")]
    pub cooldown_until: Time,
    #[serde(skip_serializing_if = "is_empty")]
    pub cooldown_reason: String,
}

impl Event {
    fn of(kind: &str) -> Event {
        Event { kind_: kind.into(), ..Default::default() }
    }
}

#[derive(Serialize, Deserialize, Default, Clone, Debug, PartialEq, schemars::JsonSchema)]
#[serde(default)]
pub struct Message {
    pub thread: String,
    pub seq: i64,
    pub from: String,
    pub to: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub kind: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub subject: String,
    #[serde(skip_serializing_if = "is_zero_int")]
    pub in_reply_to: i64,
    #[serde(skip_serializing_if = "is_empty")]
    pub model: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub effort: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub priority: String,
    pub created: Time,
    pub body: String,
}

#[derive(Serialize, Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Thread {
    pub id: String,
    pub subject: String,
    pub kind: String,
    pub author: String,
    pub peer: String,
    pub created: Time,
    /// open | answered | closed
    pub status: String,
    #[serde(skip)]
    pub messages: Vec<Message>,
}

impl Thread {
    pub fn message(&self, seq: i64) -> Option<&Message> {
        self.messages.iter().find(|m| m.seq == seq)
    }

    fn has(&self, who: &str) -> bool {
        self.author == who || self.peer == who
    }
}

// Job states.
pub const JOB_PENDING: &str = "pending";
pub const JOB_RUNNING: &str = "running";
pub const JOB_SUCCEEDED: &str = "succeeded";
pub const JOB_FAILED: &str = "failed";

/// A Job exists for every message addressed to a participant that has a
/// worker. It is done when that participant replies to the message.
#[derive(Serialize, Deserialize, Default, Clone, Debug, PartialEq)]
#[serde(default)]
pub struct Job {
    /// <thread>#<seq>
    pub id: String,
    pub thread: String,
    pub seq: i64,
    pub worker: String,
    /// Asked for by the sender; empty: worker default.
    #[serde(skip_serializing_if = "is_empty")]
    pub model: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub effort: String,
    /// "high" or empty (normal).
    #[serde(skip_serializing_if = "is_empty")]
    pub priority: String,
    pub state: String,
    pub attempt: i64,
    /// The hand-out whose agent may still be running, even after its reply
    /// settled the job. Its thread gets no new hand-out until the worker
    /// releases the run or lease_until passes.
    #[serde(skip_serializing_if = "is_empty")]
    pub run: String,
    /// Of the latest run; the thread is bound to it.
    #[serde(skip_serializing_if = "is_empty")]
    pub home: String,
    #[serde(skip_serializing_if = "is_zero_time")]
    pub started: Time,
    #[serde(skip_serializing_if = "is_zero_time")]
    pub lease_until: Time,
    #[serde(skip_serializing_if = "is_zero_time")]
    pub not_before: Time,
    #[serde(skip_serializing_if = "is_empty")]
    pub reason: String,
    pub enqueued: Time,
    pub updated: Time,
}

/// A normal job that has waited this long ranks with high ones, so a stream
/// of high jobs cannot starve it. No pre-emption: a high job waits for a free
/// slot like any other.
pub const PRIORITY_AGING: Dur = 15 * MINUTE;

impl Job {
    fn rank(&self, now: Time) -> i32 {
        if self.priority == "high" || now.sub(self.enqueued) >= PRIORITY_AGING { 0 } else { 1 }
    }

    /// Whether the job's run may still be executing. A running job without a
    /// run id is a v1 claim: its lease still protects it.
    fn active(&self, now: Time) -> bool {
        (!self.run.is_empty() || self.state == JOB_RUNNING) && now.before(self.lease_until)
    }
}

#[derive(Clone, Default, Debug)]
struct Cooldown {
    until: Time,
    reason: String,
}

#[derive(Clone, Debug)]
pub struct Limits {
    pub max_messages_per_thread: i64,
    pub max_new_threads_per_day: i64,
    pub max_body_bytes: i64,
    pub max_attempts: i64,
    pub lease: Dur,
    pub day_zone: String,
    /// Hand-outs per worker in any 60 minutes, retries included (proposed by
    /// Ginarr, not an OpenAI quota). 0 turns the window off.
    pub max_starts_per_hour: i64,
}

/// Proposed by Ginarr.
impl Default for Limits {
    fn default() -> Self {
        Limits {
            max_messages_per_thread: 6, // three rounds of ask/reply
            max_new_threads_per_day: 20,
            max_body_bytes: 64 << 10,
            max_attempts: 3,
            lease: 25 * MINUTE,
            day_zone: "Europe/Berlin".into(),
            max_starts_per_hour: 30,
        }
    }
}

#[derive(Clone, Debug)]
struct IdemVal {
    hash: String,
    thread: String,
    seq: i64,
}

/// What kind of refusal: the HTTP status follows from it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ErrKind {
    NotFound,
    Forbidden,
    Limit,
    Conflict,
    Invalid,
    Io,
}

/// A store error. Its text starts like the Go sentinel it wraps
/// ("not found: thread \"x\"").
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct StoreError {
    pub kind: ErrKind,
    pub msg: String,
}

impl fmt::Display for StoreError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.msg)
    }
}

impl std::error::Error for StoreError {}

fn err(kind: ErrKind, detail: impl fmt::Display) -> StoreError {
    let prefix = match kind {
        ErrKind::NotFound => "not found",
        ErrKind::Forbidden => "forbidden",
        ErrKind::Limit => "limit reached",
        ErrKind::Conflict => "conflict",
        ErrKind::Invalid => "invalid request",
        ErrKind::Io => return StoreError { kind, msg: detail.to_string() },
    };
    StoreError { kind, msg: format!("{prefix}: {detail}") }
}

pub fn sentinel(kind: ErrKind) -> StoreError {
    let msg = match kind {
        ErrKind::NotFound => "not found",
        ErrKind::Forbidden => "forbidden",
        ErrKind::Limit => "limit reached",
        ErrKind::Conflict => "conflict",
        ErrKind::Invalid => "invalid request",
        ErrKind::Io => "i/o error",
    };
    StoreError { kind, msg: msg.into() }
}

fn io_err(e: String) -> StoreError {
    StoreError { kind: ErrKind::Io, msg: e }
}

pub type Clock = Arc<dyn Fn() -> Time + Send + Sync>;

pub struct Inner {
    dir: String,
    workers: HashSet<String>,
    pub limits: Limits,
    zone: TimeZone,
    now: Clock,
    lock: Option<File>, // flock held for the Store's lifetime: one writer per data dir
    log: Option<File>,
    log_path: String,
    size: u64, // bytes of events.jsonl that end in a complete line
    n: i64,
    pub threads: HashMap<String, Thread>,
    pub jobs: HashMap<String, Job>,
    idem: HashMap<(String, String), IdemVal>,
    starts: HashMap<String, Vec<Time>>, // claim times per worker, last hour, oldest first
    cool: HashMap<String, Cooldown>,
    hold: HashMap<String, String>, // hold_key(worker, home) -> why that home's starts are held
    /// thread -> the home whose Codex sessions hold it (stage C′). An entry
    /// with "" is a thread claimed before homes existed.
    bound: HashMap<String, String>,
    info: HashMap<String, WorkerInfo>, // from hello, not journalled
    changed: watch::Sender<u64>,       // bumped on every event
}

pub struct Store {
    inner: Mutex<Inner>,
}

pub fn job_id(thread: &str, seq: i64) -> String {
    format!("{thread}#{seq}")
}

/// hold_key names one home of a worker; auth holds are per home, since each
/// home has its own login.
fn hold_key(worker: &str, home: &str) -> String {
    if home.is_empty() { worker.to_string() } else { format!("{worker}/{home}") }
}

fn held_by(k: &str, worker: &str) -> bool {
    k == worker || k.strip_prefix(worker).is_some_and(|r| r.starts_with('/'))
}

/// lock_file takes an exclusive, non-blocking flock on path.
pub fn lock_file(path: &str) -> Result<File, String> {
    let d = gofmt::dir(path);
    let f = OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .truncate(false)
        .mode(0o600)
        .open(path)
        .map_err(|e| path_err("open", path, &e))?;
    // SAFETY: flock on a descriptor we own.
    if unsafe { libc::flock(f.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } != 0 {
        let e = std::io::Error::last_os_error();
        if e.raw_os_error() == Some(libc::EWOULDBLOCK) {
            return Err(format!("{d} is in use by another peerq process"));
        }
        return Err(format!("lock {d}: {}", gofmt::errno_text(&e)));
    }
    Ok(f)
}

/// lock_dir takes an exclusive, non-blocking flock on <dir>/lock, so a second
/// server on the same data dir fails instead of writing a diverging history.
pub fn lock_dir(dir: &str) -> Result<File, String> {
    lock_file(&join(&[dir, "lock"]))
}

pub fn mkdir_all(dir: &str) -> Result<(), String> {
    std::fs::DirBuilder::new().recursive(true).mode(0o700).create(dir).map_err(|e| path_err("mkdir", dir, &e))
}

/// The input of Ask.
#[derive(Default, Clone, Debug)]
pub struct AskIn {
    pub from: String,
    pub to: String,
    pub kind: String,
    pub subject: String,
    pub body: String,
    pub request_id: String,
    /// Optional, for the answering worker.
    pub model: String,
    pub effort: String,
    pub priority: String,
}

#[derive(Default, Clone, Debug)]
pub struct ReplyIn {
    pub from: String,
    pub thread: String,
    pub body: String,
    pub request_id: String,
    pub model: String,
    pub effort: String,
    pub priority: String,
    pub in_reply_to: i64,
}

#[derive(Serialize, Deserialize, Default, Clone, Debug, schemars::JsonSchema)]
#[serde(default)]
pub struct ThreadView {
    pub id: String,
    pub subject: String,
    pub kind: String,
    pub author: String,
    pub peer: String,
    pub created: Time,
    pub status: String,
    #[serde(with = "nilvec")]
    #[schemars(with = "Option<Vec<Message>>")]
    pub messages: Vec<Message>,
    #[serde(skip_serializing_if = "is_false")]
    pub more: bool,
}

#[derive(Serialize, Deserialize, Default, Clone, Debug, schemars::JsonSchema)]
#[serde(default)]
pub struct InboxItem {
    pub thread: String,
    pub subject: String,
    pub kind: String,
    pub from: String,
    pub seq: i64,
    pub created: Time,
}

/// Who claims: the worker, the CODEX_HOME id of the slot asking (empty for a
/// worker without homes), and whether it is the primary home, which inherits
/// threads claimed before homes existed.
#[derive(Default, Clone, Debug)]
pub struct ClaimIn {
    pub worker: String,
    pub home: String,
    pub primary: bool,
    /// The home is leaving the pool: only its own threads, no new ones.
    pub drain: bool,
}

/// The worker's report after its agent exited.
#[derive(Default, Clone, Debug)]
pub struct FinishIn {
    pub worker: String,
    pub job: String,
    pub run: String,
    pub class: String,
    pub reason: String,
    /// rate_limit: the wait the error named, if any.
    pub retry_after: Dur,
}

/// What a worker says about itself at start, for status only.
#[derive(Serialize, Deserialize, Default, Clone, Debug, PartialEq)]
#[serde(default)]
pub struct WorkerInfo {
    /// Single-home worker.
    #[serde(skip_serializing_if = "is_empty")]
    pub home: String,
    /// Pool: CODEX_HOME ids, the primary first.
    #[serde(skip_serializing_if = "Vec::is_empty", deserialize_with = "gofmt::nullable")]
    pub homes: Vec<String>,
    #[serde(skip_serializing_if = "is_empty")]
    pub model: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub effort: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub version: String,
}

#[derive(Serialize, Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct RunView {
    pub job: String,
    pub run: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub home: String,
    /// A succeeded job can still be finishing its turn.
    pub state: String,
    pub attempt: i64,
    #[serde(skip_serializing_if = "is_empty")]
    pub model: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub effort: String,
    pub started: Time,
    pub elapsed: String,
    pub lease_until: Time,
}

/// WorkerInfo's fields come first, as in the Go struct that embeds it.
#[derive(Serialize, Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct WorkerView {
    #[serde(skip_serializing_if = "is_empty")]
    pub home: String,
    #[serde(skip_serializing_if = "Vec::is_empty", deserialize_with = "gofmt::nullable")]
    pub homes: Vec<String>,
    #[serde(skip_serializing_if = "is_empty")]
    pub model: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub effort: String,
    #[serde(skip_serializing_if = "is_empty")]
    pub version: String,
    pub starts_last_hour: i64,
    #[serde(skip_serializing_if = "is_zero_int")]
    pub start_limit: i64,
    /// Home (or the worker) -> why.
    #[serde(skip_serializing_if = "BTreeMap::is_empty", deserialize_with = "gofmt::nullable")]
    pub holds: BTreeMap<String, String>,
    #[serde(skip_serializing_if = "is_zero_time")]
    pub cooldown_until: Time,
    #[serde(skip_serializing_if = "is_empty")]
    pub cooldown_reason: String,
}

#[derive(Serialize, Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Status {
    #[serde(deserialize_with = "gofmt::nullable")]
    pub threads: BTreeMap<String, i64>,
    #[serde(deserialize_with = "gofmt::nullable")]
    pub jobs: BTreeMap<String, i64>,
    #[serde(skip_serializing_if = "Vec::is_empty", deserialize_with = "gofmt::nullable")]
    pub runs: Vec<RunView>,
    /// Pending: reason, not_before, bound home.
    #[serde(skip_serializing_if = "Vec::is_empty", deserialize_with = "gofmt::nullable")]
    pub waiting: Vec<Job>,
    #[serde(skip_serializing_if = "BTreeMap::is_empty", deserialize_with = "gofmt::nullable")]
    pub workers: BTreeMap<String, WorkerView>,
    #[serde(skip_serializing_if = "Vec::is_empty", deserialize_with = "gofmt::nullable")]
    pub failed: Vec<Job>,
    pub events: i64,
}

fn hash_req(parts: &[&str]) -> String {
    let mut h = Sha256::new();
    for p in parts {
        h.update(p.as_bytes());
        h.update([0u8]);
    }
    hex(&h.finalize())[..16].to_string()
}

fn slugify(subject: &str) -> String {
    let lower = subject.to_lowercase();
    let mut slug = String::new();
    let mut in_run = false;
    for c in lower.chars() {
        if c.is_ascii_lowercase() || c.is_ascii_digit() {
            slug.push(c);
            in_run = false;
        } else if !in_run {
            slug.push('-');
            in_run = true;
        }
    }
    let mut slug = slug.trim_matches('-').to_string();
    if slug.len() > 40 {
        slug.truncate(40);
        slug = slug.trim_end_matches('-').to_string();
    }
    if slug.is_empty() {
        slug = "thread".into();
    }
    slug
}

fn new_thread_id(now: Time, zone: &TimeZone, subject: &str) -> String {
    let (y, m, d) = now.date_in(zone);
    let mut r = [0u8; 4];
    rand_fill(&mut r);
    format!("{y:04}-{m:02}-{d:02}-{}-{}", slugify(subject), hex(&r))
}

/// model_ok bounds what reaches Codex's -c model="..." / model_reasoning_effort="...":
/// a name, never a quote or a TOML fragment. Codex itself rejects unknown values.
/// Same set as the Go regexp ^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$.
pub fn model_ok(s: &str) -> bool {
    let b = s.as_bytes();
    !b.is_empty()
        && b.len() <= 64
        && b[0].is_ascii_alphanumeric()
        && b[1..].iter().all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'_' | b':' | b'-'))
}

/// check_priority normalises a priority: "normal" is stored as empty.
fn check_priority(p: &mut String) -> Result<(), StoreError> {
    match p.as_str() {
        "" | "normal" => p.clear(),
        "high" => {}
        _ => return Err(err(ErrKind::Invalid, "priority must be high or normal")),
    }
    Ok(())
}

/// req_parts adds the priority to a request hash only when set, so request
/// ids sent before priorities existed keep their hash.
fn req_hash(prio: &str, parts: &[&str]) -> String {
    let p = format!("priority={prio}");
    let mut v: Vec<&str> = parts.to_vec();
    if !prio.is_empty() {
        v.push(&p);
    }
    hash_req(&v)
}

fn check_model(model: &str, effort: &str) -> Result<(), StoreError> {
    if !model.is_empty() && !model_ok(model) {
        return Err(err(ErrKind::Invalid, format!("bad model name {}", go_quote(model))));
    }
    if !effort.is_empty() && !model_ok(effort) {
        return Err(err(ErrKind::Invalid, format!("bad effort {}", go_quote(effort))));
    }
    Ok(())
}

/// research: an errand (web, facts, reading the vault).
const KINDS: [&str; 5] = ["review", "bug", "idea", "question", "research"];

fn new_run_id() -> String {
    let mut r = [0u8; 8];
    rand_fill(&mut r);
    format!("r-{}", hex(&r))
}

/// Used when the agent's error names no wait.
pub const RATE_LIMIT_COOLDOWN: Dur = 10 * MINUTE;

/// Backoff before attempt+1 after a transient failure: 30 s doubling, at most
/// 10 minutes, with ±25 % jitter.
pub fn backoff(attempt: i64) -> Dur {
    let shift = (attempt - 1).max(0);
    let d = if shift >= 5 { 10 * MINUTE } else { ((30 * SECOND) << shift).min(10 * MINUTE) };
    (d as f64 * (0.75 + 0.5 * rand_float())) as Dur
}

/// writeAtomic: a temp file in the same directory, fsynced, then renamed.
pub fn write_atomic(path: &str, data: &[u8], mode: u32) -> Result<(), String> {
    let d = gofmt::dir(path);
    mkdir_all(&d)?;
    let mut f = None;
    let mut tmp = String::new();
    for _ in 0..10000 {
        // os.CreateTemp draws from a non-crypto source; keep crypto/rand's
        // stream (which tests replace) for ids.
        tmp = join(&[&d, &format!(".tmp-{}", (rand_float() * 4_294_967_296.0) as u64)]);
        match OpenOptions::new().write(true).create_new(true).mode(0o600).open(&tmp) {
            Ok(file) => {
                f = Some(file);
                break;
            }
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(e) => return Err(path_err("open", &tmp, &e)),
        }
    }
    let Some(mut f) = f else { return Err(format!("createtemp {d}: too many tries")) };
    let res = (|| {
        f.write_all(data).map_err(|e| path_err("write", &tmp, &e))?;
        f.set_permissions(std::fs::Permissions::from_mode(mode)).map_err(|e| path_err("chmod", &tmp, &e))?;
        f.sync_all().map_err(|e| path_err("sync", &tmp, &e))?;
        drop(f);
        std::fs::rename(&tmp, path).map_err(|e| format!("rename {tmp} {path}: {}", gofmt::errno_text(&e)))
    })();
    let _ = std::fs::remove_file(&tmp);
    res
}

impl Store {
    pub fn open(dir: &str, workers: &[String], limits: Limits) -> Result<Store, String> {
        let zone =
            TimeZone::get(&limits.day_zone).map_err(|_| format!("day zone: unknown time zone {}", limits.day_zone))?;
        mkdir_all(dir)?;
        let lock = lock_dir(dir)?;
        let log_path = join(&[dir, "events.jsonl"]);
        let mut inner = Inner {
            dir: dir.to_string(),
            workers: workers.iter().cloned().collect(),
            limits,
            zone,
            now: Arc::new(Time::now),
            lock: Some(lock),
            log: None,
            log_path: log_path.clone(),
            size: 0,
            n: 0,
            threads: HashMap::new(),
            jobs: HashMap::new(),
            idem: HashMap::new(),
            starts: HashMap::new(),
            cool: HashMap::new(),
            hold: HashMap::new(),
            bound: HashMap::new(),
            info: HashMap::new(),
            changed: watch::Sender::new(0),
        };
        inner.replay(&log_path)?;
        let f = OpenOptions::new()
            .append(true)
            .create(true)
            .mode(0o600)
            .open(&log_path)
            .map_err(|e| path_err("open", &log_path, &e))?;
        inner.log = Some(f);
        inner.render_all()?;
        Ok(Store { inner: Mutex::new(inner) })
    }

    pub fn lock(&self) -> MutexGuard<'_, Inner> {
        self.inner.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Release the log and the flock.
    pub fn close(&self) {
        let mut g = self.lock();
        g.log = None;
        g.lock = None;
    }

    /// Replace the clock (tests).
    pub fn set_clock(&self, now: impl Fn() -> Time + Send + Sync + 'static) {
        self.lock().now = Arc::new(now);
    }

    /// Ask opens a thread. A repeated request_id with the same content returns
    /// the original result; with different content it is a conflict.
    pub fn ask(&self, mut a: AskIn, participants: &HashSet<String>) -> Result<Message, StoreError> {
        if !participants.contains(&a.to) || a.to == a.from {
            return Err(err(ErrKind::Invalid, format!("unknown recipient {}", go_quote(&a.to))));
        }
        if a.kind.is_empty() {
            a.kind = "question".into();
        }
        if !KINDS.contains(&a.kind.as_str()) {
            return Err(err(ErrKind::Invalid, "kind must be review, bug, idea, question or research"));
        }
        if a.subject.trim().is_empty() || a.body.trim().is_empty() {
            return Err(err(ErrKind::Invalid, "subject and body are required"));
        }
        let mut g = self.lock();
        if a.body.len() as i64 > g.limits.max_body_bytes {
            return Err(err(ErrKind::Limit, format!("body over {} bytes", g.limits.max_body_bytes)));
        }
        check_model(&a.model, &a.effort)?;
        check_priority(&mut a.priority)?;
        let h = req_hash(&a.priority, &["ask", &a.to, &a.kind, &a.subject, &a.body, &a.model, &a.effort]);
        if let Some(r) = g.idempotent(&a.from, &a.request_id, &h) {
            return r;
        }
        let n = g.threads_today(&a.from);
        if n >= g.limits.max_new_threads_per_day {
            return Err(err(ErrKind::Limit, format!("{n} new threads today")));
        }
        let now = (g.now)();
        // The random suffix makes a clash unlikely; the check makes it impossible.
        // A clash would file a new question under an old thread.
        let mut id = new_thread_id(now, &g.zone, &a.subject);
        let mut tries = 0;
        while g.threads.contains_key(&id) {
            if tries == 8 {
                return Err(err(ErrKind::Conflict, format!("no free thread id for {}", go_quote(&a.subject))));
            }
            id = new_thread_id(now, &g.zone, &a.subject);
            tries += 1;
        }
        let mut e = Event {
            kind_: EV_MESSAGE.into(),
            ts: now,
            thread: id.clone(),
            seq: 1,
            from: a.from,
            to: a.to,
            kind: a.kind,
            subject: a.subject,
            body: a.body,
            request_id: a.request_id,
            req_hash: h,
            model: a.model,
            effort: a.effort,
            priority: a.priority,
            ..Default::default()
        };
        g.append(&mut e)?;
        Ok(g.threads[&id].messages[0].clone())
    }

    pub fn reply(&self, mut r: ReplyIn) -> Result<Message, StoreError> {
        if r.body.trim().is_empty() {
            return Err(err(ErrKind::Invalid, "body is required"));
        }
        let mut g = self.lock();
        if r.body.len() as i64 > g.limits.max_body_bytes {
            return Err(err(ErrKind::Limit, format!("body over {} bytes", g.limits.max_body_bytes)));
        }
        check_model(&r.model, &r.effort)?;
        check_priority(&mut r.priority)?;
        let irt = r.in_reply_to.to_string();
        let h = req_hash(&r.priority, &["reply", &r.thread, &irt, &r.body, &r.model, &r.effort]);
        if let Some(res) = g.idempotent(&r.from, &r.request_id, &h) {
            return res;
        }
        let t = g.thread_for(&r.thread, &r.from)?;
        if t.status == "closed" {
            return Err(err(ErrKind::Conflict, "thread is closed"));
        }
        if t.messages.len() as i64 >= g.limits.max_messages_per_thread {
            return Err(err(
                ErrKind::Limit,
                format!("{} messages in thread; the owner decides whether to go on", t.messages.len()),
            ));
        }
        let last_seq = t.messages[t.messages.len() - 1].seq;
        if r.in_reply_to == 0 {
            r.in_reply_to = last_seq;
        }
        match t.message(r.in_reply_to) {
            Some(target) if target.to == r.from => {}
            _ => return Err(err(ErrKind::Invalid, "in_reply_to must be a message addressed to you")),
        }
        if let Some(m) = t.messages.iter().find(|m| m.from == r.from && m.in_reply_to == r.in_reply_to) {
            return Err(err(ErrKind::Conflict, format!("message {} already answered in seq {}", r.in_reply_to, m.seq)));
        }
        let to = if r.from == t.author { t.peer.clone() } else { t.author.clone() };
        let (tid, tkind) = (t.id.clone(), t.kind.clone());
        let mut e = Event {
            kind_: EV_MESSAGE.into(),
            thread: tid.clone(),
            seq: last_seq + 1,
            from: r.from,
            to,
            kind: tkind,
            in_reply_to: r.in_reply_to,
            body: r.body,
            request_id: r.request_id,
            req_hash: h,
            model: r.model,
            effort: r.effort,
            priority: r.priority,
            ..Default::default()
        };
        g.append(&mut e)?;
        Ok(g.threads[&tid].messages.last().cloned().unwrap_or_default())
    }

    pub fn close_thread(&self, id: &str, who: &str) -> Result<(), StoreError> {
        let mut g = self.lock();
        let t = g.thread_for(id, who)?;
        if t.author != who {
            return Err(err(ErrKind::Forbidden, "only the author closes a thread"));
        }
        if t.status == "closed" {
            return Ok(());
        }
        let mut e = Event { thread: id.into(), from: who.into(), ..Event::of(EV_CLOSE) };
        g.append(&mut e)
    }

    /// Read returns messages with seq > after, at most limit of them. No side effects.
    pub fn read(&self, id: &str, who: &str, after: i64, limit: i64) -> Result<ThreadView, StoreError> {
        let g = self.lock();
        let t = g.thread_for(id, who)?;
        let mut v = ThreadView {
            id: t.id.clone(),
            subject: t.subject.clone(),
            kind: t.kind.clone(),
            author: t.author.clone(),
            peer: t.peer.clone(),
            created: t.created,
            status: t.status.clone(),
            messages: Vec::new(),
            more: false,
        };
        for m in &t.messages {
            if m.seq <= after {
                continue;
            }
            if limit > 0 && v.messages.len() as i64 == limit {
                v.more = true;
                break;
            }
            v.messages.push(m.clone());
        }
        Ok(v)
    }

    /// Inbox lists open threads whose last message is addressed to who.
    pub fn inbox(&self, who: &str) -> Vec<InboxItem> {
        let g = self.lock();
        let mut out: Vec<InboxItem> = Vec::new();
        for t in g.threads.values() {
            let Some(last) = t.messages.last() else { continue };
            if t.status != "closed" && last.to == who {
                out.push(InboxItem {
                    thread: t.id.clone(),
                    subject: t.subject.clone(),
                    kind: t.kind.clone(),
                    from: last.from.clone(),
                    seq: last.seq,
                    created: last.created,
                });
            }
        }
        out.sort_by_key(|a| a.created);
        out
    }

    /// Run f with the store on tokio's blocking pool. Every change appends
    /// to the journal and fsyncs under the store's lock, so neither the call
    /// nor a wait for that lock may run on the runtime's own threads: a
    /// stalled disk would stop every timer and signal with it. The lock still
    /// serializes the journal, and the caller hears the result only after the
    /// fsync. Once started, f runs to the end even if the caller gives up.
    pub async fn blocking<T, F>(self: &Arc<Self>, f: F) -> T
    where
        F: FnOnce(&Store) -> T + Send + 'static,
        T: Send + 'static,
    {
        let s = self.clone();
        match tokio::task::spawn_blocking(move || f(&s)).await {
            Ok(v) => v,
            Err(e) => std::panic::resume_unwind(e.into_panic()),
        }
    }

    /// WaitFor blocks until thread has a message with seq > after that is not
    /// from who, or until deadline (Ok(None)). The check runs before
    /// subscribing, so a reply that landed earlier is found at once.
    pub async fn wait_for(
        self: &Arc<Self>,
        id: &str,
        who: &str,
        after: i64,
        deadline: Instant,
    ) -> Result<Option<Message>, StoreError> {
        enum Step {
            Found(Box<Message>),
            Wait(watch::Receiver<u64>),
        }
        loop {
            let (id2, who2) = (id.to_string(), who.to_string());
            let step = self
                .blocking(move |s| {
                    let g = s.lock();
                    let t = g.thread_for(&id2, &who2)?;
                    if let Some(m) = t.messages.iter().find(|m| m.seq > after && m.from != who2) {
                        return Ok(Step::Found(Box::new(m.clone())));
                    }
                    if t.status == "closed" {
                        return Err(err(ErrKind::Conflict, "thread is closed"));
                    }
                    Ok(Step::Wait(g.changed.subscribe()))
                })
                .await?;
            let mut rx = match step {
                Step::Found(m) => return Ok(Some(*m)),
                Step::Wait(rx) => rx,
            };
            tokio::select! {
                _ = rx.changed() => {}
                _ = tokio::time::sleep_until(deadline.into()) => return Ok(None),
            }
        }
    }

    /// Claim hands the oldest runnable job of worker to the caller under a
    /// lease. Expired leases become runnable again; attempts past the limit
    /// fail. It waits until there is one or deadline passes (Ok(None)). The
    /// deadline is looked at only between attempts, never during one, so a
    /// claim written to the journal is always handed out (Go's done channel).
    pub async fn claim(self: &Arc<Self>, c: &ClaimIn, deadline: Instant) -> Result<Option<Job>, StoreError> {
        loop {
            let c2 = c.clone();
            let (j, wake, mut rx) = self
                .blocking(move |s| {
                    let mut g = s.lock();
                    let (j, wake) = g.next_job(&c2)?;
                    Ok::<_, StoreError>((j, wake, g.changed.subscribe()))
                })
                .await?;
            if j.is_some() {
                return Ok(j);
            }
            // a lease, backoff, cooldown or the start window ran out
            let d = wake.until().clamp(SECOND, MINUTE);
            let until = (Instant::now() + Duration::from_nanos(d as u64)).min(deadline);
            tokio::select! {
                _ = rx.changed() => {}
                _ = tokio::time::sleep_until(until.into()) => {}
            }
            if Instant::now() >= deadline {
                return Ok(None);
            }
        }
    }

    /// One claim attempt without waiting, like Go's Claim with a closed done.
    pub fn try_claim(&self, c: &ClaimIn) -> Result<Option<Job>, StoreError> {
        let mut g = self.lock();
        Ok(g.next_job(c)?.0)
    }

    /// Finish records how a run ended and releases it; the worker sends it
    /// after the agent's process has exited, also when the reply already
    /// settled the job. A report for any run but the job's current one is
    /// ignored, so a late finish never touches a newer hand-out.
    pub fn finish(&self, f: &FinishIn) -> Result<Job, StoreError> {
        let mut g = self.lock();
        let j = match g.jobs.get(&f.job) {
            Some(j) if j.worker == f.worker => j.clone(),
            _ => return Err(err(ErrKind::NotFound, format!("job {}", go_quote(&f.job)))),
        };
        if f.run.is_empty() || j.run != f.run {
            return Ok(j);
        }
        if j.state != JOB_RUNNING {
            // answered, or failed by close: only the run is left
            let mut e = Event { job: j.id.clone(), run: f.run.clone(), ..Event::of(EV_RELEASE) };
            g.append(&mut e)?;
            return Ok(g.jobs[&f.job].clone());
        }
        let now = (g.now)();
        let mut e = Event {
            job: j.id.clone(),
            run: f.run.clone(),
            state: JOB_PENDING.into(),
            reason: format!("{}: {}", f.class, f.reason).trim().to_string(),
            ..Event::of(EV_JOB_STATE)
        };
        match f.class.as_str() {
            CLASS_TERMINAL => e.state = JOB_FAILED.into(),
            CLASS_AUTH => {
                e.refund = true;
                e.hold = format!("auth_required: {}", f.reason);
            }
            CLASS_RATE_LIMIT => {
                e.refund = true;
                e.cooldown_reason = f.reason.clone();
                let mut wait = RATE_LIMIT_COOLDOWN;
                if f.retry_after > 0 {
                    wait = f.retry_after.clamp(MINUTE, 7 * 24 * HOUR);
                }
                e.cooldown_until = now.add(wait);
            }
            _ => {
                // transient, timeout, no_reply, resume
                if j.attempt >= g.limits.max_attempts {
                    e.state = JOB_FAILED.into();
                } else {
                    e.not_before = now.add(backoff(j.attempt));
                }
            }
        }
        g.append(&mut e)?;
        Ok(g.jobs[&f.job].clone())
    }

    /// SetInfo records what a worker says about itself; every claim carries
    /// it, so a server restart loses it only until the next long poll.
    pub fn set_info(&self, worker: &str, info: WorkerInfo) {
        self.lock().info.insert(worker.into(), info);
    }

    /// Hello is a worker's start: it clears an auth hold, since the owner
    /// restarts the worker after logging in again.
    pub fn hello(&self, worker: &str, info: WorkerInfo) -> Result<(), StoreError> {
        let mut g = self.lock();
        g.info.insert(worker.into(), info);
        if !g.hold.keys().any(|k| held_by(k, worker)) {
            return Ok(());
        }
        let mut e = Event { worker: worker.into(), ..Event::of(EV_HOLD) };
        g.append(&mut e)
    }

    /// Retry puts a failed job back in the queue with a fresh attempt budget.
    /// Owner-triggered, from the CLI.
    pub fn retry(&self, id: &str) -> Result<(), StoreError> {
        let mut g = self.lock();
        let Some(j) = g.jobs.get(id) else {
            return Err(err(ErrKind::NotFound, format!("job {}", go_quote(id))));
        };
        if j.state != JOB_FAILED {
            return Err(err(ErrKind::Conflict, format!("job is {}", j.state)));
        }
        if g.threads.get(&j.thread).is_some_and(|t| t.status == "closed") {
            return Err(err(ErrKind::Conflict, format!("thread {} is closed, a reply could not be posted", j.thread)));
        }
        let mut e = Event { job: id.into(), ..Event::of(EV_RETRY) };
        g.append(&mut e)
    }

    pub fn job(&self, id: &str) -> Option<Job> {
        self.lock().jobs.get(id).cloned()
    }

    pub fn status(&self) -> Status {
        let g = self.lock();
        let now = (g.now)();
        let mut st = Status { events: g.n, ..Default::default() };
        for t in g.threads.values() {
            *st.threads.entry(t.status.clone()).or_default() += 1;
        }
        for j in g.jobs.values() {
            *st.jobs.entry(j.state.clone()).or_default() += 1;
            let mut cp = j.clone();
            if let Some(b) = g.bound.get(&j.thread).filter(|b| !b.is_empty()) {
                cp.home = b.clone();
            }
            if j.state == JOB_FAILED {
                st.failed.push(cp);
            } else if j.state == JOB_PENDING {
                // with its home, so a busy or missing home shows
                st.waiting.push(cp);
            }
            if j.active(now) {
                let info = g.info.get(&j.worker).cloned().unwrap_or_default();
                st.runs.push(RunView {
                    job: j.id.clone(),
                    run: j.run.clone(),
                    home: or(&j.home, &info.home),
                    state: j.state.clone(),
                    attempt: j.attempt,
                    model: or(&j.model, &info.model),
                    effort: or(&j.effort, &info.effort),
                    started: j.started,
                    elapsed: GoDur(round_dur(now.sub(j.started), SECOND)).to_string(),
                    lease_until: j.lease_until,
                });
            }
        }
        for w in &g.workers {
            let info = g.info.get(w).cloned().unwrap_or_default();
            let mut v = WorkerView {
                home: info.home,
                homes: info.homes,
                model: info.model,
                effort: info.effort,
                version: info.version,
                start_limit: g.limits.max_starts_per_hour,
                ..Default::default()
            };
            for (k, why) in &g.hold {
                if held_by(k, w) {
                    let rest = &k[w.len()..];
                    let rest = rest.strip_prefix('/').unwrap_or(rest);
                    let key = if rest.is_empty() { "all" } else { rest };
                    v.holds.insert(key.into(), why.clone());
                }
            }
            if let Some(starts) = g.starts.get(w) {
                v.starts_last_hour = starts.iter().filter(|t| now.before(t.add(HOUR))).count() as i64;
            }
            if let Some(c) = g.cool.get(w)
                && now.before(c.until)
            {
                v.cooldown_until = c.until;
                v.cooldown_reason = c.reason.clone();
            }
            st.workers.insert(w.clone(), v);
        }
        st.failed.sort_by_key(|a| a.updated);
        st.waiting.sort_by_key(|a| a.enqueued);
        st.runs.sort_by_key(|a| a.started);
        st
    }
}

/// cmp.Or for two strings.
fn or(a: &str, b: &str) -> String {
    if a.is_empty() { b.to_string() } else { a.to_string() }
}

impl Inner {
    /// replay folds events.jsonl into memory. An event is acknowledged only
    /// after its line, newline included, is fsynced, so bytes after the last
    /// newline are a torn write that was never acknowledged: they are cut off
    /// before anything is applied, even when they happen to parse as JSON.
    /// Otherwise the next append would glue a new event onto them. Any
    /// complete line that does not parse is real damage and stops the server.
    fn replay(&mut self, path: &str) -> Result<(), String> {
        let b = match std::fs::read(path) {
            Ok(b) => b,
            Err(e) if is_not_exist(&e) => return Ok(()),
            Err(e) => return Err(path_err("open", path, &e)),
        };
        let keep = b.iter().rposition(|&c| c == b'\n').map(|i| i + 1).unwrap_or(0);
        if keep < b.len() {
            err_out(&format!("peerq: dropping {} unterminated bytes at the end of {path}\n", b.len() - keep));
            let f = OpenOptions::new().write(true).open(path).map_err(|e| path_err("open", path, &e))?;
            f.set_len(keep as u64).map_err(|e| path_err("truncate", path, &e))?;
        }
        self.size = keep as u64;
        if keep == 0 {
            return Ok(());
        }
        for (i, line) in b[..keep - 1].split(|&c| c == b'\n').enumerate() {
            if line.len() >= 16 << 20 {
                return Err("bufio.Scanner: token too long".into());
            }
            let line = line.strip_suffix(b"\r").unwrap_or(line);
            let e: Event = serde_json::from_slice(line).map_err(|e| format!("{path} line {}: {e}", i + 1))?;
            self.apply(&e);
        }
        Ok(())
    }

    /// apply folds one event into memory. It never fails: validation happens
    /// before an event is written.
    fn apply(&mut self, e: &Event) {
        self.n = self.n.max(e.n);
        match e.kind_.as_str() {
            EV_MESSAGE => {
                let t = self.threads.entry(e.thread.clone()).or_insert_with(|| Thread {
                    id: e.thread.clone(),
                    subject: e.subject.clone(),
                    kind: e.kind.clone(),
                    author: e.from.clone(),
                    peer: e.to.clone(),
                    created: e.ts,
                    status: "open".into(),
                    messages: Vec::new(),
                });
                t.messages.push(Message {
                    thread: e.thread.clone(),
                    seq: e.seq,
                    from: e.from.clone(),
                    to: e.to.clone(),
                    kind: e.kind.clone(),
                    subject: e.subject.clone(),
                    in_reply_to: e.in_reply_to,
                    model: e.model.clone(),
                    effort: e.effort.clone(),
                    priority: e.priority.clone(),
                    created: e.ts,
                    body: e.body.clone(),
                });
                if e.from != t.author {
                    t.status = "answered".into();
                } else if t.status != "closed" {
                    t.status = "open".into();
                }
                if !e.request_id.is_empty() {
                    self.idem.insert(
                        (e.from.clone(), e.request_id.clone()),
                        IdemVal { hash: e.req_hash.clone(), thread: e.thread.clone(), seq: e.seq },
                    );
                }
                if self.workers.contains(&e.to) {
                    let id = job_id(&e.thread, e.seq);
                    self.jobs.insert(
                        id.clone(),
                        Job {
                            id,
                            thread: e.thread.clone(),
                            seq: e.seq,
                            worker: e.to.clone(),
                            model: e.model.clone(),
                            effort: e.effort.clone(),
                            priority: e.priority.clone(),
                            state: JOB_PENDING.into(),
                            enqueued: e.ts,
                            updated: e.ts,
                            ..Default::default()
                        },
                    );
                }
                // A reply settles the job of the message it answers. The run
                // keeps its lease: the agent is still finishing its turn.
                if e.in_reply_to > 0
                    && let Some(j) = self.jobs.get_mut(&job_id(&e.thread, e.in_reply_to))
                    && j.worker == e.from
                {
                    j.state = JOB_SUCCEEDED.into();
                    j.reason.clear();
                    j.not_before = Time::ZERO;
                    j.updated = e.ts;
                    if j.run.is_empty() {
                        // events from before run ids
                        j.lease_until = Time::ZERO;
                    }
                }
            }
            EV_CLOSE => {
                if let Some(t) = self.threads.get_mut(&e.thread) {
                    t.status = "closed".into();
                }
                for j in self.jobs.values_mut() {
                    if j.thread == e.thread && (j.state == JOB_PENDING || j.state == JOB_RUNNING) {
                        j.state = JOB_FAILED.into();
                        j.reason = "thread closed".into();
                        j.updated = e.ts;
                    }
                }
            }
            EV_CLAIM => {
                if let Some(j) = self.jobs.get_mut(&e.job) {
                    j.state = JOB_RUNNING.into();
                    j.attempt = e.attempt;
                    j.run = e.run.clone();
                    j.home = e.home.clone();
                    j.started = e.ts;
                    j.lease_until = e.lease_until;
                    j.not_before = Time::ZERO;
                    j.updated = e.ts;
                    let thread = j.thread.clone();
                    if self.bound.get(&thread).is_none_or(|b| b.is_empty()) {
                        self.bound.insert(thread, e.home.clone());
                    }
                }
                self.starts.entry(e.worker.clone()).or_default().push(e.ts);
            }
            EV_RETRY => {
                // The run, if any, keeps its lease: retry never doubles an execution.
                if let Some(j) = self.jobs.get_mut(&e.job) {
                    j.state = JOB_PENDING.into();
                    j.attempt = 0;
                    j.reason = "manual retry".into();
                    j.not_before = Time::ZERO;
                    j.updated = e.ts;
                }
            }
            EV_JOB_STATE => {
                if let Some(j) = self.jobs.get_mut(&e.job) {
                    j.state = e.state.clone();
                    j.reason = e.reason.clone();
                    j.not_before = e.not_before;
                    j.updated = e.ts;
                    if e.refund {
                        j.attempt = (j.attempt - 1).max(0);
                    }
                    if e.state != JOB_RUNNING && e.run == j.run {
                        // the worker reports after the agent exited
                        j.run.clear();
                        j.lease_until = Time::ZERO;
                    }
                    let (worker, home) = (j.worker.clone(), j.home.clone());
                    if !e.hold.is_empty() {
                        self.hold.insert(hold_key(&worker, &home), e.hold.clone());
                    }
                    if !e.cooldown_until.is_zero() {
                        self.cool
                            .insert(worker, Cooldown { until: e.cooldown_until, reason: e.cooldown_reason.clone() });
                    }
                }
            }
            EV_RELEASE => {
                if let Some(j) = self.jobs.get_mut(&e.job)
                    && j.run == e.run
                {
                    j.run.clear();
                    j.lease_until = Time::ZERO;
                    j.updated = e.ts;
                }
            }
            EV_COOLDOWN => {
                self.cool.insert(e.worker.clone(), Cooldown { until: e.until, reason: e.reason.clone() });
            }
            EV_HOLD => {
                // only clears now: hello lifts every hold of the worker
                self.hold.retain(|k, _| !held_by(k, &e.worker));
                if !e.reason.is_empty() {
                    self.hold.insert(hold_key(&e.worker, &e.home), e.reason.clone());
                }
            }
            _ => {}
        }
    }

    /// append writes, fsyncs, applies and renders one event.
    pub fn append(&mut self, e: &mut Event) -> Result<(), StoreError> {
        e.n = self.n + 1;
        if e.ts.is_zero() {
            e.ts = (self.now)();
        }
        let mut line = marshal(e);
        line.push('\n');
        let path = self.log_path.clone();
        let Some(log) = self.log.as_mut() else {
            return Err(io_err(format!("write {path}: file already closed")));
        };
        if let Err(er) = log.write_all(line.as_bytes()) {
            self.rollback();
            return Err(io_err(path_err("write", &path, &er)));
        }
        if let Err(er) = log.sync_all() {
            self.rollback();
            return Err(io_err(path_err("sync", &path, &er)));
        }
        self.size += line.len() as u64;
        self.apply(e);
        if e.kind_ == EV_MESSAGE
            && let Err(er) = self.render_message(&e.thread, e.seq)
        {
            err_out(&format!("peerq: render {}#{}: {er}\n", e.thread, e.seq));
        }
        if let Err(er) = self.write_state() {
            err_out(&format!("peerq: state.json: {er}\n"));
        }
        self.changed.send_modify(|v| *v += 1);
        Ok(())
    }

    /// rollback cuts a failed, unacknowledged write off the log, so the next
    /// event does not start mid-line. If even that fails, replay drops the
    /// tail on start.
    fn rollback(&mut self) {
        if let Some(log) = &self.log
            && let Err(e) = log.set_len(self.size)
        {
            err_out(&format!(
                "peerq: rollback events.jsonl to {} bytes: {}\n",
                self.size,
                path_err("truncate", &self.log_path, &e)
            ));
        }
    }

    /// The earlier result of the same request, if any.
    fn idempotent(&self, who: &str, req_id: &str, hash: &str) -> Option<Result<Message, StoreError>> {
        if req_id.is_empty() {
            return None;
        }
        let v = self.idem.get(&(who.to_string(), req_id.to_string()))?;
        if v.hash != hash {
            return Some(Err(err(
                ErrKind::Conflict,
                format!("request_id {} was already used for a different request", go_quote(req_id)),
            )));
        }
        let m = self.threads.get(&v.thread).and_then(|t| t.message(v.seq)).cloned();
        m.map(Ok)
    }

    fn threads_today(&self, who: &str) -> i64 {
        let today = (self.now)().date_in(&self.zone);
        self.threads.values().filter(|t| t.author == who && t.created.date_in(&self.zone) == today).count() as i64
    }

    fn thread_for(&self, id: &str, who: &str) -> Result<&Thread, StoreError> {
        let Some(t) = self.threads.get(id) else {
            return Err(err(ErrKind::NotFound, format!("thread {}", go_quote(id))));
        };
        if !t.has(who) {
            return Err(err(ErrKind::Forbidden, format!("not a participant of {}", go_quote(id))));
        }
        Ok(t)
    }

    /// next_job claims the next job for worker, or says when to look again. A
    /// job waits while its thread has an active run (one execution per
    /// thread), while its backoff lasts, and while the worker is held,
    /// cooling down or out of starts for the hour.
    fn next_job(&mut self, c: &ClaimIn) -> Result<(Option<Job>, Time), StoreError> {
        let worker = c.worker.as_str();
        let now = (self.now)();
        let mut wake = now.add(MINUTE);
        if self.hold.get(&hold_key(worker, &c.home)).is_some_and(|h| !h.is_empty()) {
            return Ok((None, wake));
        }
        if let Some(cd) = self.cool.get(worker)
            && now.before(cd.until)
        {
            return Ok((None, cd.until));
        }
        let lim = self.limits.max_starts_per_hour;
        if lim > 0 {
            let st = self.starts.entry(worker.to_string()).or_default();
            let drop_n = st.iter().take_while(|t| !now.before(t.add(HOUR))).count();
            st.drain(..drop_n);
            if st.len() as i64 >= lim {
                return Ok((None, st[st.len() - lim as usize].add(HOUR)));
            }
        }
        let mut busy: HashSet<String> = HashSet::new();
        for j in self.jobs.values() {
            if j.active(now) {
                busy.insert(j.thread.clone());
                if j.lease_until.before(wake) {
                    wake = j.lease_until;
                }
            }
        }
        let mut expired: Vec<(String, String, i64)> = Vec::new();
        let mut cands: Vec<Job> = Vec::new();
        for j in self.jobs.values() {
            if j.worker != worker || busy.contains(&j.thread) || !self.may_run(&j.thread, c) {
                continue;
            }
            if self.threads.get(&j.thread).is_some_and(|t| t.status == "closed") {
                continue; // closing fails open jobs; never hand one out
            }
            if j.state == JOB_RUNNING {
                if now.before(j.lease_until) {
                    continue; // busy catches this too; never reissue a live lease
                }
                if j.attempt >= self.limits.max_attempts {
                    expired.push((j.id.clone(), j.run.clone(), j.attempt));
                    continue;
                }
                cands.push(j.clone());
            } else if j.state == JOB_PENDING {
                if now.before(j.not_before) {
                    if j.not_before.before(wake) {
                        wake = j.not_before;
                    }
                    continue;
                }
                cands.push(j.clone());
            }
        }
        for (id, run, attempt) in expired {
            let mut e = Event {
                job: id,
                run,
                state: JOB_FAILED.into(),
                reason: format!("lease expired on attempt {attempt} of {}", self.limits.max_attempts),
                ..Event::of(EV_JOB_STATE)
            };
            self.append(&mut e)?;
        }
        if cands.is_empty() {
            return Ok((None, wake));
        }
        cands.sort_by(|a, b| {
            a.rank(now).cmp(&b.rank(now)).then(a.enqueued.cmp(&b.enqueued)).then_with(|| a.id.cmp(&b.id))
        });
        let j = &cands[0];
        let mut e = Event {
            job: j.id.clone(),
            worker: worker.into(),
            home: c.home.clone(),
            attempt: j.attempt + 1,
            run: new_run_id(),
            lease_until: now.add(self.limits.lease),
            ..Event::of(EV_CLAIM)
        };
        self.append(&mut e)?;
        // A copy of the job as the claim left it.
        Ok((Some(self.jobs[&j.id].clone()), wake))
    }

    /// may_run: a thread runs only in the home that holds its Codex session.
    /// An unbound thread goes to any home but a draining one; one claimed
    /// before homes existed goes to the primary home, or to a worker without
    /// homes; a thread bound to a home goes only there, never to a worker
    /// without homes.
    fn may_run(&self, thread: &str, c: &ClaimIn) -> bool {
        match self.bound.get(thread) {
            None => !c.drain,
            Some(b) if b.is_empty() => c.home.is_empty() || c.primary,
            Some(b) => *b == c.home,
        }
    }

    fn thread_dir(&self, t: &Thread) -> String {
        let (y, m, _) = t.created.date_in(&self.zone);
        join(&[&self.dir, "threads", &format!("{y:04}"), &format!("{m:02}"), &t.id])
    }

    fn render_message(&self, thread: &str, seq: i64) -> Result<(), String> {
        let Some(t) = self.threads.get(thread) else { return Ok(()) };
        let Some(m) = t.message(seq) else { return Ok(()) };
        let path = join(&[&self.thread_dir(t), &format!("{:03}-{}.md", m.seq, m.from)]);
        if std::fs::metadata(&path).is_ok() {
            return Ok(()); // messages never change
        }
        let mut b =
            format!("---\nthread: {}\nseq: {}\nfrom: {}\nto: {}\nkind: {}\n", t.id, m.seq, m.from, m.to, t.kind);
        if m.seq == 1 {
            b += &format!("subject: {}\n", go_quote(&t.subject));
        }
        if m.in_reply_to > 0 {
            b += &format!("in_reply_to: {}\n", m.in_reply_to);
        }
        if !m.model.is_empty() {
            b += &format!("model: {}\n", m.model);
        }
        if !m.effort.is_empty() {
            b += &format!("effort: {}\n", m.effort);
        }
        if !m.priority.is_empty() {
            b += &format!("priority: {}\n", m.priority);
        }
        b += &format!("created: {}\n---\n\n{}\n", m.created.rfc3339(), m.body.trim_end_matches('\n'));
        write_atomic(&path, b.as_bytes(), 0o600)
    }

    fn render_all(&self) -> Result<(), String> {
        for t in self.threads.values() {
            for m in &t.messages {
                self.render_message(&t.id, m.seq)?;
            }
        }
        self.write_state()
    }

    fn write_state(&self) -> Result<(), String> {
        #[derive(Serialize)]
        struct ThreadState<'a> {
            id: &'a str,
            subject: &'a str,
            kind: &'a str,
            author: &'a str,
            peer: &'a str,
            created: Time,
            status: &'a str,
            last_seq: usize,
        }
        #[derive(Serialize)]
        struct Out<'a> {
            events: i64,
            #[serde(with = "nilvec")]
            threads: Vec<ThreadState<'a>>,
            #[serde(with = "nilvec")]
            jobs: Vec<&'a Job>,
        }
        let mut out = Out { events: self.n, threads: Vec::new(), jobs: Vec::new() };
        for t in self.threads.values() {
            out.threads.push(ThreadState {
                id: &t.id,
                subject: &t.subject,
                kind: &t.kind,
                author: &t.author,
                peer: &t.peer,
                created: t.created,
                status: &t.status,
                last_seq: t.messages.len(),
            });
        }
        out.threads.sort_by_key(|a| a.created);
        out.jobs = self.jobs.values().collect();
        out.jobs.sort_by(|a, b| a.id.cmp(&b.id));
        let mut b = marshal_indent(&out);
        b.push('\n');
        write_atomic(&join(&[&self.dir, "state.json"]), b.as_bytes(), 0o600)
    }

    /// Append an event as is (tests: a v1 claim without a run id).
    pub fn append_raw(&mut self, mut e: Event) -> Result<(), StoreError> {
        self.append(&mut e)
    }

    pub fn now(&self) -> Time {
        (self.now)()
    }
}
