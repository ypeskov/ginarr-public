//! Small reimplementations of Go library behaviour that reaches files, the
//! wire or the terminal: strconv.Quote, encoding/json's output (HTML-safe
//! escaping, nil slices as null), path/filepath cleaning, os error texts and
//! log/slog's text handler.

use serde::{Deserialize, Deserializer, Serialize, Serializer};
use std::fmt::{self, Display, Write as _};
use std::io::Write as _;
use std::sync::Arc;

// --- strconv.Quote ---------------------------------------------------------------

/// Whether Go's strconv.IsPrint would call c printable. Exact for ASCII and
/// Latin-1; above that it treats format and separator code points as
/// non-printable and the rest as printable (unassigned ones included).
fn is_print(c: char) -> bool {
    let u = c as u32;
    if u < 0x20 || u == 0x7f || (0x80..0xa0).contains(&u) || u == 0xad {
        return false;
    }
    !matches!(u,
        0x0600..=0x0605 | 0x061c | 0x06dd | 0x070f | 0x180e | 0x200b..=0x200f |
        0x2028..=0x202e | 0x2060..=0x206f | 0xd800..=0xdfff | 0xfeff | 0xfff9..=0xfffb |
        0xe000..=0xf8ff | 0xf0000..=0x10ffff)
        && !(c.is_whitespace() && c != ' ')
}

/// Go's strconv.Quote (also fmt's %q for strings).
pub fn go_quote(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\u{7}' => out.push_str("\\a"),
            '\u{8}' => out.push_str("\\b"),
            '\u{c}' => out.push_str("\\f"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '\u{b}' => out.push_str("\\v"),
            c if is_print(c) => out.push(c),
            c if (c as u32) < 0x20 || c as u32 == 0x7f => {
                let _ = write!(out, "\\x{:02x}", c as u32);
            }
            c if (c as u32) < 0x10000 => {
                let _ = write!(out, "\\u{:04x}", c as u32);
            }
            c => {
                let _ = write!(out, "\\U{:08x}", c as u32);
            }
        }
    }
    out.push('"');
    out
}

/// fmt's %q for []string: ["a" "b"].
pub fn go_quote_list(items: &[String]) -> String {
    let q: Vec<String> = items.iter().map(|s| go_quote(s)).collect();
    format!("[{}]", q.join(" "))
}

/// fmt's %v for []string: [a b].
pub fn go_list(items: &[String]) -> String {
    format!("[{}]", items.join(" "))
}

// --- encoding/json output ----------------------------------------------------------

/// encoding/json escapes <, >, & and U+2028/U+2029 in strings. None of these
/// can occur outside a string in JSON text, so replacing them afterwards is
/// exact.
pub fn html_escape(s: String) -> String {
    if !s.contains(['<', '>', '&', '\u{2028}', '\u{2029}']) {
        return s;
    }
    let mut out = String::with_capacity(s.len() + 16);
    for c in s.chars() {
        match c {
            '<' => out.push_str("\\u003c"),
            '>' => out.push_str("\\u003e"),
            '&' => out.push_str("\\u0026"),
            '\u{2028}' => out.push_str("\\u2028"),
            '\u{2029}' => out.push_str("\\u2029"),
            c => out.push(c),
        }
    }
    out
}

/// json.Marshal.
pub fn marshal<T: Serialize + ?Sized>(v: &T) -> String {
    html_escape(serde_json::to_string(v).unwrap_or_else(|_| "null".into()))
}

/// json.MarshalIndent(v, "", "  ").
pub fn marshal_indent<T: Serialize + ?Sized>(v: &T) -> String {
    html_escape(serde_json::to_string_pretty(v).unwrap_or_else(|_| "null".into()))
}

/// json.Decoder.Decode: the first JSON value of b; anything after it is not read.
pub fn decode_first<T: for<'de> Deserialize<'de>>(b: &[u8]) -> Result<T, String> {
    let mut it = serde_json::Deserializer::from_slice(b).into_iter::<T>();
    match it.next() {
        None => Err("EOF".into()),
        Some(Ok(v)) => Ok(v),
        Some(Err(e)) => Err(go_json_err(&e, b, true)),
    }
}

/// encoding/json's wording for the common syntax errors; other serde
/// messages pass through. stream: a Decoder (truncation is "unexpected EOF").
pub fn go_json_err(e: &serde_json::Error, input: &[u8], stream: bool) -> String {
    if e.is_eof() {
        return if stream { "unexpected EOF".into() } else { "unexpected end of JSON input".into() };
    }
    if e.is_syntax() && e.to_string().starts_with("expected value") {
        // line/column are 1-based; find the offending byte
        let mut line = 1;
        let mut col = 0;
        for &c in input {
            if line == e.line() {
                col += 1;
                if col == e.column() {
                    let ch = if c.is_ascii_graphic() { (c as char).to_string() } else { format!("\\x{c:02x}") };
                    return format!("invalid character '{ch}' looking for beginning of value");
                }
            }
            if c == b'\n' {
                line += 1;
            }
        }
    }
    e.to_string()
}

/// A Vec that, like a nil Go slice, encodes as null when empty and accepts null.
pub mod nilvec {
    use super::*;
    pub fn serialize<S: Serializer, T: Serialize>(v: &[T], s: S) -> Result<S::Ok, S::Error> {
        if v.is_empty() { s.serialize_none() } else { v.serialize(s) }
    }
    pub fn deserialize<'de, D: Deserializer<'de>, T: Deserialize<'de>>(d: D) -> Result<Vec<T>, D::Error> {
        Ok(Option::<Vec<T>>::deserialize(d)?.unwrap_or_default())
    }
}

/// Go's json decoding of null into a field: the zero value.
pub fn nullable<'de, D: Deserializer<'de>, T: Deserialize<'de> + Default>(d: D) -> Result<T, D::Error> {
    Ok(Option::<T>::deserialize(d)?.unwrap_or_default())
}

pub fn is_false(b: &bool) -> bool {
    !*b
}

pub fn is_zero_i64(n: &i64) -> bool {
    *n == 0
}

// --- path/filepath -----------------------------------------------------------------

/// filepath.Clean for Unix paths.
pub fn clean(path: &str) -> String {
    if path.is_empty() {
        return ".".into();
    }
    let rooted = path.starts_with('/');
    let mut parts: Vec<&str> = Vec::new();
    for seg in path.split('/') {
        match seg {
            "" | "." => {}
            ".." => {
                if parts.last().is_some_and(|p| *p != "..") {
                    parts.pop();
                } else if !rooted {
                    parts.push("..");
                }
            }
            s => parts.push(s),
        }
    }
    let body = parts.join("/");
    match (rooted, body.is_empty()) {
        (true, _) => format!("/{body}"),
        (false, true) => ".".into(),
        (false, false) => body,
    }
}

/// filepath.Join.
pub fn join(elems: &[&str]) -> String {
    let parts: Vec<&str> = elems.iter().copied().filter(|e| !e.is_empty()).collect();
    if parts.is_empty() {
        return String::new();
    }
    clean(&parts.join("/"))
}

/// filepath.Base.
pub fn base(path: &str) -> String {
    if path.is_empty() {
        return ".".into();
    }
    let p = path.trim_end_matches('/');
    if p.is_empty() {
        return "/".into();
    }
    p.rsplit('/').next().unwrap_or(p).to_string()
}

/// filepath.Dir.
pub fn dir(path: &str) -> String {
    let i = path.rfind('/').map(|i| i + 1).unwrap_or(0);
    clean(&path[..i])
}

/// expandHome: "~" and "~/x" relative to $HOME, cleaned like filepath.Join.
pub fn expand_home(p: &str) -> String {
    if (p == "~" || p.starts_with("~/"))
        && let Some(h) = std::env::var_os("HOME").filter(|h| !h.is_empty())
    {
        return join(&[&h.to_string_lossy(), &p[1..]]);
    }
    p.to_string()
}

// --- os errors ----------------------------------------------------------------------

/// The text Go's syscall.Errno gives: glibc's message with a lowercase first letter.
pub fn errno_text(e: &std::io::Error) -> String {
    match e.raw_os_error() {
        Some(n) => {
            let s = std::io::Error::from_raw_os_error(n).to_string();
            let s = match s.rfind(" (os error ") {
                Some(i) => s[..i].to_string(),
                None => s,
            };
            let mut c = s.chars();
            match c.next() {
                Some(f) => f.to_lowercase().collect::<String>() + c.as_str(),
                None => s,
            }
        }
        None => e.to_string(),
    }
}

/// os.PathError's text: "open /x: no such file or directory".
pub fn path_err(op: &str, path: &str, e: &std::io::Error) -> String {
    format!("{op} {path}: {}", errno_text(e))
}

pub fn is_not_exist(e: &std::io::Error) -> bool {
    e.kind() == std::io::ErrorKind::NotFound
}

// --- net/url ------------------------------------------------------------------------

/// url.QueryEscape.
pub fn query_escape(s: &str) -> String {
    let mut out = String::new();
    for &b in s.as_bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => out.push(b as char),
            b' ' => out.push('+'),
            _ => {
                let _ = write!(out, "%{b:02X}");
            }
        }
    }
    out
}

fn unhex(c: u8) -> Option<u8> {
    match c {
        b'0'..=b'9' => Some(c - b'0'),
        b'a'..=b'f' => Some(c - b'a' + 10),
        b'A'..=b'F' => Some(c - b'A' + 10),
        _ => None,
    }
}

/// url.QueryUnescape.
pub fn query_unescape(s: &str) -> Option<String> {
    let b = s.as_bytes();
    let mut out = Vec::with_capacity(b.len());
    let mut i = 0;
    while i < b.len() {
        match b[i] {
            b'%' => {
                let h = unhex(*b.get(i + 1)?)?;
                let l = unhex(*b.get(i + 2)?)?;
                out.push(h << 4 | l);
                i += 3;
            }
            b'+' => {
                out.push(b' ');
                i += 1;
            }
            c => {
                out.push(c);
                i += 1;
            }
        }
    }
    Some(String::from_utf8_lossy(&out).into_owned())
}

/// url.ParseQuery as used by Request.URL.Query(): bad pairs are dropped.
pub struct Query(Vec<(String, String)>);

impl Query {
    pub fn parse(raw: &str) -> Query {
        let mut v = Vec::new();
        for pair in raw.split('&') {
            if pair.is_empty() || pair.contains(';') {
                continue;
            }
            let (k, val) = pair.split_once('=').unwrap_or((pair, ""));
            if let (Some(k), Some(val)) = (query_unescape(k), query_unescape(val)) {
                v.push((k, val));
            }
        }
        Query(v)
    }

    /// Values.Get: the first value, or "".
    pub fn get(&self, k: &str) -> &str {
        self.0.iter().find(|(key, _)| key == k).map(|(_, v)| v.as_str()).unwrap_or("")
    }
}

// --- log/slog text handler ------------------------------------------------------------

/// slog's needsQuoting.
fn needs_quoting(s: &str) -> bool {
    if s.is_empty() {
        return true;
    }
    for c in s.chars() {
        if c.is_ascii() {
            let b = c as u8;
            if b != b'\\' && (b == b' ' || b == b'=' || b == b'"' || b < 0x20 || b == 0x7f) {
                return true;
            }
        } else if c == '\u{fffd}' || c.is_whitespace() || !is_print(c) {
            return true;
        }
    }
    false
}

fn slog_value(s: &str) -> String {
    if needs_quoting(s) { go_quote(s) } else { s.to_string() }
}

type Sink = Arc<dyn Fn(&str) + Send + Sync>;

/// A logger that writes slog.TextHandler lines to stderr:
/// time=2026-10-22T13:55:01.534Z level=INFO msg=serving listen=127.0.0.1:7477
#[derive(Clone)]
pub struct Logger {
    attrs: String,
    sink: Option<Sink>,
}

impl Logger {
    pub fn stderr() -> Logger {
        Logger {
            attrs: String::new(),
            sink: Some(Arc::new(|line: &str| {
                let _ = std::io::stderr().lock().write_all(line.as_bytes());
            })),
        }
    }

    pub fn discard() -> Logger {
        Logger { attrs: String::new(), sink: None }
    }

    /// A logger that hands each line to f (tests).
    pub fn to(f: impl Fn(&str) + Send + Sync + 'static) -> Logger {
        Logger { attrs: String::new(), sink: Some(Arc::new(f)) }
    }

    /// slog.Logger.With.
    pub fn with(&self, k: &str, v: impl Display) -> Logger {
        let mut l = self.clone();
        let _ = write!(l.attrs, " {}={}", slog_value(k), slog_value(&v.to_string()));
        l
    }

    fn emit(&self, level: &str, msg: &str, kv: &[(&str, &dyn Display)]) {
        let Some(sink) = &self.sink else { return };
        let now = jiff::Zoned::now();
        let off = now.offset().seconds();
        let zone = if off == 0 {
            "Z".to_string()
        } else {
            let a = off.abs();
            format!("{}{:02}:{:02}", if off < 0 { '-' } else { '+' }, a / 3600, a % 3600 / 60)
        };
        let mut line = format!(
            "time={:04}-{:02}-{:02}T{:02}:{:02}:{:02}.{:03}{zone} level={level} msg={}{}",
            now.year(),
            now.month(),
            now.day(),
            now.hour(),
            now.minute(),
            now.second(),
            now.subsec_nanosecond() / 1_000_000,
            slog_value(msg),
            self.attrs
        );
        for (k, v) in kv {
            let _ = write!(line, " {}={}", slog_value(k), slog_value(&v.to_string()));
        }
        line.push('\n');
        sink(&line);
    }

    pub fn info(&self, msg: &str, kv: &[(&str, &dyn Display)]) {
        self.emit("INFO", msg, kv)
    }

    pub fn warn(&self, msg: &str, kv: &[(&str, &dyn Display)]) {
        self.emit("WARN", msg, kv)
    }

    pub fn error(&self, msg: &str, kv: &[(&str, &dyn Display)]) {
        self.emit("ERROR", msg, kv)
    }
}

/// Display adaptor for values computed on the fly.
pub struct D<F: Fn(&mut fmt::Formatter<'_>) -> fmt::Result>(pub F);

impl<F: Fn(&mut fmt::Formatter<'_>) -> fmt::Result> Display for D<F> {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        (self.0)(f)
    }
}

/// Write to stdout, ignoring a closed pipe.
pub fn out(s: &str) {
    let _ = std::io::stdout().lock().write_all(s.as_bytes());
}

/// Write to stderr.
pub fn err_out(s: &str) {
    let _ = std::io::stderr().lock().write_all(s.as_bytes());
}

// --- crypto/rand ----------------------------------------------------------------------

thread_local! {
    /// Tests can replace crypto/rand's source, as the Go tests swap rand.Reader.
    static TEST_RAND: std::cell::RefCell<Option<std::collections::VecDeque<u8>>> = const { std::cell::RefCell::new(None) };
}

/// crypto/rand.Read.
pub fn rand_fill(buf: &mut [u8]) {
    let taken = TEST_RAND.with(|r| {
        let mut r = r.borrow_mut();
        let q = r.as_mut()?;
        for b in buf.iter_mut() {
            *b = q.pop_front().expect("test rand source exhausted");
        }
        Some(())
    });
    if taken.is_none() {
        getrandom::fill(buf).expect("getrandom");
    }
}

/// Replace (Some) or restore (None) the random source for this thread.
pub fn set_test_rand(bytes: Option<Vec<u8>>) {
    TEST_RAND.with(|r| *r.borrow_mut() = bytes.map(Into::into));
}

pub fn hex(b: &[u8]) -> String {
    let mut s = String::with_capacity(b.len() * 2);
    for x in b {
        let _ = write!(s, "{x:02x}");
    }
    s
}

/// A uniform float in [0, 1), for jitter (math/rand's Float64).
pub fn rand_float() -> f64 {
    let mut b = [0u8; 8];
    getrandom::fill(&mut b).expect("getrandom");
    (u64::from_le_bytes(b) >> 11) as f64 / (1u64 << 53) as f64
}

/// Resolves once the cancel flag is true (Go's <-ctx.Done()).
pub async fn cancelled(rx: &mut tokio::sync::watch::Receiver<bool>) {
    let _ = rx.wait_for(|c| *c).await;
}

static CANCEL_CAUSE: std::sync::OnceLock<&'static str> = std::sync::OnceLock::new();

/// Record why the process context was cancelled (signal.NotifyContext's cause).
pub fn set_cancel_cause(c: &'static str) {
    let _ = CANCEL_CAUSE.set(c);
}

/// context.Cause of the cancelled process context.
pub fn cancel_cause() -> &'static str {
    CANCEL_CAUSE.get().copied().unwrap_or("context canceled")
}
