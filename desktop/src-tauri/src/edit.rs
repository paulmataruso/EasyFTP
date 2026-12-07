// SPDX-License-Identifier: AGPL-3.0-only
//! "Open in desktop app": edit cache, folder watcher, save-back queue (spec 5.3).

use crate::conflict::{copy_name, decide, Decision};
use crate::filetypes::{check_type, TypeCheck};
use crate::names::{fit_to_path, safe_file_name};
use crate::origin::{is_insecure, origin_dir_name};
use crate::outcome::{map_failure, open_failure_message, Retry, State};
use crate::portal::{cookie_header, save_metadata, Ctx, HttpFail};
use crate::queue::{Queue, Session};
use crate::watcher::{is_ignored_name, Clock, Debouncer, SystemClock, STABLE_MS};
use notify::{RecommendedWatcher, RecursiveMode, Watcher};
use serde::Serialize;
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::io::Read;
use std::path::{Path, PathBuf};
use std::sync::mpsc::{channel, Receiver, Sender};
use std::sync::{Arc, Mutex};
use std::time::Duration;
use tauri::AppHandle;
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
use tauri_plugin_notification::NotificationExt;
use tauri_plugin_opener::OpenerExt;

const RETRY_MS: u64 = 30_000;
const SCAN_POLL_MS: u64 = 5_000;
const KEEP_DAYS: i64 = 7;

#[derive(Debug, Serialize, PartialEq)]
#[serde(rename_all = "camelCase")]
pub struct SessionView {
    pub node_id: String,
    pub project_id: String,
    pub path: String,
    pub name: String,
    pub state: State,
    pub message: Option<String>,
    pub last_saved_at: Option<String>,
    pub pending: bool,
}

#[derive(Serialize)]
pub struct OpenResult {
    pub mode: &'static str,
}

struct Inner {
    sessions: Vec<Session>,
    deb: Debouncer,
    watchers: HashMap<String, RecommendedWatcher>,
    /// node id -> earliest time (ms on our clock) to retry an unsent save
    retry_at: HashMap<String, u64>,
    scan_at: HashMap<String, u64>,
    last_sweep: u64,
}

#[derive(Clone)]
pub struct EditManager {
    app: AppHandle,
    root: PathBuf,
    inner: Arc<Mutex<Inner>>,
    tx: Sender<notify::Result<notify::Event>>,
    clock: Arc<SystemClock>,
}

/// Test-only: the Linux smoke test has nobody to click dialogs.
fn e2e_auto() -> bool {
    cfg!(feature = "e2e") && std::env::var("EASYFTP_E2E_NO_LAUNCH").is_ok()
}

fn sha_of(path: &Path) -> std::io::Result<String> {
    let mut f = std::fs::File::open(path)?;
    let mut h = Sha256::new();
    let mut buf = vec![0u8; 1 << 20];
    loop {
        let n = f.read(&mut buf)?;
        if n == 0 {
            break;
        }
        h.update(&buf[..n]);
    }
    Ok(h.finalize().iter().map(|b| format!("{b:02x}")).collect())
}

fn now_iso() -> String {
    chrono::Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Secs, true)
}

fn lc(p: &Path) -> String {
    p.to_string_lossy().to_lowercase()
}

impl EditManager {
    pub fn start(app: AppHandle, root: PathBuf) -> Self {
        let (tx, rx) = channel();
        let queue = Queue::load(&root.join("edit-queue.json"));
        let mgr = EditManager {
            app,
            root,
            inner: Arc::new(Mutex::new(Inner { sessions: queue.sessions, deb: Debouncer::new(STABLE_MS), watchers: HashMap::new(), retry_at: HashMap::new(), scan_at: HashMap::new(), last_sweep: 0 })),
            tx,
            clock: Arc::new(SystemClock(std::time::Instant::now())),
        };
        mgr.restore();
        let worker = mgr.clone();
        std::thread::Builder::new().name("edit-worker".into()).spawn(move || worker.run(rx)).expect("edit worker");
        mgr
    }

    fn queue_path(&self) -> PathBuf {
        self.root.join("edit-queue.json")
    }

    fn persist(&self, g: &Inner) {
        let _ = Queue { sessions: g.sessions.clone() }.save(&self.queue_path());
    }

    fn notify(&self, title: &str, body: &str) {
        let _ = self.app.notification().builder().title(title).body(body).show();
    }

    /// At start: re-attach watchers; anything changed while the app was closed becomes pending.
    fn restore(&self) {
        let mut g = self.inner.lock().unwrap();
        let mut keep = Vec::new();
        for mut s in std::mem::take(&mut g.sessions) {
            if !s.local_path.exists() {
                continue;
            }
            if !s.readonly {
                if let Ok(sha) = sha_of(&s.local_path) {
                    if sha != s.synced_sha {
                        s.pending = true;
                    }
                }
                if s.pending {
                    s.state = State::Error;
                    s.message = Some("Unsent changes from the last time. Sending them now.".into());
                    g.retry_at.insert(s.node_id.clone(), 0);
                }
                self.watch(&mut g, &s);
            }
            keep.push(s);
        }
        g.sessions = keep;
        self.persist(&g);
    }

    fn watch(&self, g: &mut Inner, s: &Session) {
        if g.watchers.contains_key(&s.node_id) {
            return;
        }
        let Some(dir) = s.local_path.parent() else { return };
        let tx = self.tx.clone();
        if let Ok(mut w) = notify::recommended_watcher(move |ev| {
            let _ = tx.send(ev);
        }) {
            if w.watch(dir, RecursiveMode::NonRecursive).is_ok() {
                g.watchers.insert(s.node_id.clone(), w);
            }
        }
    }

    pub fn has_pending(&self) -> bool {
        self.inner.lock().unwrap().sessions.iter().any(|s| s.pending && !s.readonly)
    }

    pub fn list(&self) -> Vec<SessionView> {
        let g = self.inner.lock().unwrap();
        g.sessions
            .iter()
            .filter(|s| !s.readonly)
            .map(|s| SessionView { node_id: s.node_id.clone(), project_id: s.project_id.clone(), path: s.path.clone(), name: s.name.clone(), state: s.state, message: s.message.clone(), last_saved_at: s.last_saved_at.clone(), pending: s.pending })
            .collect()
    }

    fn update<F: FnOnce(&mut Session)>(&self, node_id: &str, f: F) {
        let mut g = self.inner.lock().unwrap();
        if let Some(s) = g.sessions.iter_mut().find(|s| s.node_id == node_id) {
            f(s);
        }
        self.persist(&g);
    }

    fn get(&self, node_id: &str) -> Option<Session> {
        self.inner.lock().unwrap().sessions.iter().find(|s| s.node_id == node_id).cloned()
    }

    // ------------------------------------------------------------------ open

    /// Open a file from the portal in its Windows program, and watch it when the person may save back.
    pub async fn open(&self, ctx: &Ctx, project_id: &str, path: &str) -> Result<OpenResult, String> {
        let node = ctx.node_by_path(project_id, path).await.map_err(|f| open_failure_message(f.status, &f.problem))?;
        if node.kind != "file" {
            return Err("Only files can be opened in a desktop program.".into());
        }
        if let TypeCheck::Refused(why) = check_type(&node.name) {
            return Err(why);
        }
        if let Some(r) = &node.download_blocked_reason {
            return Err(match r.as_str() {
                "scan_pending" => "This file is still being checked for viruses. Try again in a moment.".into(),
                "quarantined" => "This file was blocked by the virus check.".into(),
                _ => "This file could not be virus-checked, so it can't be opened.".into(),
            });
        }
        if !node.can("download") {
            return Err("You do not have permission to download this file.".into());
        }
        let edit = node.can("upload") && node.can("overwrite");

        if is_insecure(&ctx.origin) && !e2e_auto() {
            let host = ctx.origin.clone();
            let name = node.name.clone();
            let app = self.app.clone();
            let ok = tauri::async_runtime::spawn_blocking(move || {
                app.dialog()
                    .message(format!("Open \"{name}\" in a program on this PC?\n\nThe portal {host} does not use a secure (HTTPS) connection, so anyone on the network could have tampered with it."))
                    .title("Open from an unsecured portal?")
                    .kind(MessageDialogKind::Warning)
                    .buttons(MessageDialogButtons::OkCancelCustom("Open".into(), "Cancel".into()))
                    .blocking_show()
            })
            .await
            .map_err(|e| e.to_string())?;
            if !ok {
                return Ok(OpenResult { mode: "cancelled" });
            }
        }

        // Re-opening a file that is already being edited just brings the program back.
        if let Some(s) = self.get(&node.id) {
            if s.local_path.exists() && (s.pending || s.readonly == !edit) {
                self.launch(&s.local_path)?;
                return Ok(OpenResult { mode: if s.readonly { "readonly" } else { "edit" } });
            }
        }
        if let Some(old) = self.get(&node.id) {
            if old.pending {
                return Err("This file has unsent changes from an earlier edit. Retry that save first.".into());
            }
            self.remove_session(&node.id, true);
        }

        let dir = self.root.join("edit").join(origin_dir_name(&ctx.origin)).join(&node.id);
        tokio::fs::create_dir_all(&dir).await.map_err(|e| format!("Could not create the edit folder: {e}"))?;
        let name = fit_to_path(&dir, &safe_file_name(&node.name));
        let local = dir.join(&name);
        let _ = tokio::fs::remove_file(&local).await;
        ctx.download(&node.id, &local).await.map_err(|f| open_failure_message(f.status, &f.problem))?;
        let _ = crate::motw::mark(&local, &ctx.origin);
        let sha = sha_of(&local).map_err(|e| e.to_string())?;
        if !edit {
            let mut perm = std::fs::metadata(&local).map_err(|e| e.to_string())?.permissions();
            perm.set_readonly(true);
            let _ = std::fs::set_permissions(&local, perm);
        }
        let now = now_iso();
        let session = Session {
            node_id: node.id.clone(),
            project_id: node.project_id.clone(),
            portal: ctx.origin.clone(),
            path: node.path.clone(),
            parent_id: node.parent_id.clone(),
            name: node.name.clone(),
            local_path: local.clone(),
            readonly: !edit,
            base: node.version(),
            synced_sha: sha,
            state: State::Watching,
            message: None,
            last_saved_at: None,
            pending: false,
            resume_url: None,
            opened_at: now.clone(),
            last_change_at: now,
        };
        {
            let mut g = self.inner.lock().unwrap();
            g.sessions.push(session.clone());
            if edit {
                self.watch(&mut g, &session);
            }
            self.persist(&g);
        }
        if let Err(e) = self.launch(&local) {
            // Nothing could open it: do not leave a watched session behind.
            self.remove_session(&node.id, true);
            return Err(e);
        }
        Ok(OpenResult { mode: if edit { "edit" } else { "readonly" } })
    }

    fn launch(&self, path: &Path) -> Result<(), String> {
        #[cfg(feature = "e2e")]
        if std::env::var("EASYFTP_E2E_NO_LAUNCH").is_ok() {
            eprintln!("E2E_LAUNCH {}", path.display());
            return Ok(());
        }
        let ext = path.extension().map(|e| e.to_string_lossy().to_string()).unwrap_or_default();
        self.app.opener().open_path(path.to_string_lossy().to_string(), None::<&str>).map_err(|_| format!("Windows has no program for .{ext} files. Install one, or download the file instead."))
    }

    // --------------------------------------------------------------- control

    fn remove_session(&self, node_id: &str, delete_files: bool) {
        let mut g = self.inner.lock().unwrap();
        g.watchers.remove(node_id);
        g.retry_at.remove(node_id);
        g.scan_at.remove(node_id);
        if let Some(i) = g.sessions.iter().position(|s| s.node_id == node_id) {
            let s = g.sessions.remove(i);
            if delete_files {
                if let Some(dir) = s.local_path.parent() {
                    let _ = std::fs::remove_dir_all(dir);
                }
            }
        }
        self.persist(&g);
    }

    pub fn stop(&self, node_id: &str) -> Result<(), String> {
        let s = self.get(node_id).ok_or("That file is not open for editing.")?;
        if s.pending && !s.readonly {
            return Err("This file has changes that have not reached the portal yet. Retry the save, or use \"Save a copy as\u{2026}\", before you stop editing.".into());
        }
        self.remove_session(node_id, true);
        Ok(())
    }

    pub fn retry(&self, node_id: &str) -> Result<(), String> {
        let now = self.clock.now_ms();
        let mut g = self.inner.lock().unwrap();
        let s = g.sessions.iter_mut().find(|s| s.node_id == node_id).ok_or("That file is not open for editing.")?;
        s.pending = true;
        s.state = State::Uploading;
        s.message = None;
        g.retry_at.insert(node_id.to_string(), now);
        self.persist(&g);
        Ok(())
    }

    /// Copy the local file somewhere the person chooses. After this the local copy is safe, so the session can end.
    pub fn save_copy_as(&self, node_id: &str) -> Result<(), String> {
        let s = self.get(node_id).ok_or("That file is not open for editing.")?;
        let picked = self.app.dialog().file().set_file_name(&s.name).blocking_save_file();
        let Some(dest) = picked.and_then(|p| p.into_path().ok()) else { return Ok(()) };
        std::fs::copy(&s.local_path, &dest).map_err(|e| format!("Could not save the copy: {e}"))?;
        self.update(node_id, |s| {
            s.pending = false;
            s.message = Some(format!("A copy was saved to {}.", dest.display()));
        });
        Ok(())
    }

    // ---------------------------------------------------------------- worker

    fn run(&self, rx: Receiver<notify::Result<notify::Event>>) {
        loop {
            std::thread::sleep(Duration::from_millis(400));
            let now = self.clock.now_ms();
            let mut work: Vec<String> = Vec::new();
            {
                let mut g = self.inner.lock().unwrap();
                while let Ok(ev) = rx.try_recv() {
                    let Ok(ev) = ev else { continue };
                    if matches!(ev.kind, notify::EventKind::Access(_)) {
                        continue;
                    }
                    for p in ev.paths {
                        let hit = g.sessions.iter().any(|s| !s.readonly && lc(&s.local_path) == lc(&p));
                        if hit && !p.file_name().and_then(|n| n.to_str()).map(is_ignored_name).unwrap_or(true) {
                            g.deb.event(&p, now);
                        }
                    }
                }
                for p in g.deb.ready(now) {
                    if let Some(s) = g.sessions.iter().find(|s| lc(&s.local_path) == lc(&p)).map(|s| s.node_id.clone()) {
                        work.push(s);
                    }
                }
                let due: Vec<String> = g.retry_at.iter().filter(|(_, &t)| t <= now).map(|(k, _)| k.clone()).collect();
                for id in due {
                    g.retry_at.remove(&id);
                    if !work.contains(&id) {
                        work.push(id);
                    }
                }
            }
            for id in work {
                self.process(&id);
            }
            self.poll_scans(now);
            self.sweep(now);
        }
    }

    fn set_outcome(&self, node_id: &str, state: State, message: Option<String>) {
        self.update(node_id, |s| {
            s.state = state;
            s.message = message;
        });
    }

    fn process(&self, node_id: &str) {
        let Some(s) = self.get(node_id) else { return };
        if s.readonly {
            return;
        }
        let now = self.clock.now_ms();
        // Is it readable and different from what the server has?
        let sha = match sha_of(&s.local_path) {
            Ok(x) => x,
            Err(_) => {
                // Still locked by the program (or being replaced): look again shortly.
                self.inner.lock().unwrap().deb.requeue(&s.local_path, now);
                return;
            }
        };
        let meta_before = std::fs::metadata(&s.local_path).ok().map(|m| (m.len(), m.modified().ok()));
        if sha == s.synced_sha {
            if s.pending {
                self.update(node_id, |s| {
                    s.pending = false;
                    s.message = None;
                });
            }
            return;
        }
        self.update(node_id, |s| {
            s.pending = true;
            s.state = State::Uploading;
            s.message = None;
            s.last_change_at = now_iso();
        });
        let result = tauri::async_runtime::block_on(self.upload(&s, &sha, meta_before));
        match result {
            Ok(()) => {}
            Err(f) => {
                let o = map_failure(f.status, f.code(), f.detail());
                let changed = self.get(node_id).map(|x| x.state != o.state).unwrap_or(true);
                self.update(node_id, |s| {
                    s.state = o.state;
                    s.message = Some(o.message.clone());
                    s.pending = true;
                });
                if o.retry == Retry::Auto {
                    self.inner.lock().unwrap().retry_at.insert(node_id.to_string(), self.clock.now_ms() + RETRY_MS);
                }
                if changed {
                    let title = match o.state {
                        State::NeedsSignin => "Sign in to keep saving",
                        State::Blocked => "Could not save to the portal",
                        _ => "Save to the portal failed",
                    };
                    self.notify(title, &format!("{}: {}", s.name, o.message));
                }
            }
        }
    }

    async fn upload(&self, s: &Session, sha: &str, meta_before: Option<(u64, Option<std::time::SystemTime>)>) -> Result<(), HttpFail> {
        let app = self.app.clone();
        let origin = s.portal.clone();
        // Cookies come from the webview store on a worker thread (never the main thread).
        let cookie = tauri::async_runtime::spawn_blocking(move || cookie_header(&app, &origin)).await.ok().and_then(|r| r.ok()).unwrap_or_default();
        let ctx = Ctx::new(&s.portal, cookie);
        let who = ctx.who().await?;
        let server = ctx.node(&s.node_id).await?;
        if !(server.can("upload") && server.can("overwrite")) {
            return Err(HttpFail { status: 403, problem: Default::default() });
        }
        let mut conflict = "replace";
        let mut file_name = server.name.clone();
        let mut as_copy = false;
        if decide(&s.base, &server.version()) == Decision::Conflict {
            self.set_outcome(&s.node_id, State::Conflict, Some("Someone else changed this file while you were editing.".into()));
            let app = self.app.clone();
            let name = server.name.clone();
            let keep_mine_as_copy = tauri::async_runtime::spawn_blocking(move || {
                app.dialog()
                    .message(format!("Someone else changed \"{name}\" on the portal while you were editing it.\n\nSave as a copy keeps both versions. Replace their version puts yours on top (theirs stays in the file's Versions)."))
                    .title("This file changed on the portal")
                    .kind(MessageDialogKind::Warning)
                    .buttons(MessageDialogButtons::OkCancelCustom("Save as a copy".into(), "Replace their version".into()))
                    .blocking_show()
            })
            .await
            .unwrap_or(true);
            if keep_mine_as_copy {
                conflict = "keep_both";
                file_name = copy_name(&server.name, &who.display_name);
                as_copy = true;
            }
            self.set_outcome(&s.node_id, State::Uploading, None);
        }
        let mtime = std::fs::metadata(&s.local_path).ok().and_then(|m| m.modified().ok()).map(|t| chrono::DateTime::<chrono::Utc>::from(t).to_rfc3339_opts(chrono::SecondsFormat::Secs, true));
        let meta = save_metadata(&server, &file_name, conflict, mtime);
        let me = self.clone();
        let nid = s.node_id.clone();
        ctx.tus_upload(&who.csrf, &s.local_path, &meta, s.resume_url.clone(), move |u| {
            let u = u.to_string();
            me.update(&nid, |s| s.resume_url = Some(u));
        })
        .await?;

        // Did the program write again while we were sending? Then this send is stale: keep it pending.
        let meta_after = std::fs::metadata(&s.local_path).ok().map(|m| (m.len(), m.modified().ok()));
        let stale = meta_after != meta_before;

        // Pick up the new server version (the portal finishes the upload a moment after the last chunk).
        let mut fresh = None;
        for _ in 0..12 {
            if let Ok(n) = ctx.node(&s.node_id).await {
                let changed = n.version_count != server.version_count || n.modified_at != server.modified_at;
                fresh = Some(n);
                if changed || as_copy {
                    break;
                }
            }
            tokio::time::sleep(Duration::from_millis(800)).await;
        }
        let scanning = if as_copy { false } else { fresh.as_ref().map(|n| n.scan_status.as_deref() == Some("pending")).unwrap_or(false) };
        let now = now_iso();
        let name = s.name.clone();
        let sha = sha.to_string();
        let msg = if as_copy { format!("Saved as a copy: {file_name}") } else if scanning { "Saved. The portal is checking it for viruses.".to_string() } else { "Saved to the portal.".to_string() };
        self.update(&s.node_id, |x| {
            x.resume_url = None;
            if !stale {
                x.synced_sha = sha.clone();
                x.pending = false;
            }
            if !as_copy {
                if let Some(n) = &fresh {
                    x.base = n.version();
                }
            }
            x.state = if scanning { State::Scanning } else { State::Saved };
            x.message = Some(msg.clone());
            x.last_saved_at = Some(now.clone());
        });
        if stale {
            self.inner.lock().unwrap().deb.requeue(&s.local_path, self.clock.now_ms());
        }
        self.notify("Saved to the portal", &format!("{name}: {msg}"));
        Ok(())
    }

    fn poll_scans(&self, now: u64) {
        let ids: Vec<(String, String)> = {
            let mut g = self.inner.lock().unwrap();
            let due: Vec<String> = g.sessions.iter().filter(|s| s.state == State::Scanning && g.scan_at.get(&s.node_id).map(|&t| t <= now).unwrap_or(true)).map(|s| s.node_id.clone()).collect();
            for id in &due {
                g.scan_at.insert(id.clone(), now + SCAN_POLL_MS);
            }
            due.into_iter().filter_map(|id| g.sessions.iter().find(|s| s.node_id == id).map(|s| (id.clone(), s.portal.clone()))).collect()
        };
        for (id, portal) in ids {
            let app = self.app.clone();
            let cookie = cookie_header(&app, &portal).unwrap_or_default();
            let ctx = Ctx::new(&portal, cookie);
            let Ok(n) = tauri::async_runtime::block_on(ctx.node(&id)) else { continue };
            match n.scan_status.as_deref() {
                Some("pending") => {}
                Some("infected") | Some("error") => self.set_outcome(&id, State::Error, Some("The portal's virus check did not pass this file. Ask your administrator.".into())),
                _ => self.set_outcome(&id, State::Saved, Some("Saved to the portal.".into())),
            }
        }
    }

    /// Sessions with no unsent changes and no activity for 7 days are removed with their cache folder.
    fn sweep(&self, now: u64) {
        {
            let mut g = self.inner.lock().unwrap();
            if now.saturating_sub(g.last_sweep) < 3_600_000 && g.last_sweep != 0 {
                return;
            }
            g.last_sweep = now.max(1);
        }
        let cutoff = chrono::Utc::now() - chrono::Duration::days(KEEP_DAYS);
        let old: Vec<String> = self
            .inner
            .lock()
            .unwrap()
            .sessions
            .iter()
            .filter(|s| !s.pending && chrono::DateTime::parse_from_rfc3339(&s.last_change_at).map(|t| t < cutoff).unwrap_or(false))
            .map(|s| s.node_id.clone())
            .collect();
        for id in old {
            self.remove_session(&id, true);
        }
    }
}
