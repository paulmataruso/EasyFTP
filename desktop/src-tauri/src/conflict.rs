// SPDX-License-Identifier: AGPL-3.0-only
//! Has the file changed on the server since it was opened? (spec 5.3 step 5)

use serde::{Deserialize, Serialize};

/// What the server said about the file when it was opened / last saved by us.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, Default)]
pub struct Version {
    pub modified_at: String,
    pub version_count: i64,
    pub sha256: Option<String>,
}

#[derive(Debug, PartialEq, Eq)]
pub enum Decision {
    /// Nobody else changed it: upload as a new version.
    Proceed,
    /// Someone else did: ask (default: save a copy).
    Conflict,
}

pub fn decide(opened: &Version, server: &Version) -> Decision {
    if let (Some(a), Some(b)) = (&opened.sha256, &server.sha256) {
        if a.eq_ignore_ascii_case(b) {
            return Decision::Proceed;
        }
        return Decision::Conflict;
    }
    if opened.version_count == server.version_count && opened.modified_at == server.modified_at {
        Decision::Proceed
    } else {
        Decision::Conflict
    }
}

/// `plan.dwg` + Dana -> `plan (Dana's copy).dwg`.
pub fn copy_name(name: &str, who: &str) -> String {
    let first: String = who.split_whitespace().next().unwrap_or("").chars().filter(|c| !c.is_control() && !"<>:\"/\\|?*".contains(*c)).collect();
    let label = if first.is_empty() { "my copy".to_string() } else { format!("{first}'s copy") };
    match name.rfind('.') {
        Some(i) if i > 0 => format!("{} ({}){}", &name[..i], label, &name[i..]),
        _ => format!("{name} ({label})"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn v(m: &str, c: i64, s: Option<&str>) -> Version {
        Version { modified_at: m.into(), version_count: c, sha256: s.map(Into::into) }
    }

    #[test]
    fn unchanged_proceeds() {
        assert_eq!(decide(&v("t1", 2, None), &v("t1", 2, None)), Decision::Proceed);
        assert_eq!(decide(&v("t1", 2, Some("AA")), &v("t9", 3, Some("aa"))), Decision::Proceed);
    }

    #[test]
    fn changed_conflicts() {
        assert_eq!(decide(&v("t1", 2, None), &v("t2", 2, None)), Decision::Conflict);
        assert_eq!(decide(&v("t1", 2, None), &v("t1", 3, None)), Decision::Conflict);
        assert_eq!(decide(&v("t1", 2, Some("aa")), &v("t1", 2, Some("bb"))), Decision::Conflict);
    }

    #[test]
    fn copy_names() {
        assert_eq!(copy_name("plan.dwg", "Dana Smith"), "plan (Dana's copy).dwg");
        assert_eq!(copy_name("a.b.pdf", ""), "a.b (my copy).pdf");
        assert_eq!(copy_name("noext", "Lee"), "noext (Lee's copy)");
        assert_eq!(copy_name("x.pdf", "A/B"), "x (AB's copy).pdf");
    }
}
