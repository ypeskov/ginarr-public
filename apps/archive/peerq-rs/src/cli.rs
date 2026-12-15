//! The command line: usage, subcommands, the JSON API client and `wait`.

use serde::Serialize;
use serde::de::DeserializeOwned;
use serde_json::{Value, json};
use std::time::{Duration, Instant};
use tokio::sync::watch;

use crate::config::{ClientConfig, DEFAULT_URL, load_client_config, load_serve_config, new_token};
use crate::flag::FlagSet;
use crate::gofmt::{
    Logger, cancel_cause, err_out, go_quote, marshal, marshal_indent, out, query_escape, set_cancel_cause,
};
use crate::gotime::{Dur, MINUTE, SECOND, Time, fmt_dur};
use crate::http;
use crate::store::{Job, Message, Status, ThreadView};
use crate::worker::{load_worker_config, run_worker};

pub fn usage() -> String {
    format!(
        "usage: peerq <command> [flags]

  serve   [-config ~/.config/peerq/serve.json]    run the queue server
  worker  [-config ~/.config/peerq/worker.json]   run jobs for this participant
  wait    <thread> [-after-seq N] [-timeout 30m]  block until the other side posts;
                                                  exit 0 reply, 1 error or job failed,
                                                  2 timed out, 3 stalled (rate limit, login)
  ask     -to NAME -subject S [-kind K] [-request-id ID] [-model M] [-effort E] [-priority high] < body
  reply   <thread> [-in-reply-to N] [-request-id ID] [-model M] [-effort E] [-priority high] < body
  read    <thread> [-after-seq N] [-limit N]
  inbox | status
  close   <thread>
  retry   <job>                                   requeue a failed job
  token                                           new token and its sha256
  version

Clients find the server via PEERQ_URL (default {DEFAULT_URL}) and the
token via PEERQ_TOKEN or the file PEERQ_TOKEN_FILE (default ~/.config/peerq/token).
"
    )
}

/// An error from a non-2xx answer: "404: not found: thread \"x\"".
#[derive(Debug, Clone)]
pub enum ApiErr {
    Http { code: u16, msg: String },
    Transport(http::ClientErr),
    Decode(String),
}

impl std::fmt::Display for ApiErr {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ApiErr::Http { code, msg } => write!(f, "{code}: {msg}"),
            ApiErr::Transport(e) => write!(f, "{e}"),
            ApiErr::Decode(e) => write!(f, "{e}"),
        }
    }
}

/// The JSON API client (Go's apiClient, with its 70 s request timeout).
#[derive(Clone)]
pub struct ApiClient {
    pub cfg: ClientConfig,
}

impl ApiClient {
    pub fn new(cfg: ClientConfig) -> ApiClient {
        ApiClient { cfg }
    }

    /// Ok(None) on 204 No Content (a long poll that timed out). deadline
    /// bounds the request like a context deadline.
    pub async fn do_req<T: DeserializeOwned>(
        &self,
        method: &str,
        path: &str,
        body: Option<&(dyn erased_serialize::Ser + Sync)>,
        deadline: Option<Instant>,
    ) -> Result<Option<T>, ApiErr> {
        let url = format!("{}{path}", self.cfg.url.trim_end_matches('/'));
        let auth = format!("Bearer {}", self.cfg.token);
        let mut h = vec![("Authorization", auth.as_str())];
        let data = body.map(|b| b.json().into_bytes());
        if data.is_some() {
            h.push(("Content-Type", "application/json"));
        }
        let mut timeout = Duration::from_secs(70);
        if let Some(d) = deadline {
            timeout = timeout.min(d.saturating_duration_since(Instant::now()));
        }
        let r = http::request(method, &url, &h, data, Some(timeout)).await.map_err(ApiErr::Transport)?;
        if r.status == 204 {
            return Ok(None);
        }
        if r.status >= 300 {
            let n = r.body.len().min(4 << 10);
            return Err(ApiErr::Http { code: r.status, msg: String::from_utf8_lossy(&r.body[..n]).trim().to_string() });
        }
        crate::gofmt::decode_first::<T>(&r.body).map(Some).map_err(ApiErr::Decode)
    }

    pub async fn get<T: DeserializeOwned>(&self, path: &str, deadline: Option<Instant>) -> Result<Option<T>, ApiErr> {
        self.do_req("GET", path, None, deadline).await
    }

    pub async fn post<T: DeserializeOwned>(
        &self,
        path: &str,
        body: Option<&(dyn erased_serialize::Ser + Sync)>,
        deadline: Option<Instant>,
    ) -> Result<Option<T>, ApiErr> {
        self.do_req("POST", path, body, deadline).await
    }
}

pub mod erased_serialize {
    /// A JSON-encodable body behind a trait object.
    pub trait Ser {
        fn json(&self) -> String;
    }
    impl<T: serde::Serialize> Ser for T {
        fn json(&self) -> String {
            crate::gofmt::marshal(self)
        }
    }
}

pub fn print_message(m: &Message) -> String {
    let mut s = format!("thread: {}\nseq: {}\nfrom: {}\nto: {}\n", m.thread, m.seq, m.from, m.to);
    if m.in_reply_to > 0 {
        s += &format!("in_reply_to: {}\n", m.in_reply_to);
    }
    s += &format!("created: {}\n\n{}\n", m.created.rfc3339(), m.body.trim_end_matches('\n'));
    s
}

/// stalled says whether the answer awaited in thread can arrive soon. 1: a
/// job of the thread after after_seq failed. 3: it is pending, but its
/// worker is in a rate-limit cooldown or the home it needs is held for login.
pub fn stalled(st: &Status, thread: &str, after_seq: i64, now: Time) -> (i32, String) {
    for j in &st.failed {
        if j.thread == thread && j.seq >= after_seq {
            return (1, format!("job {} failed: {}", j.id, j.reason));
        }
    }
    for j in &st.waiting {
        if j.thread != thread || j.seq < after_seq {
            continue;
        }
        let Some(w) = st.workers.get(&j.worker) else { continue };
        if w.cooldown_until.after(now) {
            return (
                3,
                format!(
                    "job {} waits: {} is rate-limited until {} ({})",
                    j.id,
                    j.worker,
                    w.cooldown_until.rfc3339(),
                    w.cooldown_reason
                ),
            );
        }
        if let Some(why) = w.holds.get("all").filter(|s| !s.is_empty()) {
            return (3, format!("job {} waits: {} is held: {why}", j.id, j.worker));
        }
        if !j.home.is_empty() {
            if let Some(why) = w.holds.get(&j.home).filter(|s| !s.is_empty()) {
                return (3, format!("job {} waits for home {}, held: {why}", j.id, j.home));
            }
            continue;
        }
        let held = !w.homes.is_empty() && w.homes.iter().all(|h| w.holds.get(h).is_some_and(|s| !s.is_empty()));
        if held {
            return (3, format!("job {} waits: every home of {} is held", j.id, j.worker));
        }
    }
    (0, String::new())
}

/// wait_cmd blocks until the other side posts to thread after after_seq,
/// across server restarts, until total elapses. Exit codes: 0 got it, 1
/// error, cancelled or the job failed, 2 timed out, 3 stalled. The deadline
/// bounds the HTTP requests and the backoff too, so a hung server cannot
/// stretch the wait past total. Output goes to the two writers.
pub async fn wait_cmd(
    c: &ApiClient,
    thread: &str,
    after_seq: i64,
    total: Dur,
    mut cancel: watch::Receiver<bool>,
    stdout: &mut dyn FnMut(&str),
    stderr: &mut dyn FnMut(&str),
) -> (i32, Option<String>) {
    let deadline = Instant::now() + Duration::from_nanos(total.max(0) as u64);
    let timed_out = |stderr: &mut dyn FnMut(&str)| {
        stderr(&format!("peerq wait: no reply in {} on {thread} after seq {after_seq}\n", fmt_dur(total)));
        (2, None)
    };
    let mut backoff = SECOND;
    loop {
        let left = deadline.saturating_duration_since(Instant::now());
        if left.is_zero() {
            return timed_out(stderr);
        }
        // No point waiting out the timeout for an answer that cannot come
        // soon: the job failed, or its worker is cooling down or locked out.
        let poll = left.min(Duration::from_secs(20));
        let path = format!(
            "/api/wait?thread={}&after_seq={after_seq}&timeout={}",
            query_escape(thread),
            fmt_dur(poll.as_nanos() as Dur)
        );
        // Go's request fails with the signal as its context's cause; a
        // status poll it interrupts is ignored and the wait request fails next.
        let interrupted = || {
            (
                1,
                Some(format!(
                    "Get {}: {}",
                    go_quote(&format!("{}{path}", c.cfg.url.trim_end_matches('/'))),
                    cancel_cause()
                )),
            )
        };
        let st = tokio::select! {
            r = c.get::<Status>("/api/status", Some(deadline)) => r,
            _ = crate::gofmt::cancelled(&mut cancel) => return interrupted(),
        };
        if let Ok(Some(st)) = st {
            let (code, why) = stalled(&st, thread, after_seq, Time::now());
            if code != 0 {
                stderr(&format!("peerq wait: {why}\n"));
                return (code, None);
            }
        }
        let r = tokio::select! {
            r = c.get::<Message>(&path, Some(deadline)) => r,
            _ = crate::gofmt::cancelled(&mut cancel) => return interrupted(),
        };
        match r {
            Err(e @ ApiErr::Http { .. }) => return (1, Some(e.to_string())), // 4xx: bad thread, not a participant, closed
            Err(_) => {
                if Instant::now() >= deadline {
                    return timed_out(stderr);
                }
                tokio::select! {
                    _ = tokio::time::sleep_until((Instant::now() + Duration::from_nanos(backoff as u64)).min(deadline).into()) => {}
                    _ = crate::gofmt::cancelled(&mut cancel) => return (1, Some("context canceled".into())),
                }
                if Instant::now() >= deadline {
                    return timed_out(stderr);
                }
                backoff = (backoff * 2).min(30 * SECOND);
                continue;
            }
            Ok(Some(m)) => {
                stdout(&print_message(&m));
                return (0, None);
            }
            Ok(None) => {}
        }
        backoff = SECOND;
    }
}

/// pos_arg takes one positional argument, which may come before the flags.
fn pos_arg(fs: &mut FlagSet, args: &[String]) -> Result<String, String> {
    let mut pos = String::new();
    let mut rest = args;
    if let Some(first) = args.first()
        && !first.is_empty()
        && !first.starts_with('-')
    {
        pos = first.clone();
        rest = &args[1..];
    }
    fs.parse(rest).map_err(|e| e.0)?;
    if pos.is_empty()
        && let Some(a) = fs.args().first()
    {
        pos = a.clone();
    }
    if pos.is_empty() {
        return Err(format!("{}: missing argument", fs.name()));
    }
    Ok(pos)
}

fn read_body() -> Result<String, String> {
    std::fs::read("/dev/stdin")
        .map(|b| String::from_utf8_lossy(&b).into_owned())
        .map_err(|e| crate::gofmt::path_err("read", "/dev/stdin", &e))
}

fn print_json<T: Serialize + ?Sized>(v: &T) {
    let mut s = marshal_indent(v);
    s.push('\n');
    out(&s);
}

async fn print_tool(cc: &ClientConfig, name: &str, args: Value) -> (i32, Option<String>) {
    match crate::mcp::call_tool(cc, name, args).await {
        Err(e) => (1, Some(e)),
        Ok(v) => {
            // Go re-decodes into `any`, so object keys come out sorted.
            let v: Value = serde_json::from_str(&marshal(&v)).unwrap_or(Value::Null);
            print_json(&v);
            (0, None)
        }
    }
}

/// Run one command; (exit code, error to print as "peerq: <err>").
pub async fn run(cmd: &str, args: &[String], cancel: watch::Receiver<bool>) -> (i32, Option<String>) {
    let mut fs = FlagSet::new(cmd);
    let log = Logger::stderr();
    match cmd {
        "serve" => {
            fs.string("config", "~/.config/peerq/serve.json", "server config");
            if fs.parse(args).is_err() {
                return (2, None);
            }
            let cfg = match load_serve_config(&fs.str("config")) {
                Ok(c) => c,
                Err(e) => return (1, Some(e)),
            };
            return match crate::server::serve(cfg, log, cancel).await {
                Ok(()) => (0, None),
                Err(e) => (1, Some(e)),
            };
        }
        "worker" => {
            fs.string("config", "~/.config/peerq/worker.json", "worker config");
            if fs.parse(args).is_err() {
                return (2, None);
            }
            let cfg = match load_worker_config(&fs.str("config")) {
                Ok(c) => c,
                Err(e) => return (1, Some(e)),
            };
            let cc = match load_client_config() {
                Ok(c) => c,
                Err(e) => return (1, Some(e)),
            };
            return match run_worker(cfg, cc, log, cancel).await {
                Ok(()) => (0, None),
                Err(e) => (1, Some(e)),
            };
        }
        "token" => {
            let (t, sum) = new_token();
            out(&format!("token:        {t}\ntoken_sha256: {sum}\n"));
            return (0, None);
        }
        "version" => {
            out(&format!("{}\n", crate::VERSION));
            return (0, None);
        }
        _ => {}
    }

    let cc = match load_client_config() {
        Ok(c) => c,
        Err(e) => return (1, Some(e)),
    };
    let api = ApiClient::new(cc.clone());
    // Client commands give up on SIGINT/SIGTERM, as their Go context does.
    let mut cancel2 = cancel.clone();
    let work = async {
        match cmd {
            "wait" => {
                fs.int("after-seq", 1, "only messages after this seq");
                fs.duration("timeout", 30 * MINUTE, "give up after");
                let thread = match pos_arg(&mut fs, args) {
                    Ok(t) => t,
                    Err(e) => return (2, Some(e)),
                };
                wait_cmd(
                    &api,
                    &thread,
                    fs.i("after-seq"),
                    fs.dur("timeout"),
                    cancel.clone(),
                    &mut |s| out(s),
                    &mut |s| err_out(s),
                )
                .await
            }
            "ask" => {
                fs.string("to", "", "recipient");
                fs.string("subject", "", "subject");
                fs.string("kind", "question", "review, bug, idea, question or research");
                fs.string("request-id", "", "idempotency key");
                fs.string("model", "", "model for the answering agent (default: the worker's)");
                fs.string("effort", "", "reasoning effort for the answering agent (default: the worker's)");
                fs.string("priority", "", "high or normal (default): order among waiting jobs");
                if fs.parse(args).is_err() {
                    return (2, None);
                }
                let body = match read_body() {
                    Ok(b) => b,
                    Err(e) => return (1, Some(e)),
                };
                let a = json!({"to": fs.str("to"), "subject": fs.str("subject"), "kind": fs.str("kind"), "body": body,
                    "request_id": fs.str("request-id"), "model": fs.str("model"), "effort": fs.str("effort"), "priority": fs.str("priority")});
                print_tool(&cc, "ask", a).await
            }
            "reply" => {
                fs.int("in-reply-to", 0, "seq answered (default last)");
                fs.string("request-id", "", "idempotency key");
                fs.string("model", "", "model for the answering agent (default: the worker's)");
                fs.string("effort", "", "reasoning effort for the answering agent (default: the worker's)");
                fs.string("priority", "", "high or normal (default): order among waiting jobs");
                let thread = match pos_arg(&mut fs, args) {
                    Ok(t) => t,
                    Err(e) => return (2, Some(e)),
                };
                let body = match read_body() {
                    Ok(b) => b,
                    Err(e) => return (1, Some(e)),
                };
                let a = json!({"thread": thread, "in_reply_to": fs.i("in-reply-to"), "body": body, "request_id": fs.str("request-id"),
                    "model": fs.str("model"), "effort": fs.str("effort"), "priority": fs.str("priority")});
                print_tool(&cc, "reply", a).await
            }
            "read" => {
                fs.int("after-seq", 0, "only messages after this seq");
                fs.int("limit", 0, "at most N messages");
                let thread = match pos_arg(&mut fs, args) {
                    Ok(t) => t,
                    Err(e) => return (2, Some(e)),
                };
                let path = format!(
                    "/api/read?thread={}&after_seq={}&limit={}",
                    query_escape(&thread),
                    fs.i("after-seq"),
                    fs.i("limit")
                );
                match api.get::<ThreadView>(&path, None).await {
                    Err(e) => (1, Some(e.to_string())),
                    Ok(v) => {
                        let v = v.unwrap_or_default();
                        let mut s = format!("# {}\n{} · {} · {} → {}\n", v.subject, v.id, v.status, v.author, v.peer);
                        for m in &v.messages {
                            s += "\n---\n";
                            s += &print_message(m);
                        }
                        out(&s);
                        (0, None)
                    }
                }
            }
            "inbox" => print_tool(&cc, "inbox", json!({})).await,
            "close" => {
                let thread = match pos_arg(&mut fs, args) {
                    Ok(t) => t,
                    Err(e) => return (2, Some(e)),
                };
                print_tool(&cc, "close", json!({"thread": thread})).await
            }
            "status" => match api.get::<Status>("/api/status", None).await {
                Err(e) => (1, Some(e.to_string())),
                Ok(st) => {
                    print_json(&st.unwrap_or_default());
                    (0, None)
                }
            },
            "retry" => {
                let job = match pos_arg(&mut fs, args) {
                    Ok(j) => j,
                    Err(e) => return (2, Some(e)),
                };
                match api.post::<Job>(&format!("/api/retry?job={}", query_escape(&job)), None, None).await {
                    Err(e) => (1, Some(e.to_string())),
                    Ok(j) => {
                        match j {
                            Some(j) => print_json(&j),
                            None => print_json(&Value::Null),
                        }
                        (0, None)
                    }
                }
            }
            _ => {
                err_out(&usage());
                (2, Some(format!("unknown command {}", crate::gofmt::go_quote(cmd))))
            }
        }
    };
    tokio::select! {
        r = work => r,
        _ = crate::gofmt::cancelled(&mut cancel2), if cmd != "wait" => (1, Some("context canceled".into())),
    }
}

pub fn main() -> i32 {
    let args: Vec<String> = std::env::args_os().map(|a| a.to_string_lossy().into_owned()).collect();
    if args.len() < 2 {
        err_out(&usage());
        return 2;
    }
    let rt = match tokio::runtime::Builder::new_current_thread().enable_all().build() {
        Ok(rt) => rt,
        Err(e) => {
            err_out(&format!("peerq: {e}\n"));
            return 1;
        }
    };
    rt.block_on(async {
        let (tx, rx) = watch::channel(false);
        // signal.NotifyContext(os.Interrupt, SIGTERM)
        tokio::spawn(async move {
            use tokio::signal::unix::{SignalKind, signal};
            let (Ok(mut int), Ok(mut term)) = (signal(SignalKind::interrupt()), signal(SignalKind::terminate())) else {
                return;
            };
            let got_int = tokio::select! {
                _ = int.recv() => true,
                _ = term.recv() => false,
            };
            set_cancel_cause(if got_int { "interrupt signal received" } else { "terminated signal received" });
            let _ = tx.send(true);
        });
        let (mut code, e) = run(&args[1], &args[2..], rx).await;
        if let Some(e) = e {
            err_out(&format!("peerq: {e}\n"));
            if code == 0 {
                code = 1;
            }
        }
        code
    })
}
