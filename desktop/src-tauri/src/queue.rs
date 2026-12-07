// SPDX-License-Identifier: AGPL-3.0-only
//! On-disk state: the edit-session queue and the app settings. Written atomically so a crash or a quit
//! in the middle of a save never loses the queue.

use crate::conflict::Version;
use crate::outcome::State;
use serde::{de::DeserializeOwned, Deserialize, Serialize};
use std::path::{Path, PathBuf};

pub fn write_json_atomic<T: Serialize>(path: &Path, value: &T) -> std::io::Result<()> {
    if let Some(dir) = path.parent() {
        std::fs::create_dir_all(dir)?;
    }
    let tmp = path.with_extension("json.tmp");
    std::fs::write(&tmp, serde_json::to_vec_pretty(value).map_err(std::io::Error::other)?)?;
    std::fs::rename(&tmp, path)
}

pub fn read_json_or_default<T: DeserializeOwned + Default>(path: &Path) -> T {
    std::fs::read(path).ok().and_then(|b| serde_json::from_slice(&b).ok()).unwrap_or_default()
}

/// One file opened for editing (or opened read-only, kept only for cleanup).
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct Session {
    pub node_id: String,
    pub project_id: String,
    pub portal: String,
    /// Project path of the file (informational).
    pub path: String,
    pub parent_id: Option<String>,
    pub name: String,
    pub local_path: PathBuf,
    pub readonly: bool,
    /// What the server had when we opened (or last saved).
    pub base: Version,
    /// SHA-256 of the local content that matches the server (opened or last saved); equal content is never re-sent.
    pub synced_sha: String,
    pub state: State,
    pub message: Option<String>,
    pub last_saved_at: Option<String>,
    /// Unsent changes exist (the local copy must not be deleted).
    pub pending: bool,
    /// tus upload URL of an interrupted upload, to resume.
    pub resume_url: Option<String>,
    pub opened_at: String,
    pub last_change_at: String,
}

#[derive(Debug, Default, Serialize, Deserialize)]
pub struct Queue {
    pub sessions: Vec<Session>,
}

impl Queue {
    pub fn load(path: &Path) -> Self {
        read_json_or_default(path)
    }
    pub fn save(&self, path: &Path) -> std::io::Result<()> {
        write_json_atomic(path, self)
    }
}

#[derive(Debug, Default, Serialize, Deserialize, PartialEq, Clone)]
pub struct Settings {
    /// Remembered portals (origins), most recent first.
    pub portals: Vec<String>,
    pub active: Option<String>,
    pub download_folder: Option<PathBuf>,
}

impl Settings {
    pub fn load(path: &Path) -> Self {
        read_json_or_default(path)
    }
    pub fn save(&self, path: &Path) -> std::io::Result<()> {
        write_json_atomic(path, self)
    }
    pub fn remember(&mut self, origin: &str) {
        self.portals.retain(|p| p != origin);
        self.portals.insert(0, origin.to_string());
        self.portals.truncate(12);
        self.active = Some(origin.to_string());
    }
    pub fn forget(&mut self, origin: &str) {
        self.portals.retain(|p| p != origin);
        if self.active.as_deref() == Some(origin) {
            self.active = None;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn session(id: &str) -> Session {
        Session {
            node_id: id.into(),
            project_id: "p".into(),
            portal: "http://x".into(),
            path: "/a/b.pdf".into(),
            parent_id: Some("par".into()),
            name: "b.pdf".into(),
            local_path: PathBuf::from("/tmp/b.pdf"),
            readonly: false,
            base: Version { modified_at: "t".into(), version_count: 1, sha256: None },
            synced_sha: "abc".into(),
            state: State::Watching,
            message: None,
            last_saved_at: None,
            pending: true,
            resume_url: Some("http://x/uploads/1".into()),
            opened_at: "t".into(),
            last_change_at: "t".into(),
        }
    }

    #[test]
    fn queue_round_trips() {
        let dir = tempfile::tempdir().unwrap();
        let f = dir.path().join("sub/queue.json");
        let q = Queue { sessions: vec![session("n1"), session("n2")] };
        q.save(&f).unwrap();
        let back = Queue::load(&f);
        assert_eq!(back.sessions, q.sessions);
        assert!(back.sessions[0].pending && back.sessions[0].resume_url.is_some());
        assert!(!f.with_extension("json.tmp").exists());
    }

    #[test]
    fn missing_or_corrupt_queue_is_empty() {
        let dir = tempfile::tempdir().unwrap();
        assert!(Queue::load(&dir.path().join("none.json")).sessions.is_empty());
        let bad = dir.path().join("bad.json");
        std::fs::write(&bad, b"{not json").unwrap();
        assert!(Queue::load(&bad).sessions.is_empty());
    }

    #[test]
    fn settings_remember_forget() {
        let mut s = Settings::default();
        s.remember("http://a");
        s.remember("https://b");
        s.remember("http://a");
        assert_eq!(s.portals, vec!["http://a", "https://b"]);
        assert_eq!(s.active.as_deref(), Some("http://a"));
        s.forget("http://a");
        assert_eq!(s.portals, vec!["https://b"]);
        assert!(s.active.is_none());
        let dir = tempfile::tempdir().unwrap();
        let f = dir.path().join("settings.json");
        s.save(&f).unwrap();
        assert_eq!(Settings::load(&f), s);
    }
}
