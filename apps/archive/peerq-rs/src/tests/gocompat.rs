//! Checks of the Go-compatibility helpers against values Go produces.

use crate::flag::FlagSet;
use crate::gofmt::{clean, go_quote, marshal};
use crate::gotime::{HOUR, MILLISECOND, MINUTE, SECOND, Time, fmt_dur, parse_dur, round_dur};

#[test]
fn durations_like_go() {
    for (d, s) in [
        (0, "0s"),
        (1, "1ns"),
        (1500, "1.5µs"),
        (1_500_000, "1.5ms"),
        (20 * SECOND, "20s"),
        (20 * MINUTE, "20m0s"),
        (HOUR + 3 * MINUTE + 30 * SECOND, "1h3m30s"),
        (19_999_873_211, "19.999873211s"),
        (-90 * SECOND, "-1m30s"),
    ] {
        assert_eq!(fmt_dur(d), s);
    }
    for (s, d) in [
        ("30m", 30 * MINUTE),
        ("1.5h", 90 * MINUTE),
        ("50ms", 50 * MILLISECOND),
        ("-2s", -2 * SECOND),
        ("0", 0),
        ("1h2m3s", 3723 * SECOND),
    ] {
        assert_eq!(parse_dur(s).unwrap(), d, "{s}");
    }
    assert_eq!(parse_dur("zz").unwrap_err(), r#"time: invalid duration "zz""#);
    assert_eq!(parse_dur("5").unwrap_err(), r#"time: missing unit in duration "5""#);
    assert_eq!(parse_dur("5x").unwrap_err(), r#"time: unknown unit "x" in duration "5x""#);
    assert_eq!(round_dur(1_499 * MILLISECOND, SECOND), SECOND);
    assert_eq!(round_dur(1_500 * MILLISECOND, SECOND), 2 * SECOND);
}

#[test]
fn times_like_go() {
    assert_eq!(Time::ZERO.rfc3339_nano(), "0001-01-01T00:00:00Z");
    let t = Time::parse("2026-10-22T13:55:19.128668801Z").unwrap();
    assert_eq!(t.rfc3339_nano(), "2026-10-22T13:55:19.128668801Z");
    assert_eq!(Time::parse("2026-10-22T13:55:19.5Z").unwrap().rfc3339_nano(), "2026-10-22T13:55:19.5Z");
    assert_eq!(Time::parse("2026-10-22T16:55:19+03:00").unwrap().rfc3339(), "2026-10-22T13:55:19Z");
    assert!(Time::ZERO < t && Time::default().is_zero());
}

#[test]
fn quoting_and_json_like_go() {
    let ls = '\u{2028}';
    assert_eq!(go_quote(&format!("a\"b\\c\n\u{1}é{ls}")), "\"a\\\"b\\\\c\\n\\x01é\\u2028\"");
    assert_eq!(marshal(&format!("<a&b>{ls}")), "\"\\u003ca\\u0026b\\u003e\\u2028\"");
    assert_eq!(clean("/a//b/./c/../"), "/a/b");
    assert_eq!(clean("a/../.."), "..");
}

#[test]
fn flags_like_go() {
    let mut fs = FlagSet::new("wait");
    fs.int("after-seq", 1, "only messages after this seq");
    fs.duration("timeout", 30 * MINUTE, "give up after");
    fs.parse(&["-after-seq=3".into(), "--timeout".into(), "1m".into(), "rest".into(), "-x".into()]).unwrap();
    assert_eq!(
        (fs.i("after-seq"), fs.dur("timeout"), fs.args().to_vec()),
        (3, MINUTE, vec!["rest".to_string(), "-x".to_string()])
    );
    let mut fs = FlagSet::new("t");
    fs.int("n", 0, "n");
    assert_eq!(fs.parse(&["-n".into(), "0x1F".into()]), Ok(()));
    assert_eq!(fs.i("n"), 31);
}
