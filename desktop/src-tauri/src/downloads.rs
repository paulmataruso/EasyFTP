// SPDX-License-Identifier: AGPL-3.0-only
//! Webview downloads go to the remembered folder with safe, unique names (spec 5.1).

use crate::names::{safe_file_name, unique_path};
use crate::AppState;
use std::path::PathBuf;
use tauri::webview::DownloadEvent;
use tauri::{AppHandle, Manager};
use tauri_plugin_notification::NotificationExt;

/// The folder downloads go to: the remembered one, else `Downloads\EasyFTP`.
pub fn folder(app: &AppHandle) -> PathBuf {
    let st = app.state::<AppState>();
    if let Some(f) = st.settings.lock().unwrap().download_folder.clone() {
        return f;
    }
    app.path().download_dir().unwrap_or_else(|_| std::env::temp_dir()).join("EasyFTP")
}

pub fn handle(app: &AppHandle, event: DownloadEvent<'_>) -> bool {
    match event {
        DownloadEvent::Requested { destination, .. } => {
            let dir = folder(app);
            if std::fs::create_dir_all(&dir).is_err() {
                return false;
            }
            let name = destination.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default();
            *destination = unique_path(&dir, &safe_file_name(&name), |p| p.exists());
            #[cfg(feature = "e2e")]
            eprintln!("E2E_DOWNLOAD_DEST {}", destination.display());
            true
        }
        DownloadEvent::Finished { path, success, .. } => {
            let (title, body) = match (&path, success) {
                (Some(p), true) => ("Download finished".to_string(), format!("{} was saved to {}", p.file_name().map(|n| n.to_string_lossy().to_string()).unwrap_or_default(), p.parent().map(|d| d.display().to_string()).unwrap_or_default())),
                _ => ("Download failed".to_string(), "The file could not be downloaded.".to_string()),
            };
            #[cfg(feature = "e2e")]
            eprintln!("E2E_DOWNLOAD_DONE {:?} {success}", path);
            let _ = app.notification().builder().title(title).body(body).show();
            true
        }
        _ => true,
    }
}
