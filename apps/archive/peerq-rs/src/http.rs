//! HTTP plumbing on hyper: a response body that is either complete or the
//! MCP service's (possibly a server-sent event stream), Go-style responses
//! (http.Error, the JSON encoder), and a small HTTP/1.1 client for the
//! loopback server's JSON API.

use bytes::Bytes;
use http_body_util::BodyExt;
use hyper::body::{Body as HttpBody, Frame, Incoming, SizeHint};
use hyper::{HeaderMap, Request, Response, StatusCode};
use hyper_util::rt::TokioIo;
use serde::Serialize;
use std::convert::Infallible;
use std::pin::Pin;
use std::task::{Context, Poll};
use std::time::Duration;

use crate::gofmt::{errno_text, marshal};

/// A response body: all at once, or whatever the MCP service answers with.
pub enum Body {
    Full(Option<Bytes>),
    Boxed(http_body_util::combinators::BoxBody<Bytes, Infallible>),
}

impl Body {
    pub fn empty() -> Body {
        Body::Full(None)
    }
    pub fn from(s: impl Into<Bytes>) -> Body {
        let b: Bytes = s.into();
        if b.is_empty() { Body::Full(None) } else { Body::Full(Some(b)) }
    }
}

impl HttpBody for Body {
    type Data = Bytes;
    type Error = Infallible;

    fn poll_frame(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Option<Result<Frame<Bytes>, Infallible>>> {
        match self.get_mut() {
            Body::Full(b) => Poll::Ready(b.take().map(|b| Ok(Frame::data(b)))),
            Body::Boxed(b) => Pin::new(b).poll_frame(cx),
        }
    }

    fn is_end_stream(&self) -> bool {
        match self {
            Body::Full(b) => b.is_none(),
            Body::Boxed(b) => b.is_end_stream(),
        }
    }

    fn size_hint(&self) -> SizeHint {
        match self {
            Body::Full(Some(b)) => SizeHint::with_exact(b.len() as u64),
            Body::Full(None) => SizeHint::with_exact(0),
            Body::Boxed(b) => b.size_hint(),
        }
    }
}

pub type Resp = Response<Body>;

/// http.Error: plain text, nosniff, the message plus a newline.
pub fn error(code: u16, msg: &str) -> Resp {
    Response::builder()
        .status(code)
        .header("Content-Type", "text/plain; charset=utf-8")
        .header("X-Content-Type-Options", "nosniff")
        .body(Body::from(format!("{msg}\n")))
        .unwrap()
}

/// json.NewEncoder(w).Encode(v) with Content-Type application/json.
pub fn json<T: Serialize + ?Sized>(v: &T) -> Resp {
    let mut s = marshal(v);
    s.push('\n');
    Response::builder().status(200).header("Content-Type", "application/json").body(Body::from(s)).unwrap()
}

pub fn status(code: u16) -> Resp {
    Response::builder().status(code).body(Body::empty()).unwrap()
}

/// A request body read in full, at most limit bytes.
pub enum ReadErr {
    TooLarge,
    Other(String),
}

pub async fn read_body(body: Incoming, limit: usize) -> Result<Bytes, ReadErr> {
    match http_body_util::Limited::new(body, limit).collect().await {
        Ok(c) => Ok(c.to_bytes()),
        Err(e) if e.downcast_ref::<http_body_util::LengthLimitError>().is_some() => Err(ReadErr::TooLarge),
        Err(e) => Err(ReadErr::Other(e.to_string())),
    }
}

/// r.ContentLength as Go sees it: -1 when unknown (chunked), 0 without a body.
pub fn content_length(req: &Request<Incoming>) -> i64 {
    if let Some(v) = req.headers().get("content-length") {
        return v.to_str().ok().and_then(|s| s.trim().parse().ok()).unwrap_or(-1);
    }
    if req.headers().contains_key("transfer-encoding") { -1 } else { 0 }
}

/// The first value of a request header as a string.
pub fn header<'a>(h: &'a HeaderMap, name: &str) -> Option<&'a str> {
    h.get(name).and_then(|v| v.to_str().ok())
}

// --- client --------------------------------------------------------------------------

pub struct ClientResp {
    pub status: u16,
    pub headers: HeaderMap,
    pub body: Bytes,
}

/// A client failure, worded like Go's *url.Error: `Get "http://...": ...`.
#[derive(Debug, Clone)]
pub struct ClientErr {
    pub msg: String,
    pub timeout: bool,
}

impl std::fmt::Display for ClientErr {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.msg)
    }
}

fn url_op(method: &str) -> String {
    let lower = method.to_lowercase();
    let mut c = lower.chars();
    match c.next() {
        Some(f) => f.to_uppercase().collect::<String>() + c.as_str(),
        None => lower,
    }
}

/// Split http://host:port/path?q into (host:port for dialing, Host header, path?q).
fn split_url(url: &str) -> Result<(String, String, String), String> {
    let rest = if let Some(r) = url.strip_prefix("http://") {
        r
    } else if let Some((scheme, _)) = url.split_once("://") {
        return Err(format!("unsupported protocol scheme {}", crate::gofmt::go_quote(scheme)));
    } else {
        return Err(format!("unsupported protocol scheme {}", crate::gofmt::go_quote("")));
    };
    let (auth, path) = match rest.find(['/', '?']) {
        Some(i) if rest.as_bytes()[i] == b'/' => (&rest[..i], rest[i..].to_string()),
        Some(i) => (&rest[..i], format!("/{}", &rest[i..])),
        None => (rest, "/".to_string()),
    };
    let auth = auth.rsplit_once('@').map(|(_, h)| h).unwrap_or(auth);
    if auth.is_empty() {
        return Err("no Host in request URL".into());
    }
    let has_port = if auth.starts_with('[') { auth.contains("]:") } else { auth.contains(':') };
    let dial = if has_port { auth.to_string() } else { format!("{auth}:80") };
    Ok((dial, auth.to_string(), path))
}

/// One HTTP/1.1 request on a fresh connection. timeout bounds everything,
/// from dialing to the last body byte.
pub async fn request(
    method: &str,
    url: &str,
    headers: &[(&str, &str)],
    body: Option<Vec<u8>>,
    timeout: Option<Duration>,
) -> Result<ClientResp, ClientErr> {
    let fail = |m: String, timeout: bool| ClientErr {
        msg: format!("{} {}: {m}", url_op(method), crate::gofmt::go_quote(url)),
        timeout,
    };
    let fut = async {
        let (dial, host, path) = split_url(url).map_err(|m| fail(m, false))?;
        let stream = tokio::net::TcpStream::connect(&dial)
            .await
            .map_err(|e| fail(format!("dial tcp {dial}: connect: {}", errno_text(&e)), false))?;
        let _ = stream.set_nodelay(true);
        let (mut sender, conn) = hyper::client::conn::http1::handshake(TokioIo::new(stream))
            .await
            .map_err(|e| fail(e.to_string(), false))?;
        tokio::spawn(async move {
            let _ = conn.await;
        });
        let mut b = Request::builder().method(method).uri(path).header("Host", host).header("User-Agent", "peerq");
        for (k, v) in headers {
            b = b.header(*k, *v);
        }
        let has_body = body.is_some();
        let bytes = Bytes::from(body.unwrap_or_default());
        if has_body {
            b = b.header("Content-Length", bytes.len().to_string());
        }
        let req = b.body(http_body_util::Full::new(bytes)).map_err(|e| fail(e.to_string(), false))?;
        let resp = sender.send_request(req).await.map_err(|e| fail(e.to_string(), false))?;
        let status = resp.status().as_u16();
        let headers = resp.headers().clone();
        let body = resp.into_body().collect().await.map_err(|e| fail(e.to_string(), false))?.to_bytes();
        Ok(ClientResp { status, headers, body })
    };
    match timeout {
        None => fut.await,
        Some(d) if d.is_zero() => Err(fail("context deadline exceeded".into(), true)),
        Some(d) => match tokio::time::timeout(d, fut).await {
            Ok(r) => r,
            Err(_) => Err(fail("context deadline exceeded".into(), true)),
        },
    }
}

pub fn reason(code: u16) -> &'static str {
    StatusCode::from_u16(code).ok().and_then(|s| s.canonical_reason()).unwrap_or("")
}
