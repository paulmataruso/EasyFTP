// SPDX-License-Identifier: AGPL-3.0-only
//! Maps what the portal answered to what the person sees (spec 5.3 step 7).

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum State {
    Watching,
    Uploading,
    Scanning,
    Saved,
    Conflict,
    NeedsSignin,
    Blocked,
    Error,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Retry {
    /// Keep the save queued and try again automatically (network down, server busy).
    Auto,
    /// Wait for the person (sign in, or the portal's rules must change).
    Manual,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Outcome {
    pub state: State,
    pub message: String,
    pub retry: Retry,
}

/// A failed HTTP exchange: status 0 means the connection itself failed.
pub fn map_failure(status: u16, code: Option<&str>, detail: Option<&str>) -> Outcome {
    let detail = detail.filter(|d| !d.trim().is_empty());
    let with = |fallback: &str| detail.map(str::to_string).unwrap_or_else(|| fallback.to_string());
    let o = |state, message: String, retry| Outcome { state, message, retry };
    match (status, code.unwrap_or("")) {
        (0, _) => o(State::Error, "The connection to the portal was lost. Your changes are kept and will be sent when it is back.".into(), Retry::Auto),
        (401, _) => o(State::NeedsSignin, "You are signed out. Sign in to the portal again and your changes will be sent.".into(), Retry::Auto),
        (403, "password_change_required") => o(State::NeedsSignin, "Change your password in the portal, then your changes will be sent.".into(), Retry::Auto),
        (403, _) | (404, _) => o(
            State::Blocked,
            "You can no longer save to this file: it was removed, the project is archived, or your access changed. Your local copy is kept. Use Save a copy as\u{2026} to keep your work.".into(),
            Retry::Manual,
        ),
        (409, "scan_pending") => o(State::Scanning, "Saved. The portal is checking it for viruses.".into(), Retry::Auto),
        (409, "quota_exceeded") => o(State::Error, with("This project is out of space. Ask your administrator to free some, then retry."), Retry::Manual),
        (409, _) => o(State::Error, with("The portal could not accept this change because of a conflict."), Retry::Manual),
        (413, _) => o(State::Error, with("This file is larger than the portal allows."), Retry::Manual),
        (415, _) => o(State::Error, with("The portal does not accept this type of file."), Retry::Manual),
        (507, _) => o(State::Error, with("The portal is out of storage space. Tell your administrator, then retry."), Retry::Manual),
        (400, _) | (422, _) => o(State::Error, with("The portal rejected this file."), Retry::Manual),
        (429, _) => o(State::Error, "The portal is busy. Your changes will be sent shortly.".into(), Retry::Auto),
        (s, _) if s >= 500 => o(State::Error, "The portal had a problem. Your changes are kept and will be retried.".into(), Retry::Auto),
        _ => o(State::Error, with("The save failed."), Retry::Manual),
    }
}

/// A problem+json body, as the portal sends it.
#[derive(Debug, Default, Clone, Deserialize)]
pub struct Problem {
    pub code: Option<String>,
    pub detail: Option<String>,
    pub title: Option<String>,
}

pub fn parse_problem(body: &str) -> Problem {
    serde_json::from_str(body).unwrap_or_default()
}

/// Plain-language message for failures that happen while opening a file (not saving).
pub fn open_failure_message(status: u16, p: &Problem) -> String {
    match status {
        0 => "Could not reach the portal. Check your connection and try again.".into(),
        401 => "You are signed out. Sign in to the portal and try again.".into(),
        403 | 404 => "That file is not available to you any more.".into(),
        409 => match p.code.as_deref() {
            Some("scan_pending") => "This file is still being checked for viruses. Try again in a moment.".into(),
            Some("scan_error") => "This file could not be virus-checked, so it can't be opened.".into(),
            Some("quarantined") => "This file was blocked by the virus check.".into(),
            _ => p.detail.clone().unwrap_or_else(|| "The portal could not give you this file.".into()),
        },
        s if s >= 500 => "The portal had a problem. Try again in a moment.".into(),
        _ => p.detail.clone().unwrap_or_else(|| "The portal could not give you this file.".into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn statuses() {
        assert_eq!(map_failure(401, None, None).state, State::NeedsSignin);
        assert_eq!(map_failure(403, Some("forbidden"), None).state, State::Blocked);
        assert_eq!(map_failure(404, None, None).state, State::Blocked);
        assert_eq!(map_failure(409, Some("scan_pending"), None).state, State::Scanning);
        assert_eq!(map_failure(0, None, None).retry, Retry::Auto);
        assert_eq!(map_failure(503, None, None).retry, Retry::Auto);
        assert_eq!(map_failure(429, None, None).retry, Retry::Auto);
    }

    #[test]
    fn refusals_use_server_detail() {
        let o = map_failure(413, Some("file_too_large"), Some("Files over 1 GB are not allowed."));
        assert_eq!((o.state, o.message.as_str(), o.retry), (State::Error, "Files over 1 GB are not allowed.", Retry::Manual));
        assert_eq!(map_failure(415, None, Some("Files of type .exe are not allowed here.")).message, "Files of type .exe are not allowed here.");
        assert_eq!(map_failure(507, Some("insufficient_storage"), None).state, State::Error);
        assert_eq!(map_failure(409, Some("quota_exceeded"), Some("Quota is full")).message, "Quota is full");
        assert!(map_failure(413, None, Some("  ")).message.contains("larger"));
    }

    #[test]
    fn problem_parsing() {
        let p = parse_problem(r#"{"type":"x","title":"t","status":409,"code":"scan_pending","detail":"d"}"#);
        assert_eq!(p.code.as_deref(), Some("scan_pending"));
        assert!(parse_problem("not json").code.is_none());
        assert!(open_failure_message(409, &p).contains("virus"));
        assert!(open_failure_message(404, &Problem::default()).contains("not available"));
    }
}
