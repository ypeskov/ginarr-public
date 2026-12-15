//! serve.json, worker.json and the client's URL and token.

use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;

use crate::gofmt::{expand_home, hex, is_not_exist, nullable, path_err, rand_fill};
use crate::gotime::{Dur, MINUTE, fmt_dur, parse_dur};
use crate::store::Limits;

pub const DEFAULT_URL: &str = "http://127.0.0.1:7477";

#[derive(Deserialize, Serialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Participant {
    /// SHA-256 of the bearer token, hex. The token itself never sits in the
    /// server config.
    #[serde(deserialize_with = "nullable")]
    pub token_sha256: String,
    /// Worker participants get a job for every message addressed to them.
    #[serde(deserialize_with = "nullable")]
    pub worker: bool,
}

#[derive(Deserialize, Serialize, Default, Clone, Debug)]
#[serde(default)]
pub struct LimitsConfig {
    #[serde(deserialize_with = "nullable")]
    pub max_messages_per_thread: i64,
    #[serde(deserialize_with = "nullable")]
    pub max_new_threads_per_day: i64,
    #[serde(deserialize_with = "nullable")]
    pub max_body_bytes: i64,
    #[serde(deserialize_with = "nullable")]
    pub max_attempts: i64,
    #[serde(deserialize_with = "nullable")]
    pub lease: String,
    #[serde(deserialize_with = "nullable")]
    pub day_zone: String,
    /// Negative: no window.
    #[serde(deserialize_with = "nullable")]
    pub max_starts_per_hour: i64,
}

#[derive(Deserialize, Serialize, Clone, Debug)]
#[serde(default)]
pub struct ServeConfig {
    #[serde(deserialize_with = "nullable")]
    pub listen: String,
    #[serde(deserialize_with = "nullable")]
    pub data: String,
    #[serde(deserialize_with = "nullable")]
    pub participants: BTreeMap<String, Participant>,
    #[serde(deserialize_with = "nullable")]
    pub limits: LimitsConfig,
}

impl Default for ServeConfig {
    fn default() -> Self {
        ServeConfig {
            listen: "127.0.0.1:7477".into(),
            data: "~/.local/share/peerq".into(),
            participants: BTreeMap::new(),
            limits: LimitsConfig::default(),
        }
    }
}

impl ServeConfig {
    pub fn limits(&self) -> Result<Limits, String> {
        let mut l = Limits::default();
        let c = &self.limits;
        if c.max_messages_per_thread > 0 {
            l.max_messages_per_thread = c.max_messages_per_thread;
        }
        if c.max_new_threads_per_day > 0 {
            l.max_new_threads_per_day = c.max_new_threads_per_day;
        }
        if c.max_body_bytes > 0 {
            l.max_body_bytes = c.max_body_bytes;
        }
        if c.max_attempts > 0 {
            l.max_attempts = c.max_attempts;
        }
        if !c.lease.is_empty() {
            let d = parse_dur(&c.lease).map_err(|e| format!("limits.lease: {e}"))?;
            if d < 5 * MINUTE {
                // the worker keeps 3 minutes of it to stop and report
                return Err(format!("limits.lease: {} is under 5m", fmt_dur(d)));
            }
            l.lease = d;
        }
        if c.max_starts_per_hour != 0 {
            l.max_starts_per_hour = c.max_starts_per_hour.max(0);
        }
        if !c.day_zone.is_empty() {
            l.day_zone = c.day_zone.clone();
        }
        Ok(l)
    }

    /// identify maps a bearer token to a participant name in constant time.
    pub fn identify(&self, token: &str) -> Option<String> {
        let got = hex(&Sha256::digest(token.as_bytes()));
        let mut found = None;
        for (n, p) in &self.participants {
            if ct_eq(got.as_bytes(), p.token_sha256.to_lowercase().as_bytes()) {
                found = Some(n.clone());
            }
        }
        found
    }
}

/// subtle.ConstantTimeCompare.
fn ct_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    a.iter().zip(b).fold(0u8, |acc, (x, y)| acc | (x ^ y)) == 0
}

/// Read failure of a config file: the Go error text, and whether it is "not exist".
pub struct LoadErr {
    pub msg: String,
    pub not_exist: bool,
}

/// Fill v from the JSON file at path, keeping its defaults for absent fields.
pub fn load_json<T: for<'de> Deserialize<'de> + Serialize + Default>(path: &str) -> Result<T, LoadErr> {
    let full = expand_home(path);
    let b =
        std::fs::read(&full).map_err(|e| LoadErr { msg: path_err("open", &full, &e), not_exist: is_not_exist(&e) })?;
    from_json_go(&b).map_err(|e| LoadErr { msg: format!("{path}: {e}"), not_exist: false })
}

/// json.Unmarshal into a value that holds T's defaults: a null leaves a
/// scalar or struct field as it was (here: the default) and empties a slice
/// or map (Go sets those to nil). Absent fields keep their defaults too.
pub fn from_json_go<T: for<'de> Deserialize<'de> + Serialize + Default>(b: &[u8]) -> Result<T, serde_json::Error> {
    let mut v: Value = serde_json::from_slice(b)?;
    let defaults = serde_json::to_value(T::default())?;
    keep_defaults(&mut v, &defaults);
    serde_json::from_value(v)
}

fn keep_defaults(v: &mut Value, defaults: &Value) {
    let (Value::Object(m), Value::Object(d)) = (v, defaults) else { return };
    for (k, x) in m.iter_mut() {
        let Some(dx) = d.get(k) else { continue };
        match (&*x, dx) {
            // null into a slice: nil, which the field's nullable reads as empty
            (Value::Null, Value::Array(_)) => {}
            (Value::Null, _) => *x = dx.clone(),
            (Value::Object(_), Value::Object(_)) => keep_defaults(x, dx),
            _ => {}
        }
    }
}

pub fn load_serve_config(path: &str) -> Result<ServeConfig, String> {
    let mut c: ServeConfig = load_json(path).map_err(|e| e.msg)?;
    c.data = expand_home(&c.data);
    if !c.listen.starts_with("127.0.0.1:") && !c.listen.starts_with("[::1]:") {
        return Err(format!("listen {}: loopback only", crate::gofmt::go_quote(&c.listen)));
    }
    if c.participants.len() < 2 {
        return Err(format!("{path}: need at least two participants"));
    }
    for (name, p) in &c.participants {
        if p.token_sha256.len() != 64 {
            return Err(format!("participant {}: token_sha256 must be 64 hex chars", crate::gofmt::go_quote(name)));
        }
    }
    Ok(c)
}

/// Client side: where the server is and which token to present.
#[derive(Clone, Debug)]
pub struct ClientConfig {
    pub url: String,
    pub token: String,
}

pub fn load_client_config() -> Result<ClientConfig, String> {
    let mut url = std::env::var("PEERQ_URL").unwrap_or_default();
    if url.is_empty() {
        url = DEFAULT_URL.into();
    }
    if let Ok(t) = std::env::var("PEERQ_TOKEN")
        && !t.is_empty()
    {
        return Ok(ClientConfig { url, token: t });
    }
    let mut path = std::env::var("PEERQ_TOKEN_FILE").unwrap_or_default();
    if path.is_empty() {
        path = "~/.config/peerq/token".into();
    }
    let full = expand_home(&path);
    let b = std::fs::read(&full)
        .map_err(|e| format!("token: {} (set PEERQ_TOKEN or PEERQ_TOKEN_FILE)", path_err("open", &full, &e)))?;
    Ok(ClientConfig { url, token: String::from_utf8_lossy(&b).trim().to_string() })
}

/// A new random token and its SHA-256.
pub fn new_token() -> (String, String) {
    let mut b = [0u8; 32];
    rand_fill(&mut b);
    let token = hex(&b);
    let sum = hex(&Sha256::digest(token.as_bytes()));
    (token, sum)
}

pub fn sha256_hex(s: &str) -> String {
    hex(&Sha256::digest(s.as_bytes()))
}

/// Duration of a config string, e.g. the worker timeout.
pub fn duration(s: &str) -> Result<Dur, String> {
    parse_dur(s)
}
