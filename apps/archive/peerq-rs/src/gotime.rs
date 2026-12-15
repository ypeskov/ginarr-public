//! Go's time semantics where they reach the wire or the user: a wall-clock
//! instant with Go's zero value (0001-01-01T00:00:00Z) and RFC 3339 JSON
//! encoding, and time.Duration as signed nanoseconds with Go's String and
//! ParseDuration formats.

use jiff::{SignedDuration, Timestamp, tz::TimeZone};
use serde::{Deserialize, Deserializer, Serialize, Serializer};
use std::fmt;

use crate::gofmt::go_quote;

/// Nanoseconds, like Go's time.Duration.
pub type Dur = i64;

pub const MICROSECOND: Dur = 1_000;
pub const MILLISECOND: Dur = 1_000_000;
pub const SECOND: Dur = 1_000_000_000;
pub const MINUTE: Dur = 60 * SECOND;
pub const HOUR: Dur = 60 * MINUTE;

/// A UTC instant. `Time::ZERO` is Go's zero time and sorts before any other.
#[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
pub struct Time(pub Timestamp);

impl Default for Time {
    fn default() -> Self {
        Time::ZERO
    }
}

impl Time {
    pub const ZERO: Time = Time(Timestamp::constant(-62_135_596_800, 0));

    pub fn now() -> Time {
        Time(Timestamp::now())
    }

    pub fn is_zero(&self) -> bool {
        *self == Time::ZERO
    }

    /// t + d, saturating at the ends of the representable range.
    pub fn add(self, d: Dur) -> Time {
        match self.0.checked_add(SignedDuration::from_nanos(d)) {
            Ok(t) => Time(t),
            Err(_) if d > 0 => Time(Timestamp::MAX),
            Err(_) => Time(Timestamp::MIN),
        }
    }

    /// self - other, saturating like Go's Time.Sub.
    pub fn sub(self, other: Time) -> Dur {
        let n = self.0.duration_since(other.0).as_nanos();
        n.clamp(i64::MIN as i128, i64::MAX as i128) as i64
    }

    pub fn before(self, o: Time) -> bool {
        self < o
    }

    pub fn after(self, o: Time) -> bool {
        self > o
    }

    /// time.Until(t).
    pub fn until(self) -> Dur {
        self.sub(Time::now())
    }

    pub fn from_unix(secs: i64, nanos: i32) -> Time {
        Time(Timestamp::new(secs, nanos).unwrap_or(Timestamp::MIN))
    }

    fn utc_fields(&self) -> jiff::civil::DateTime {
        TimeZone::UTC.to_datetime(self.0)
    }

    /// Go's time.RFC3339Nano in UTC: fractional seconds without trailing zeros.
    pub fn rfc3339_nano(&self) -> String {
        let d = self.utc_fields();
        let mut s = format!(
            "{:04}-{:02}-{:02}T{:02}:{:02}:{:02}",
            d.year(),
            d.month(),
            d.day(),
            d.hour(),
            d.minute(),
            d.second()
        );
        let ns = d.subsec_nanosecond();
        if ns != 0 {
            let f = format!("{ns:09}");
            s.push('.');
            s.push_str(f.trim_end_matches('0'));
        }
        s.push('Z');
        s
    }

    /// Go's time.RFC3339 in UTC.
    pub fn rfc3339(&self) -> String {
        let d = self.utc_fields();
        format!("{:04}-{:02}-{:02}T{:02}:{:02}:{:02}Z", d.year(), d.month(), d.day(), d.hour(), d.minute(), d.second())
    }

    /// The civil date in zone: (year, month, day).
    pub fn date_in(&self, tz: &TimeZone) -> (i16, i8, i8) {
        let d = tz.to_datetime(self.0);
        (d.year(), d.month(), d.day())
    }

    pub fn parse(s: &str) -> Result<Time, String> {
        s.parse::<Timestamp>().map(Time).map_err(|e| format!("parsing time {}: {e}", go_quote(s)))
    }
}

impl Serialize for Time {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        s.serialize_str(&self.rfc3339_nano())
    }
}

impl<'de> Deserialize<'de> for Time {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let s = String::deserialize(d)?;
        Time::parse(&s).map_err(serde::de::Error::custom)
    }
}

/// In MCP output schemas: an RFC 3339 string, as it is encoded.
impl schemars::JsonSchema for Time {
    fn schema_name() -> std::borrow::Cow<'static, str> {
        "Time".into()
    }
    fn inline_schema() -> bool {
        true
    }
    fn json_schema(_: &mut schemars::SchemaGenerator) -> schemars::Schema {
        schemars::json_schema!({"type": "string", "format": "date-time"})
    }
}

/// A Duration with Go's String() as Display.
pub struct GoDur(pub Dur);

impl fmt::Display for GoDur {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&fmt_dur(self.0))
    }
}

/// fmtFrac from Go's time package: the fraction of v/10^prec without
/// trailing zeros (and without the dot when it is zero), and v/10^prec.
fn fmt_frac(mut v: u64, prec: u32) -> (String, u64) {
    let mut digits = Vec::new();
    let mut print = false;
    for _ in 0..prec {
        let digit = (v % 10) as u8;
        print = print || digit != 0;
        if print {
            digits.push((b'0' + digit) as char);
        }
        v /= 10;
    }
    if print {
        digits.push('.');
    }
    digits.reverse();
    (digits.into_iter().collect(), v)
}

/// Go's time.Duration.String: "1h2m3.5s", "20m0s", "1.5ms", "0s".
pub fn fmt_dur(d: Dur) -> String {
    if d == 0 {
        return "0s".into();
    }
    let neg = d < 0;
    let u = d.unsigned_abs();
    let s = if u < SECOND as u64 {
        let (prec, unit) = if u < MICROSECOND as u64 {
            (0, "ns")
        } else if u < MILLISECOND as u64 {
            (3, "µs")
        } else {
            (6, "ms")
        };
        let (frac, ip) = fmt_frac(u, prec);
        format!("{ip}{frac}{unit}")
    } else {
        let (frac, mut v) = fmt_frac(u, 9);
        let secs = v % 60;
        v /= 60;
        let mut s = format!("{secs}{frac}s");
        if v > 0 {
            let m = v % 60;
            v /= 60;
            s = format!("{m}m{s}");
            if v > 0 {
                s = format!("{v}h{s}");
            }
        }
        s
    };
    if neg { format!("-{s}") } else { s }
}

/// Go's Duration.Round: half away from zero.
pub fn round_dur(d: Dur, m: Dur) -> Dur {
    if m <= 0 {
        return d;
    }
    let mut r = d % m;
    if d < 0 {
        r = -r;
        if r + r < m {
            return d + r;
        }
        let d1 = d.wrapping_sub(m).wrapping_add(r);
        if d1 < d {
            return d1;
        }
        return i64::MIN;
    }
    if r + r < m {
        return d - r;
    }
    let d1 = d.wrapping_add(m).wrapping_sub(r);
    if d1 > d {
        return d1;
    }
    i64::MAX
}

fn invalid(orig: &str) -> String {
    format!("time: invalid duration {}", go_quote(orig))
}

/// Go's time.ParseDuration: "300ms", "-1.5h", "2h45m", units ns us µs μs ms s m h.
pub fn parse_dur(orig: &str) -> Result<Dur, String> {
    const LIMIT: u64 = 1 << 63;
    let mut s = orig.as_bytes();
    let mut d: u64 = 0;
    let mut neg = false;
    if let Some(&c) = s.first()
        && (c == b'-' || c == b'+')
    {
        neg = c == b'-';
        s = &s[1..];
    }
    if s == b"0" {
        return Ok(0);
    }
    if s.is_empty() {
        return Err(invalid(orig));
    }
    while !s.is_empty() {
        if !(s[0] == b'.' || s[0].is_ascii_digit()) {
            return Err(invalid(orig));
        }
        // leadingInt
        let pl = s.len();
        let mut v: u64 = 0;
        let mut i = 0;
        while i < s.len() && s[i].is_ascii_digit() {
            if v > LIMIT / 10 {
                return Err(invalid(orig));
            }
            v = v * 10 + (s[i] - b'0') as u64;
            if v > LIMIT {
                return Err(invalid(orig));
            }
            i += 1;
        }
        s = &s[i..];
        let pre = pl != s.len();
        let mut post = false;
        let mut f: u64 = 0;
        let mut scale = 1.0f64;
        if !s.is_empty() && s[0] == b'.' {
            s = &s[1..];
            let pl = s.len();
            let mut overflow = false;
            let mut i = 0;
            while i < s.len() && s[i].is_ascii_digit() {
                if !overflow {
                    if f > (LIMIT - 1) / 10 {
                        overflow = true;
                    } else {
                        let y = f * 10 + (s[i] - b'0') as u64;
                        if y > LIMIT {
                            overflow = true;
                        } else {
                            f = y;
                            scale *= 10.0;
                        }
                    }
                }
                i += 1;
            }
            s = &s[i..];
            post = pl != s.len();
        }
        if !pre && !post {
            return Err(invalid(orig));
        }
        let mut i = 0;
        while i < s.len() && !(s[i] == b'.' || s[i].is_ascii_digit()) {
            i += 1;
        }
        if i == 0 {
            return Err(format!("time: missing unit in duration {}", go_quote(orig)));
        }
        let u = std::str::from_utf8(&s[..i]).unwrap_or("");
        s = &s[i..];
        let unit: u64 = match u {
            "ns" => 1,
            "us" | "µs" | "μs" => 1_000,
            "ms" => 1_000_000,
            "s" => 1_000_000_000,
            "m" => 60_000_000_000,
            "h" => 3_600_000_000_000,
            _ => {
                return Err(format!("time: unknown unit {} in duration {}", go_quote(u), go_quote(orig)));
            }
        };
        if v > LIMIT / unit {
            return Err(invalid(orig));
        }
        v *= unit;
        if f > 0 {
            v += (f as f64 * (unit as f64 / scale)) as u64;
            if v > LIMIT {
                return Err(invalid(orig));
            }
        }
        d += v;
        if d > LIMIT {
            return Err(invalid(orig));
        }
    }
    if neg {
        return Ok((d as i128).wrapping_neg() as i64);
    }
    if d > LIMIT - 1 {
        return Err(invalid(orig));
    }
    Ok(d as i64)
}
