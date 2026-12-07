// SPDX-License-Identifier: AGPL-3.0-only
//! The native commands. Portal commands are contract-bound (see portal_acl.rs); the rest serve the bundled pages.

use crate::origin::{candidates, is_insecure, parse_installer_hint, same_origin};
use crate::portal::{check_meta, cookie_header, Ctx};
use crate::{app_url, downloads, edit::OpenResult, edit::SessionView, portal_acl, AppState};
use serde::Serialize;
use tauri::{AppHandle, Manager, Webview};
use tauri_plugin_dialog::DialogExt;
use url::Url;

type R<T> = Result<T, String>;

/// Defence in depth on top of the ACL: the calling page must really be on the stored portal origin.
fn portal_of(app: &AppHandle, wv: &Webview) -> R<String> {
    let active = app.state::<AppState>().active().ok_or("No portal is set up yet.")?;
    let url = wv.url().map_err(|e| e.to_string())?;
    if same_origin(&url, &active) {
        Ok(active)
    } else {
        Err("This page is not allowed to do that.".into())
    }
}

#[derive(Serialize)]
pub struct Update {
    version: String,
    file: String,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Info {
    app_version: &'static str,
    portal: String,
    secure: bool,
    update: Option<Update>,
}

/// Dotted numeric version compare: is `a` newer than `b`?
pub fn is_newer(a: &str, b: &str) -> bool {
    let p = |s: &str| s.trim_start_matches('v').split(['.', '-', '+']).map(|x| x.parse::<u64>().unwrap_or(0)).collect::<Vec<_>>();
    let (mut x, mut y) = (p(a), p(b));
    let n = x.len().max(y.len());
    x.resize(n, 0);
    y.resize(n, 0);
    x > y
}

async fn fetch_update(origin: &str) -> Option<Update> {
    let c = reqwest::Client::builder().timeout(std::time::Duration::from_secs(5)).redirect(reqwest::redirect::Policy::none()).user_agent(crate::portal::USER_AGENT).build().ok()?;
    let v: serde_json::Value = c.get(format!("{origin}/downloads/desktop.json")).send().await.ok()?.error_for_status().ok()?.json().await.ok()?;
    let version = v.get("version")?.as_str()?.to_string();
    let file = v.get("file")?.as_str()?.to_string();
    if file.contains('/') || file.contains('\\') || !is_newer(&version, env!("CARGO_PKG_VERSION")) {
        return None;
    }
    Some(Update { version, file })
}

#[tauri::command]
pub async fn desktop_info(app: AppHandle, webview: Webview) -> R<Info> {
    let origin = match portal_of(&app, &webview) {
        Ok(o) => o,
        Err(_) => app.state::<AppState>().active().unwrap_or_default(),
    };
    let update = if origin.is_empty() { None } else { fetch_update(&origin).await };
    Ok(Info { app_version: env!("CARGO_PKG_VERSION"), secure: !is_insecure(&origin), portal: origin, update })
}

async fn ctx_for(app: &AppHandle, origin: &str) -> R<Ctx> {
    let (a, o) = (app.clone(), origin.to_string());
    let cookie = tauri::async_runtime::spawn_blocking(move || cookie_header(&a, &o)).await.map_err(|e| e.to_string())??;
    Ok(Ctx::new(origin, cookie))
}

#[tauri::command]
pub async fn open_in_app(app: AppHandle, webview: Webview, project_id: String, path: String) -> R<OpenResult> {
    let origin = portal_of(&app, &webview)?;
    if project_id.is_empty() || !project_id.chars().all(|c| c.is_ascii_alphanumeric() || c == '-') || project_id.len() > 64 {
        return Err("That project is not valid.".into());
    }
    if !path.starts_with('/') || path.split('/').any(|s| s == "..") || path.len() > 4096 || path.contains('\0') {
        return Err("That file path is not valid.".into());
    }
    #[cfg(feature = "e2e")]
    eprintln!("E2E_DBG open_in_app: getting cookies");
    let ctx = ctx_for(&app, &origin).await?;
    #[cfg(feature = "e2e")]
    eprintln!("E2E_DBG cookies: {:?}", ctx.cookie_names());
    if !ctx.has_cookie() {
        return Err("You are signed out. Sign in to the portal and try again.".into());
    }
    app.state::<AppState>().edit.clone().open(&ctx, &project_id, &path).await
}

#[tauri::command]
pub fn edit_sessions(app: AppHandle, webview: Webview) -> R<Vec<SessionView>> {
    portal_of(&app, &webview)?;
    Ok(app.state::<AppState>().edit.list())
}

#[tauri::command]
pub fn stop_edit(app: AppHandle, webview: Webview, node_id: String) -> R<()> {
    portal_of(&app, &webview)?;
    app.state::<AppState>().edit.stop(&node_id)
}

#[tauri::command]
pub fn retry_save(app: AppHandle, webview: Webview, node_id: String) -> R<()> {
    portal_of(&app, &webview)?;
    app.state::<AppState>().edit.retry(&node_id)
}

#[tauri::command]
pub async fn save_copy_as(app: AppHandle, webview: Webview, node_id: String) -> R<()> {
    portal_of(&app, &webview)?;
    let edit = app.state::<AppState>().edit.clone();
    tauri::async_runtime::spawn_blocking(move || edit.save_copy_as(&node_id)).await.map_err(|e| e.to_string())?
}

#[derive(Serialize)]
pub struct Folder {
    folder: String,
}

#[tauri::command]
pub fn download_folder(app: AppHandle, webview: Webview) -> R<Folder> {
    portal_of(&app, &webview)?;
    Ok(Folder { folder: downloads::folder(&app).display().to_string() })
}

#[tauri::command]
pub async fn set_download_folder(app: AppHandle, webview: Webview) -> R<Option<Folder>> {
    portal_of(&app, &webview)?;
    let a = app.clone();
    let picked = tauri::async_runtime::spawn_blocking(move || {
        let cur = downloads::folder(&a);
        let mut d = a.dialog().file().set_title("Choose where downloads are saved");
        if cur.exists() {
            d = d.set_directory(&cur);
        }
        d.blocking_pick_folder()
    })
    .await
    .map_err(|e| e.to_string())?;
    let Some(dir) = picked.and_then(|p| p.into_path().ok()) else { return Ok(None) };
    let st = app.state::<AppState>();
    st.settings.lock().unwrap().download_folder = Some(dir.clone());
    st.save_settings();
    Ok(Some(Folder { folder: dir.display().to_string() }))
}

fn navigate(app: &AppHandle, url: Url) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.navigate(url);
    }
}

pub fn show_offline(app: &AppHandle, origin: &str) {
    let mut u = app_url("offline.html");
    u.set_fragment(Some(&format!("portal={}", url::form_urlencoded::byte_serialize(origin.as_bytes()).collect::<String>())));
    navigate(app, u);
}

#[tauri::command]
pub fn change_portal(app: AppHandle) -> R<()> {
    navigate(&app, app_url("index.html"));
    Ok(())
}

#[derive(Serialize)]
pub struct FirstRun {
    hint: Option<String>,
    portals: Vec<String>,
}

#[tauri::command]
pub fn first_run_state(app: AppHandle) -> FirstRun {
    let st = app.state::<AppState>();
    let hint = std::fs::read_to_string(st.root.join("installer-hint.txt")).ok().and_then(|s| parse_installer_hint(&s));
    let portals = st.settings.lock().unwrap().portals.clone();
    FirstRun { hint, portals }
}

#[tauri::command]
pub async fn connect_portal(app: AppHandle, address: String) -> R<()> {
    let mut last = String::new();
    for origin in candidates(&address)? {
        match check_meta(&origin).await {
            Ok(_) => {
                let st = app.state::<AppState>();
                st.settings.lock().unwrap().remember(&origin);
                st.save_settings();
                let _ = std::fs::remove_file(st.root.join("installer-hint.txt"));
                portal_acl::allow_portal(&app, &origin).map_err(|e| e.to_string())?;
                navigate(&app, Url::parse(&format!("{origin}/")).map_err(|e| e.to_string())?);
                return Ok(());
            }
            Err(e) => last = e,
        }
    }
    Err(last)
}

#[tauri::command]
pub fn forget_portal(app: AppHandle, origin: String) -> Vec<String> {
    let st = app.state::<AppState>();
    st.settings.lock().unwrap().forget(&origin);
    st.save_settings();
    let l = st.settings.lock().unwrap().portals.clone();
    l
}

#[tauri::command]
pub async fn reload_portal(app: AppHandle) -> R<()> {
    let origin = app.state::<AppState>().active().ok_or("No portal is set up yet.")?;
    check_meta(&origin).await?;
    navigate(&app, Url::parse(&format!("{origin}/")).map_err(|e| e.to_string())?);
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::is_newer;
    #[test]
    fn versions() {
        assert!(is_newer("0.2.0", "0.1.0"));
        assert!(is_newer("0.1.1", "0.1.0"));
        assert!(is_newer("1.0", "0.9.9"));
        assert!(!is_newer("0.1.0", "0.1.0"));
        assert!(!is_newer("0.0.9", "0.1.0"));
        assert!(is_newer("0.10.0", "0.9.0"));
    }
}
