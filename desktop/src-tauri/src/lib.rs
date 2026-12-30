// SPDX-License-Identifier: AGPL-3.0-only
//! EasyFTP for Windows: a thin Tauri shell around the portal's own web app (dev/architecture/desktop-app.md).

pub mod commands;
pub mod conflict;
pub mod downloads;
pub mod edit;
pub mod filetypes;
pub mod motw;
pub mod names;
pub mod origin;
pub mod outcome;
pub mod portal;
pub mod portal_acl;
pub mod queue;
pub mod watcher;

use queue::Settings;
use std::path::PathBuf;
use std::sync::Mutex;
use tauri::{Manager, Url, WebviewUrl, WebviewWindowBuilder};

pub type Edit = edit::EditManager;

pub struct AppState {
    pub root: PathBuf,
    pub settings: Mutex<Settings>,
    pub edit: Edit,
}

impl AppState {
    pub fn settings_path(&self) -> PathBuf {
        self.root.join("settings.json")
    }
    pub fn active(&self) -> Option<String> {
        self.settings.lock().unwrap().active.clone()
    }
    pub fn save_settings(&self) {
        let _ = self.settings.lock().unwrap().save(&self.settings_path());
    }
}

/// URL of a page bundled in the app (differs by platform: WebView2 serves it from http://tauri.localhost).
pub fn app_url(page: &str) -> Url {
    let base = if cfg!(windows) { "http://tauri.localhost/" } else { "tauri://localhost/" };
    Url::parse(&format!("{base}{page}")).expect("app url")
}

fn is_bundled(url: &Url) -> bool {
    url.scheme() == "tauri" || url.host_str() == Some("tauri.localhost") || url.as_str() == "about:blank"
}

pub fn run() {
    let mut b = tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| {
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.unminimize();
                let _ = w.show();
                let _ = w.set_focus();
            }
        }))
        .plugin(tauri_plugin_window_state::Builder::default().build())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_opener::init());
    b = b.invoke_handler(tauri::generate_handler![
        commands::desktop_info,
        commands::open_in_app,
        commands::edit_sessions,
        commands::stop_edit,
        commands::retry_save,
        commands::save_copy_as,
        commands::download_folder,
        commands::set_download_folder,
        commands::change_portal,
        commands::first_run_state,
        commands::connect_portal,
        commands::forget_portal,
        commands::reload_portal,
    ]);
    b.setup(|app| {
        let root = app.path().local_data_dir()?.join("EasyFTP");
        std::fs::create_dir_all(&root)?;
        let settings = Settings::load(&root.join("settings.json"));
        let edit = edit::EditManager::start(app.handle().clone(), root.clone());
        let active = settings.active.clone();
        app.manage(AppState { root, settings: Mutex::new(settings), edit });

        // The portal origin (and only it) may call the native commands.
        if let Some(o) = &active {
            portal_acl::allow_portal(app.handle(), o)?;
        }

        let start = match &active {
            Some(o) => WebviewUrl::External(Url::parse(&format!("{o}/"))?),
            None => WebviewUrl::App("index.html".into()),
        };
        let nav_app = app.handle().clone();
        let new_app = app.handle().clone();
        let dl_app = app.handle().clone();
        let base = WebviewWindowBuilder::new(app, "main", start)
            .title("EasyFTP")
            .inner_size(1280.0, 820.0)
            .min_inner_size(1024.0, 700.0);
        // Hardware-accelerate the 3D/CAD viewer even on WebView2's blocklisted (older integrated) GPUs.
        // Re-states wry's default feature disables because setting browser args overrides them.
        #[cfg(windows)]
        let base = base.additional_browser_args(
            "--disable-features=msWebOOUI,msPdfOOUI,msSmartScreenProtection --ignore-gpu-blocklist",
        );
        let win = base
            .on_navigation(move |url| {
                if is_bundled(url) {
                    return true;
                }
                let active = nav_app.state::<AppState>().active();
                if active.map(|o| origin::same_origin(url, &o)).unwrap_or(false) {
                    return true;
                }
                if matches!(url.scheme(), "http" | "https" | "mailto") {
                    use tauri_plugin_opener::OpenerExt;
                    let _ = nav_app.opener().open_url(url.as_str(), None::<&str>);
                }
                false
            })
            .on_new_window(move |url, _features| {
                let active = new_app.state::<AppState>().active();
                if active.map(|o| origin::same_origin(&url, &o)).unwrap_or(false) {
                    if let Some(w) = new_app.get_webview_window("main") {
                        let _ = w.navigate(url);
                    }
                } else if matches!(url.scheme(), "http" | "https") {
                    use tauri_plugin_opener::OpenerExt;
                    let _ = new_app.opener().open_url(url.as_str(), None::<&str>);
                }
                tauri::webview::NewWindowResponse::Deny
            })
            .on_download(move |_wv, event| downloads::handle(&dl_app, event))
            .on_document_title_changed(|w, title| {
                #[cfg(feature = "e2e")]
                eprintln!("E2E_TITLE {title}");
                let _ = w.set_title(&title);
            })
            .build()?;
        if let Ok(theme) = win.theme() {
            let c = if theme == tauri::Theme::Dark { tauri::window::Color(19, 22, 25, 255) } else { tauri::window::Color(255, 255, 255, 255) };
            let _ = win.set_background_color(Some(c));
        }
        // Preflight: an unreachable portal gets our own page instead of the engine's error page.
        if let Some(o) = active {
            let h = app.handle().clone();
            tauri::async_runtime::spawn(async move {
                if portal::check_meta(&o).await.is_err() {
                    commands::show_offline(&h, &o);
                }
            });
        }
        #[cfg(feature = "e2e")]
        e2e::install(app.handle());
        Ok(())
    })
    .on_window_event(|window, event| {
        if let tauri::WindowEvent::CloseRequested { api, .. } = event {
            let app = window.app_handle().clone();
            let st = app.state::<AppState>();
            if st.edit.has_pending() {
                api.prevent_close();
                use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
                app.dialog()
                    .message("Some changes have not been saved to the portal yet. They are kept on this PC and will be sent the next time EasyFTP runs, but they are not on the portal until then.")
                    .title("Quit EasyFTP?")
                    .kind(MessageDialogKind::Warning)
                    .buttons(MessageDialogButtons::OkCancelCustom("Quit anyway".into(), "Keep open".into()))
                    .show(move |quit| {
                        if quit {
                            app.exit(0);
                        }
                    });
            }
        }
    })
    .run(tauri::generate_context!())
    .expect("error while running EasyFTP");
}

#[cfg(feature = "e2e")]
mod e2e {
    //! Linux smoke-test hook: runs the script named by EASYFTP_E2E_SCRIPT inside the portal page after each load.
    //! Results come back through document.title (logged by on_document_title_changed). Not in release builds.
    use tauri::{AppHandle, Manager};
    pub fn install(app: &AppHandle) {
        let Ok(path) = std::env::var("EASYFTP_E2E_SCRIPT") else { return };
        let script = std::fs::read_to_string(path).unwrap_or_default();
        let app = app.clone();
        std::thread::spawn(move || {
            std::thread::sleep(std::time::Duration::from_secs(6));
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.eval(&script);
            }
        });
    }
}
