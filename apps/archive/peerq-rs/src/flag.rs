//! Go's flag package, as far as peerq uses it: -name value, -name=value,
//! --name, "--" to stop, parsing stops at the first non-flag, the same error
//! messages, and Usage / PrintDefaults output on errors and -h.

use crate::gofmt::{err_out, go_quote};
use crate::gotime::{Dur, fmt_dur, parse_dur};

#[derive(Clone, Debug)]
enum Val {
    Str(String),
    Int(i64),
    Dur(Dur),
}

impl Val {
    fn text(&self) -> String {
        match self {
            Val::Str(s) => s.clone(),
            Val::Int(n) => n.to_string(),
            Val::Dur(d) => fmt_dur(*d),
        }
    }
    fn type_name(&self) -> &'static str {
        match self {
            Val::Str(_) => "string",
            Val::Int(_) => "int",
            Val::Dur(_) => "duration",
        }
    }
    fn is_zero(&self) -> bool {
        match self {
            Val::Str(s) => s.is_empty(),
            Val::Int(n) => *n == 0,
            Val::Dur(d) => *d == 0,
        }
    }
}

struct Flag {
    name: &'static str,
    usage: &'static str,
    default: Val,
    value: Val,
}

pub struct FlagSet {
    name: String,
    flags: Vec<Flag>,
    args: Vec<String>,
}

/// What Parse returned: the message is already printed, with the usage.
#[derive(Debug, Clone, PartialEq)]
pub struct ParseError(pub String);

impl std::fmt::Display for ParseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.0)
    }
}

/// strconv.ParseInt(s, 0, 64), with flag's error words.
fn parse_int(s: &str) -> Result<i64, &'static str> {
    let (neg, body) = match s.as_bytes().first() {
        Some(b'-') => (true, &s[1..]),
        Some(b'+') => (false, &s[1..]),
        _ => (false, s),
    };
    let lower = body.to_ascii_lowercase();
    let (base, digits, prefixed) = if let Some(r) = lower.strip_prefix("0x") {
        (16, r.to_string(), true)
    } else if let Some(r) = lower.strip_prefix("0o") {
        (8, r.to_string(), true)
    } else if let Some(r) = lower.strip_prefix("0b") {
        (2, r.to_string(), true)
    } else if lower.len() > 1 && lower.starts_with('0') {
        (8, lower[1..].to_string(), true)
    } else {
        (10, lower.clone(), false)
    };
    if digits.is_empty()
        || digits.starts_with('_')
        || digits.ends_with('_')
        || digits.contains("__")
        || (!prefixed && digits.contains('_'))
    {
        return Err("parse error");
    }
    let digits: String = digits.chars().filter(|c| *c != '_').collect();
    let u = u64::from_str_radix(&digits, base).map_err(|e| match e.kind() {
        std::num::IntErrorKind::PosOverflow => "value out of range",
        _ => "parse error",
    })?;
    if neg {
        if u > 1 << 63 {
            return Err("value out of range");
        }
        Ok((u as i128).wrapping_neg() as i64)
    } else if u > i64::MAX as u64 {
        Err("value out of range")
    } else {
        Ok(u as i64)
    }
}

impl FlagSet {
    pub fn new(name: &str) -> FlagSet {
        FlagSet { name: name.into(), flags: Vec::new(), args: Vec::new() }
    }

    pub fn name(&self) -> &str {
        &self.name
    }

    fn add(&mut self, name: &'static str, v: Val, usage: &'static str) {
        self.flags.push(Flag { name, usage, default: v.clone(), value: v });
    }

    pub fn string(&mut self, name: &'static str, def: &str, usage: &'static str) {
        self.add(name, Val::Str(def.into()), usage)
    }

    pub fn int(&mut self, name: &'static str, def: i64, usage: &'static str) {
        self.add(name, Val::Int(def), usage)
    }

    pub fn duration(&mut self, name: &'static str, def: Dur, usage: &'static str) {
        self.add(name, Val::Dur(def), usage)
    }

    fn get(&self, name: &str) -> &Val {
        &self.flags.iter().find(|f| f.name == name).expect("flag defined").value
    }

    pub fn str(&self, name: &str) -> String {
        match self.get(name) {
            Val::Str(s) => s.clone(),
            v => v.text(),
        }
    }

    pub fn i(&self, name: &str) -> i64 {
        match self.get(name) {
            Val::Int(n) => *n,
            _ => 0,
        }
    }

    pub fn dur(&self, name: &str) -> Dur {
        match self.get(name) {
            Val::Dur(d) => *d,
            _ => 0,
        }
    }

    /// The arguments left after the flags.
    pub fn args(&self) -> &[String] {
        &self.args
    }

    /// FlagSet.Usage's default: "Usage of <name>:" and PrintDefaults.
    pub fn usage(&self) {
        let mut out = format!("Usage of {}:\n", self.name);
        let mut flags: Vec<&Flag> = self.flags.iter().collect();
        flags.sort_by_key(|f| f.name);
        for f in flags {
            let mut b = format!("  -{}", f.name);
            b.push(' ');
            b.push_str(f.default.type_name());
            if b.len() <= 4 {
                b.push('\t');
            } else {
                b.push_str("\n    \t");
            }
            b.push_str(&f.usage.replace('\n', "\n    \t"));
            if !f.default.is_zero() {
                match &f.default {
                    Val::Str(s) => b.push_str(&format!(" (default {})", go_quote(s))),
                    v => b.push_str(&format!(" (default {})", v.text())),
                }
            }
            out.push_str(&b);
            out.push('\n');
        }
        err_out(&out);
    }

    fn fail(&self, msg: String) -> ParseError {
        err_out(&format!("{msg}\n"));
        self.usage();
        ParseError(msg)
    }

    /// FlagSet.Parse with ContinueOnError.
    pub fn parse(&mut self, args: &[String]) -> Result<(), ParseError> {
        let mut args: Vec<String> = args.to_vec();
        while let Some(s) = args.first().cloned() {
            let b = s.as_bytes();
            if b.len() < 2 || b[0] != b'-' {
                break;
            }
            let mut minuses = 1;
            if b[1] == b'-' {
                minuses = 2;
                if b.len() == 2 {
                    args.remove(0);
                    break;
                }
            }
            let mut name = s[minuses..].to_string();
            if name.is_empty() || name.starts_with('-') || name.starts_with('=') {
                return Err(self.fail(format!("bad flag syntax: {s}")));
            }
            args.remove(0);
            let mut value: Option<String> = None;
            // Bytes, as Go's loop: name[1..] would split a multi-byte first character.
            if let Some(i) = name.bytes().skip(1).position(|c| c == b'=').map(|i| i + 1) {
                value = Some(name[i + 1..].to_string());
                name.truncate(i);
            }
            let Some(idx) = self.flags.iter().position(|f| f.name == name) else {
                if name == "help" || name == "h" {
                    self.usage();
                    return Err(ParseError("flag: help requested".into()));
                }
                return Err(self.fail(format!("flag provided but not defined: -{name}")));
            };
            if value.is_none() && !args.is_empty() {
                value = Some(args.remove(0));
            }
            let Some(value) = value else {
                return Err(self.fail(format!("flag needs an argument: -{name}")));
            };
            let set = match &self.flags[idx].value {
                Val::Str(_) => Ok(Val::Str(value.clone())),
                Val::Int(_) => parse_int(&value).map(Val::Int),
                Val::Dur(_) => parse_dur(&value).map(Val::Dur).map_err(|_| "parse error"),
            };
            match set {
                Ok(v) => self.flags[idx].value = v,
                Err(why) => {
                    return Err(self.fail(format!("invalid value {} for flag -{name}: {why}", go_quote(&value))));
                }
            }
        }
        self.args = args;
        Ok(())
    }
}
