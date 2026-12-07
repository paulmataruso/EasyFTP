// SPDX-License-Identifier: AGPL-3.0-only
//! Folder-watcher rules: which file events count, and the stability/coalescing logic (spec 5.3 step 4).
//! Pure logic with an injectable clock; the notify integration lives in edit.rs.

use std::collections::HashMap;
use std::path::{Path, PathBuf};

pub const STABLE_MS: u64 = 2000;

/// Lock, temp and backup files that editors create next to the document.
pub fn is_ignored_name(name: &str) -> bool {
    let n = name.to_ascii_lowercase();
    n.starts_with("~$")
        || n.starts_with(".~lock.")
        || n.ends_with(".tmp")
        || n.ends_with(".bak")
        || n.ends_with(".dwl")
        || n.ends_with(".dwl2")
        || n.ends_with(".sv$")
}

pub trait Clock {
    fn now_ms(&self) -> u64;
}

pub struct SystemClock(pub std::time::Instant);
impl Clock for SystemClock {
    fn now_ms(&self) -> u64 {
        self.0.elapsed().as_millis() as u64
    }
}

/// Collects change events and releases a path once it has been quiet for `stable_ms`. Successive events
/// for the same path coalesce into one release, so there is at most one pending upload per file.
pub struct Debouncer {
    stable_ms: u64,
    last: HashMap<PathBuf, u64>,
}

impl Debouncer {
    pub fn new(stable_ms: u64) -> Self {
        Self { stable_ms, last: HashMap::new() }
    }

    pub fn event(&mut self, path: &Path, now_ms: u64) {
        if path.file_name().and_then(|n| n.to_str()).map(is_ignored_name).unwrap_or(false) {
            return;
        }
        self.last.insert(path.to_path_buf(), now_ms);
    }

    pub fn ready(&mut self, now_ms: u64) -> Vec<PathBuf> {
        let due: Vec<PathBuf> = self.last.iter().filter(|(_, &t)| now_ms.saturating_sub(t) >= self.stable_ms).map(|(p, _)| p.clone()).collect();
        for p in &due {
            self.last.remove(p);
        }
        due
    }

    /// Put a path back (for example when the file is still locked by the editor).
    pub fn requeue(&mut self, path: &Path, now_ms: u64) {
        self.last.insert(path.to_path_buf(), now_ms);
    }

    pub fn is_pending(&self, path: &Path) -> bool {
        self.last.contains_key(path)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::cell::Cell;

    struct Fake(Cell<u64>);
    impl Clock for Fake {
        fn now_ms(&self) -> u64 {
            self.0.get()
        }
    }

    #[test]
    fn ignores_lock_and_backup_files() {
        for n in ["~$plan.docx", "a.tmp", "A.BAK", "x.dwl", "x.dwl2", "x.sv$", ".~lock.a.odt#", "~WRL0001.tmp"] {
            assert!(is_ignored_name(n), "{n}");
        }
        for n in ["plan.docx", "tmp.pdf", "a.dwg", "backup.pdf", "x.sv"] {
            assert!(!is_ignored_name(n), "{n}");
        }
    }

    #[test]
    fn waits_for_stability_and_coalesces() {
        let clock = Fake(Cell::new(0));
        let mut d = Debouncer::new(STABLE_MS);
        let p = PathBuf::from("/e/plan.dwg");
        d.event(&p, clock.now_ms());
        clock.0.set(1500);
        assert!(d.ready(clock.now_ms()).is_empty());
        d.event(&p, clock.now_ms()); // a second quick save restarts the wait
        clock.0.set(3000);
        assert!(d.ready(clock.now_ms()).is_empty());
        clock.0.set(3500);
        assert_eq!(d.ready(clock.now_ms()), vec![p.clone()]);
        assert!(d.ready(10_000).is_empty(), "released once only");
        assert!(!d.is_pending(&p));
    }

    #[test]
    fn independent_paths_and_ignored_events() {
        let mut d = Debouncer::new(STABLE_MS);
        let a = PathBuf::from("/e/a.pdf");
        let b = PathBuf::from("/e/b.pdf");
        d.event(&a, 0);
        d.event(&b, 1000);
        d.event(Path::new("/e/~$a.docx"), 0);
        d.event(Path::new("/e/a.pdf.tmp"), 0);
        assert_eq!(d.ready(2000), vec![a]);
        assert_eq!(d.ready(3000), vec![b]);
    }

    #[test]
    fn requeue_defers() {
        let mut d = Debouncer::new(STABLE_MS);
        let a = PathBuf::from("/e/a.pdf");
        d.event(&a, 0);
        let r = d.ready(2000);
        d.requeue(&r[0], 2000);
        assert!(d.ready(3000).is_empty());
        assert_eq!(d.ready(4000).len(), 1);
    }
}
