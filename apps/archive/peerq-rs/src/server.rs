//! `peerq serve`: the MCP endpoint and the JSON API for the worker and the
//! CLI, on one loopback listener. hyper serves both; /mcp goes to rmcp's
//! streamable HTTP service (a plain tower service, so no web framework),
//! after the same origin, host and bearer checks as the API.

use hyper::body::Incoming;
use hyper::server::conn::http1;
use hyper::service::service_fn;
use hyper::{Request, Response};
use hyper_util::rt::{TokioIo, TokioTimer};
use rmcp::transport::streamable_http_server::session::local::LocalSessionManager;
use rmcp::transport::{StreamableHttpServerConfig, StreamableHttpService};
use serde::Deserialize;
use std::collections::{HashMap, HashSet};
use std::convert::Infallible;
use std::net::IpAddr;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};
use tokio::sync::watch;

use crate::config::ServeConfig;
use crate::gofmt::{Logger, Query, decode_first, errno_text};
use crate::gotime::{SECOND, parse_dur};
use crate::http::{self, Body, ReadErr, Resp, content_length, header};
use crate::mcp::{PeerQueue, Who};
use crate::store::{ClaimIn, ErrKind, FinishIn, Store, StoreError, WorkerInfo, sentinel};

/// How long an MCP session may sit idle before rmcp drops it. The Go server
/// keeps sessions until DELETE; this is a leak guard, well past the longest
/// agent run (lease 25 min), so a Codex session that pauses for web search
/// between read and reply is never cut.
const SESSION_IDLE: Duration = Duration::from_secs(3600);

pub struct App {
    cfg: ServeConfig,
    store: Arc<Store>,
    log: Logger,
    mcp: StreamableHttpService<PeerQueue, LocalSessionManager>,
    sessions: Arc<LocalSessionManager>,
    /// MCP session id -> the participant who opened it. A session is bound to
    /// its token's user, as in the Go SDK: another token gets 403.
    owners: Mutex<HashMap<String, String>>,
}

pub fn is_loopback(h: &str) -> bool {
    if h == "localhost" {
        return true;
    }
    match h.parse::<IpAddr>() {
        Ok(IpAddr::V4(a)) => a.is_loopback(),
        Ok(IpAddr::V6(a)) => a.is_loopback() || a.to_ipv4_mapped().is_some_and(|v| v.is_loopback()),
        Err(_) => false,
    }
}

/// net.SplitHostPort's host, or the whole string when it has no port.
pub fn host_only(hostport: &str) -> String {
    if let Some(rest) = hostport.strip_prefix('[') {
        if let Some((h, p)) = rest.split_once(']')
            && (p.is_empty() || p.starts_with(':') && !p[1..].contains(':'))
        {
            return h.to_string();
        }
        return hostport.to_string();
    }
    match hostport.rsplit_once(':') {
        Some((h, _)) if !h.contains(':') => h.to_string(),
        _ => hostport.to_string(),
    }
}

/// url.Parse(origin).Hostname(), or None when it does not parse.
fn origin_host(o: &str) -> Option<String> {
    if o.chars().any(|c| c.is_control() || c == ' ') {
        return None;
    }
    let Some((_, rest)) = o.split_once("://") else { return Some(String::new()) };
    let auth = rest.split(['/', '?', '#']).next().unwrap_or("");
    let auth = auth.rsplit_once('@').map(|(_, h)| h).unwrap_or(auth);
    if let Some(r) = auth.strip_prefix('[') {
        return r.split_once(']').map(|(h, _)| h.to_string());
    }
    Some(auth.split(':').next().unwrap_or("").to_string())
}

fn write_err(e: &StoreError) -> Resp {
    let code = match e.kind {
        ErrKind::NotFound => 404,
        ErrKind::Forbidden => 403,
        ErrKind::Invalid => 400,
        ErrKind::Conflict => 409,
        ErrKind::Limit => 429,
        ErrKind::Io => 500,
    };
    http::error(code, &e.msg)
}

fn invalid(detail: impl std::fmt::Display) -> Resp {
    http::error(400, &format!("invalid request: {detail}"))
}

const POLL_MAX: i64 = 55 * SECOND;

fn poll_timeout(q: &Query) -> Duration {
    let mut d = POLL_MAX;
    if let Ok(v) = parse_dur(q.get("timeout"))
        && v > 0
        && v < d
    {
        d = v;
    }
    Duration::from_nanos(d as u64)
}

/// Go's strconv.Atoi, 0 on error as the handlers use it.
fn atoi(s: &str) -> i64 {
    s.parse().unwrap_or(0)
}

#[derive(Deserialize, Default)]
#[serde(default)]
struct FinishReq {
    job: String,
    run: String,
    /// For the log only; the run decides.
    attempt: i64,
    /// Empty when the reply settled the job.
    class: String,
    reason: String,
    #[serde(rename = "retry_after_s")]
    retry_after: i64,
}

impl App {
    pub fn new(cfg: ServeConfig, store: Arc<Store>, log: Logger) -> App {
        let known: HashSet<String> = cfg.participants.keys().cloned().collect();
        let pq = PeerQueue::new(store.clone(), known, log.clone());
        let mut sm = LocalSessionManager::default();
        sm.session_config.keep_alive = Some(SESSION_IDLE);
        let sessions = Arc::new(sm);
        // Host and Origin are checked in handle() for every path, the Go way
        // (any loopback address), so rmcp's own allow-list is off.
        let sc = StreamableHttpServerConfig::default().disable_allowed_hosts().disable_allowed_origins();
        let mcp = StreamableHttpService::new(move || Ok(pq.clone()), sessions.clone(), sc);
        App { cfg, store, log, mcp, sessions, owners: Mutex::new(HashMap::new()) }
    }

    /// Ends the MCP streams; called on shutdown.
    pub fn shutdown(&self) {
        self.mcp.config.cancellation_token.cancel();
    }

    fn owners(&self) -> std::sync::MutexGuard<'_, HashMap<String, String>> {
        self.owners.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// /mcp: the caller's identity rides in the request's extensions to the
    /// tools; a session id is checked against the user who opened it.
    async fn mcp(&self, mut req: Request<Incoming>, who: &str) -> Resp {
        let sid = header(req.headers(), "mcp-session-id").map(str::to_string);
        if let Some(sid) = &sid
            && self.owners().get(sid).is_some_and(|o| o != who)
        {
            return http::error(403, "session user mismatch");
        }
        let delete = req.method() == hyper::Method::DELETE;
        req.extensions_mut().insert(Who(who.to_string()));
        let resp = self.mcp.handle(req).await;
        match (&sid, header(resp.headers(), "mcp-session-id")) {
            (None, Some(new)) => {
                let new = new.to_string();
                let stale = {
                    let mut o = self.owners();
                    o.insert(new, who.to_string());
                    o.len() > 64
                };
                if stale {
                    // sessions rmcp dropped as idle
                    let live: HashSet<String> =
                        self.sessions.sessions.read().await.keys().map(|k| k.to_string()).collect();
                    self.owners().retain(|k, _| live.contains(k));
                }
            }
            (Some(sid), _) if delete && resp.status().is_success() => {
                self.owners().remove(sid);
            }
            _ => {}
        }
        let (parts, body) = resp.into_parts();
        Response::from_parts(parts, Body::Boxed(body))
    }

    /// RequireBearerToken: the participant behind the Authorization header.
    fn bearer(&self, req: &Request<Incoming>) -> Result<String, Resp> {
        let h = header(req.headers(), "authorization").unwrap_or("");
        let fields: Vec<&str> = h.split_whitespace().collect();
        if fields.len() != 2 || fields[0].to_lowercase() != "bearer" {
            return Err(http::error(401, "no bearer token"));
        }
        self.cfg.identify(fields[1]).ok_or_else(|| http::error(401, "invalid token"))
    }

    pub async fn handle(self: Arc<Self>, req: Request<Incoming>) -> Resp {
        // checkOrigin rejects browser requests from anything but loopback pages
        // (DNS rebinding guard from the MCP Streamable HTTP security notes).
        if let Some(o) = header(req.headers(), "origin")
            && !origin_host(o).is_some_and(|h| is_loopback(&h))
        {
            return http::error(403, "origin not allowed");
        }
        let host = req
            .uri()
            .authority()
            .map(|a| a.as_str().to_string())
            .or_else(|| header(req.headers(), "host").map(str::to_string));
        let Some(host) = host else {
            return http::error(400, "missing required Host header");
        };
        if !is_loopback(&host_only(&host)) {
            return http::error(403, "host not allowed");
        }
        let method = req.method().as_str().to_string();
        let path = req.uri().path().to_string();
        let want = match path.as_str() {
            "/mcp" => "",
            "/api/claim" | "/api/finish" | "/api/hello" | "/api/retry" => "POST",
            "/api/job" | "/api/wait" | "/api/read" | "/api/status" | "/healthz" => "GET",
            _ => return http::error(404, "404 page not found"),
        };
        if !want.is_empty() && method != want && !(want == "GET" && method == "HEAD") {
            let mut r = http::error(405, "Method Not Allowed");
            let allow = if want == "GET" { "GET, HEAD" } else { want };
            r.headers_mut().insert("Allow", allow.parse().unwrap());
            return r;
        }
        if path == "/healthz" {
            return Response::builder()
                .header("Content-Type", "text/plain; charset=utf-8")
                .body(Body::from("ok\n"))
                .unwrap();
        }
        let who = match self.bearer(&req) {
            Ok(w) => w,
            Err(r) => return r,
        };
        let q = Query::parse(req.uri().query().unwrap_or(""));
        match path.as_str() {
            "/mcp" => self.mcp(req, &who).await,
            "/api/claim" => self.api_claim(req, &who, &q).await,
            "/api/finish" => self.api_finish(req, &who).await,
            "/api/hello" => self.api_hello(req, &who).await,
            "/api/job" => {
                let id = q.get("id").to_string();
                match self.store.blocking(move |s| s.job(&id)).await {
                    Some(j) if j.worker == who => http::json(&j),
                    _ => write_err(&sentinel(ErrKind::NotFound)),
                }
            }
            "/api/wait" => self.api_wait(&who, &q).await,
            "/api/read" => {
                let (thread, after, limit) =
                    (q.get("thread").to_string(), atoi(q.get("after_seq")), atoi(q.get("limit")));
                match self.store.blocking(move |s| s.read(&thread, &who, after, limit)).await {
                    Ok(v) => http::json(&v),
                    Err(e) => write_err(&e),
                }
            }
            "/api/status" => http::json(&self.store.blocking(|s| s.status()).await),
            "/api/retry" => self.api_retry(&who, &q).await,
            _ => http::error(404, "404 page not found"),
        }
    }

    async fn decode<T: for<'de> Deserialize<'de> + Default>(
        req: Request<Incoming>,
        limit: usize,
        optional: bool,
    ) -> Result<T, Resp> {
        if optional && content_length(&req) == 0 {
            return Ok(T::default());
        }
        let b = match http::read_body(req.into_body(), limit).await {
            Ok(b) => b,
            Err(ReadErr::TooLarge) => return Err(invalid("http: request body too large")),
            Err(ReadErr::Other(e)) => return Err(invalid(e)),
        };
        decode_first(&b).map_err(invalid)
    }

    async fn api_claim(&self, req: Request<Incoming>, who: &str, q: &Query) -> Resp {
        let d = poll_timeout(q);
        if content_length(&req) != 0 {
            match Self::decode::<WorkerInfo>(req, 4 << 10, false).await {
                Ok(info) => {
                    let w = who.to_string();
                    self.store.blocking(move |s| s.set_info(&w, info)).await
                }
                Err(r) => return r,
            }
        }
        let c = ClaimIn {
            worker: who.into(),
            home: q.get("home").into(),
            primary: q.get("primary") == "1",
            drain: q.get("drain") == "1",
        };
        match self.store.claim(&c, Instant::now() + d).await {
            Ok(None) => http::status(204),
            Err(e) => write_err(&e),
            Ok(Some(j)) => {
                self.log.info(
                    "claim",
                    &[("who", &who), ("home", &j.home), ("job", &j.id), ("attempt", &j.attempt), ("run", &j.run)],
                );
                http::json(&j)
            }
        }
    }

    async fn api_finish(&self, req: Request<Incoming>, who: &str) -> Resp {
        let f: FinishReq = match Self::decode(req, 64 << 10, false).await {
            Ok(f) => f,
            Err(r) => return r,
        };
        let fin = FinishIn {
            worker: who.into(),
            job: f.job.clone(),
            run: f.run.clone(),
            class: f.class.clone(),
            reason: f.reason.clone(),
            retry_after: f.retry_after.saturating_mul(SECOND),
        };
        let j = match self.store.blocking(move |s| s.finish(&fin)).await {
            Ok(j) => j,
            Err(e) => return write_err(&e),
        };
        self.log.info(
            "finish",
            &[
                ("who", &who),
                ("job", &j.id),
                ("run", &f.run),
                ("attempt", &f.attempt),
                ("class", &f.class),
                ("reason", &f.reason),
            ],
        );
        let id = f.job.clone();
        match self.store.blocking(move |s| s.job(&id)).await {
            Some(j) => http::json(&j),
            None => http::json(&serde_json::Value::Null),
        }
    }

    async fn api_hello(&self, req: Request<Incoming>, who: &str) -> Resp {
        let info: WorkerInfo = match Self::decode(req, 4 << 10, true).await {
            Ok(i) => i,
            Err(r) => return r,
        };
        let w = who.to_string();
        if let Err(e) = self.store.blocking(move |s| s.hello(&w, info)).await {
            return write_err(&e);
        }
        self.log.info("hello", &[("who", &who)]);
        http::status(204)
    }

    async fn api_wait(&self, who: &str, q: &Query) -> Resp {
        let d = poll_timeout(q);
        match self.store.wait_for(q.get("thread"), who, atoi(q.get("after_seq")), Instant::now() + d).await {
            Ok(None) => http::status(204),
            Err(e) => write_err(&e),
            Ok(Some(m)) => http::json(&m),
        }
    }

    async fn api_retry(&self, who: &str, q: &Query) -> Resp {
        let (id, w) = (q.get("job").to_string(), who.to_string());
        let r = self
            .store
            .blocking(move |s| {
                let Some(j) = s.job(&id) else { return Err(sentinel(ErrKind::NotFound)) };
                s.read(&j.thread, &w, 0, 1)?;
                s.retry(&id)?;
                Ok(s.job(&id))
            })
            .await;
        match r {
            Err(e) => write_err(&e),
            Ok(j) => {
                self.log.info("retry", &[("who", &who), ("job", &q.get("job"))]);
                match j {
                    Some(j) => http::json(&j),
                    None => http::json(&serde_json::Value::Null),
                }
            }
        }
    }
}

/// Serve on an already bound listener until cancel turns true.
pub async fn serve_on(listener: tokio::net::TcpListener, app: Arc<App>, mut cancel: watch::Receiver<bool>) {
    loop {
        tokio::select! {
            _ = crate::gofmt::cancelled(&mut cancel) => return,
            r = listener.accept() => {
                let Ok((stream, _)) = r else {
                    tokio::time::sleep(Duration::from_millis(50)).await;
                    continue;
                };
                let app = app.clone();
                tokio::spawn(async move {
                    let svc = service_fn(move |req| {
                        let app = app.clone();
                        async move { Ok::<_, Infallible>(app.handle(req).await) }
                    });
                    let _ = http1::Builder::new()
                        .title_case_headers(true)
                        .timer(TokioTimer::new())
                        .header_read_timeout(Duration::from_secs(10))
                        .serve_connection(TokioIo::new(stream), svc)
                        .await;
                });
            }
        }
    }
}

pub async fn serve(cfg: ServeConfig, log: Logger, cancel: watch::Receiver<bool>) -> Result<(), String> {
    let limits = cfg.limits()?;
    let workers: Vec<String> = cfg.participants.iter().filter(|(_, p)| p.worker).map(|(n, _)| n.clone()).collect();
    let store = Arc::new(Store::open(&cfg.data, &workers, limits)?);
    let listener = tokio::net::TcpListener::bind(&cfg.listen)
        .await
        .map_err(|e| format!("listen tcp {}: bind: {}", cfg.listen, errno_text(&e)))?;
    log.info("serving", &[("listen", &cfg.listen), ("data", &cfg.data), ("events", &store.status().events)]);
    let app = Arc::new(App::new(cfg, store.clone(), log));
    serve_on(listener, app.clone(), cancel).await;
    app.shutdown();
    store.close();
    Ok(())
}
