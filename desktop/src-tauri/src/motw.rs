// SPDX-License-Identifier: AGPL-3.0-only
//! Mark of the Web: edit-cache files keep the Internet zone mark a browser download would carry, so Office
//! opens them in Protected View and blocks internet macros.

use std::path::Path;

pub fn zone_identifier(portal: &str) -> String {
    format!("[ZoneTransfer]\r\nZoneId=3\r\nReferrerUrl={portal}/\r\nHostUrl={portal}/\r\n")
}

/// Write the `Zone.Identifier` alternate data stream (Windows only; a no-op elsewhere).
pub fn mark(path: &Path, portal: &str) -> std::io::Result<()> {
    #[cfg(windows)]
    {
        let mut ads = path.as_os_str().to_os_string();
        ads.push(":Zone.Identifier");
        std::fs::write(ads, zone_identifier(portal))
    }
    #[cfg(not(windows))]
    {
        let _ = (path, portal);
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn content_is_internet_zone_with_portal() {
        let z = zone_identifier("http://192.168.1.50");
        assert!(z.starts_with("[ZoneTransfer]\r\nZoneId=3\r\n"));
        assert!(z.contains("ReferrerUrl=http://192.168.1.50/") && z.contains("HostUrl=http://192.168.1.50/"));
    }

    #[test]
    fn noop_off_windows() {
        let dir = tempfile::tempdir().unwrap();
        let f = dir.path().join("a.pdf");
        std::fs::write(&f, b"x").unwrap();
        mark(&f, "http://x").unwrap();
    }
}
