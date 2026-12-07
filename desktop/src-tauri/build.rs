// SPDX-License-Identifier: AGPL-3.0-only
// The app manifest turns every command into an explicit permission (allow-<command>), so no command is
// reachable unless a capability grants it: the bundled pages get one set (capabilities/bundled.json),
// the portal origin another (built at runtime, see src/portal_acl.rs).
fn main() {
    tauri_build::try_build(
        tauri_build::Attributes::new().app_manifest(tauri_build::AppManifest::new().commands(&[
            "desktop_info",
            "open_in_app",
            "edit_sessions",
            "stop_edit",
            "retry_save",
            "save_copy_as",
            "download_folder",
            "set_download_folder",
            "change_portal",
            "first_run_state",
            "connect_portal",
            "forget_portal",
            "reload_portal",
        ])),
    )
    .expect("tauri build failed");
}
