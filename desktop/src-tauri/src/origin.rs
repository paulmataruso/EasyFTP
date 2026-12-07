// SPDX-License-Identifier: AGPL-3.0-only
//! Portal address handling: normalisation to an origin, and the installer-name hint.

use url::Url;

/// Normalise what a person typed into `scheme://host[:port]` (lower-case, default ports dropped, no
/// path/query/fragment/credentials). A bare host gets `https://`.
pub fn normalize_origin(input: &str) -> Result<String, String> {
    let t = input.trim();
    if t.is_empty() {
        return Err("Type the portal address first.".into());
    }
    let with_scheme = if t.contains("://") { t.to_string() } else { format!("https://{t}") };
    origin_of(&with_scheme)
}

/// Candidate origins to try for what was typed: when no scheme was given, https first then http.
pub fn candidates(input: &str) -> Result<Vec<String>, String> {
    let t = input.trim();
    if t.contains("://") {
        return Ok(vec![normalize_origin(t)?]);
    }
    let https = normalize_origin(t)?;
    let http = origin_of(&format!("http://{t}"))?;
    Ok(vec![https, http])
}

fn origin_of(s: &str) -> Result<String, String> {
    let u = Url::parse(s).map_err(|_| "That does not look like a web address.".to_string())?;
    if u.scheme() != "http" && u.scheme() != "https" {
        return Err("The portal address must start with http:// or https://.".into());
    }
    let host = u.host_str().ok_or_else(|| "That does not look like a web address.".to_string())?;
    if host.is_empty() {
        return Err("That does not look like a web address.".into());
    }
    let mut out = format!("{}://{}", u.scheme(), host);
    if let Some(p) = u.port() {
        out.push_str(&format!(":{p}"));
    }
    Ok(out)
}

/// Parse an installer file name such as `EasyFTP-Setup--http--192.168.1.50.exe` or
/// `EasyFTP-Setup--https--files.acme.com--8443 (1).exe` into an origin.
pub fn parse_installer_hint(file_name: &str) -> Option<String> {
    let base = file_name.trim().rsplit(['/', '\\']).next()?.trim();
    let lower = base.to_ascii_lowercase();
    let stem = if lower.ends_with(".exe") { &base[..base.len() - 4] } else { base };
    let stem = strip_dup_suffix(stem.trim());
    let rest = stem.strip_prefix("EasyFTP-Setup--").or_else(|| stem.strip_prefix("easyftp-setup--"))?;
    let parts: Vec<&str> = rest.split("--").collect();
    if parts.len() < 2 || parts.len() > 3 {
        return None;
    }
    let scheme = parts[0].to_ascii_lowercase();
    if scheme != "http" && scheme != "https" {
        return None;
    }
    let host = parts[1];
    if host.is_empty() || !host.chars().all(|c| c.is_ascii_alphanumeric() || c == '.' || c == '-') || host.starts_with(['.', '-']) {
        return None;
    }
    let mut s = format!("{scheme}://{host}");
    if let Some(p) = parts.get(2) {
        let n: u32 = p.parse().ok()?;
        if n == 0 || n > 65535 {
            return None;
        }
        s.push_str(&format!(":{n}"));
    }
    normalize_origin(&s).ok()
}

/// Remove a browser's " (1)" / "(2)" duplicate suffix.
fn strip_dup_suffix(s: &str) -> &str {
    let t = s.trim_end();
    if let Some(open) = t.rfind('(') {
        let inner = &t[open + 1..];
        if t.ends_with(')') && inner[..inner.len() - 1].chars().all(|c| c.is_ascii_digit()) && inner.len() > 1 {
            return t[..open].trim_end_matches([' ', '-', '_']);
        }
    }
    t
}

/// The portal origin as a directory-safe name (for the edit cache).
pub fn origin_dir_name(origin: &str) -> String {
    origin.replace("://", "_").replace(':', "_").chars().map(|c| if c.is_ascii_alphanumeric() || c == '.' || c == '-' || c == '_' { c } else { '_' }).collect()
}

/// Same origin (scheme, host, port) test used by navigation pinning.
pub fn same_origin(url: &Url, origin: &str) -> bool {
    match Url::parse(origin) {
        Ok(o) => o.scheme() == url.scheme() && o.host_str() == url.host_str() && o.port_or_known_default() == url.port_or_known_default(),
        Err(_) => false,
    }
}

pub fn is_insecure(origin: &str) -> bool {
    origin.starts_with("http://")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normalises() {
        assert_eq!(normalize_origin("Files.Acme.com").unwrap(), "https://files.acme.com");
        assert_eq!(normalize_origin("http://192.168.1.50/").unwrap(), "http://192.168.1.50");
        assert_eq!(normalize_origin("  https://files.acme.com:443/app?x=1#y ").unwrap(), "https://files.acme.com");
        assert_eq!(normalize_origin("http://host:80").unwrap(), "http://host");
        assert_eq!(normalize_origin("http://127.0.0.1:56611/a/b").unwrap(), "http://127.0.0.1:56611");
        assert_eq!(normalize_origin("https://user:pw@files.acme.com:8443").unwrap(), "https://files.acme.com:8443");
        assert_eq!(normalize_origin("http://[::1]:8080/").unwrap(), "http://[::1]:8080");
    }

    #[test]
    fn rejects() {
        assert!(normalize_origin("").is_err());
        assert!(normalize_origin("ftp://files.acme.com").is_err());
        assert!(normalize_origin("javascript:alert(1)").is_err());
        assert!(normalize_origin("http://").is_err());
    }

    #[test]
    fn candidate_order() {
        assert_eq!(candidates("192.168.1.50").unwrap(), vec!["https://192.168.1.50", "http://192.168.1.50"]);
        assert_eq!(candidates("http://192.168.1.50").unwrap(), vec!["http://192.168.1.50"]);
    }

    #[test]
    fn hints() {
        assert_eq!(parse_installer_hint("EasyFTP-Setup--http--192.168.1.50.exe").as_deref(), Some("http://192.168.1.50"));
        assert_eq!(parse_installer_hint("EasyFTP-Setup--https--files.acme.com--8443.exe").as_deref(), Some("https://files.acme.com:8443"));
        assert_eq!(parse_installer_hint("EasyFTP-Setup--https--files.acme.com.exe").as_deref(), Some("https://files.acme.com"));
        assert_eq!(parse_installer_hint("EasyFTP-Setup--https--files.acme.com (1).exe").as_deref(), Some("https://files.acme.com"));
        assert_eq!(parse_installer_hint("EasyFTP-Setup--http--192.168.1.50--8080(2).exe").as_deref(), Some("http://192.168.1.50:8080"));
        assert_eq!(parse_installer_hint(r"C:\Users\me\Downloads\EasyFTP-Setup--http--10.0.0.5.exe").as_deref(), Some("http://10.0.0.5"));
        assert_eq!(parse_installer_hint("EasyFTP-Setup--HTTPS--Files.Acme.com\n").as_deref(), Some("https://files.acme.com"));
    }

    #[test]
    fn hints_rejected() {
        assert_eq!(parse_installer_hint("EasyFTP-Setup-0.1.0-x64.exe"), None);
        assert_eq!(parse_installer_hint("EasyFTP-Setup--ftp--host.exe"), None);
        assert_eq!(parse_installer_hint("EasyFTP-Setup--http--ho st.exe"), None);
        assert_eq!(parse_installer_hint("EasyFTP-Setup--http--host--99999.exe"), None);
        assert_eq!(parse_installer_hint("EasyFTP-Setup--http--host--abc.exe"), None);
        assert_eq!(parse_installer_hint("EasyFTP-Setup--http--.exe"), None);
        assert_eq!(parse_installer_hint("Other.exe"), None);
    }

    #[test]
    fn dir_names_and_same_origin() {
        assert_eq!(origin_dir_name("http://127.0.0.1:56611"), "http_127.0.0.1_56611");
        let u = Url::parse("https://files.acme.com/a/b").unwrap();
        assert!(same_origin(&u, "https://files.acme.com"));
        assert!(same_origin(&u, "https://files.acme.com:443"));
        assert!(!same_origin(&u, "http://files.acme.com"));
        assert!(!same_origin(&u, "https://files.acme.com:8443"));
        assert!(!same_origin(&Url::parse("https://files.acme.com.evil.io/").unwrap(), "https://files.acme.com"));
    }
}
