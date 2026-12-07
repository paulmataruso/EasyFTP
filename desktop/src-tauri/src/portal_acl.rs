// SPDX-License-Identifier: AGPL-3.0-only
//! The security boundary: a capability built at runtime for exactly the stored portal origin.

use tauri::ipc::CapabilityBuilder;
use tauri::{AppHandle, Manager};

/// The commands web content on the portal origin may call (the contract with the web app).
pub const PORTAL_PERMISSIONS: &[&str] = &[
    "allow-desktop-info",
    "allow-open-in-app",
    "allow-edit-sessions",
    "allow-stop-edit",
    "allow-retry-save",
    "allow-save-copy-as",
    "allow-download-folder",
    "allow-set-download-folder",
    "allow-change-portal",
];

pub fn capability_id(origin: &str) -> String {
    format!("portal-{}", crate::origin::origin_dir_name(origin))
}

pub fn allow_portal(app: &AppHandle, origin: &str) -> tauri::Result<()> {
    let mut cap = CapabilityBuilder::new(capability_id(origin)).remote(format!("{origin}/*")).window("main");
    for p in PORTAL_PERMISSIONS {
        cap = cap.permission(*p);
    }
    app.add_capability(cap)
}

#[cfg(test)]
mod tests {
    #[test]
    fn contract_commands_only() {
        assert_eq!(super::PORTAL_PERMISSIONS.len(), 9);
        assert!(!super::PORTAL_PERMISSIONS.iter().any(|p| p.contains("connect") || p.contains("first-run") || p.contains("forget") || p.contains("reload")));
        assert_eq!(super::capability_id("http://127.0.0.1:56611"), "portal-http_127.0.0.1_56611");
    }
}
