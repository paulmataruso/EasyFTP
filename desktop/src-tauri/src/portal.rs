// SPDX-License-Identifier: AGPL-3.0-only
//! Talking to the portal from Rust: the webview's session cookie, node metadata, content download and the
//! tus save-back. Mirrors web/src/features/files/tusDriver.ts and internal/httpapi/h_uploads.go.

use crate::conflict::Version;
use crate::outcome::{parse_problem, Problem};
use base64::Engine;
use futures_util::StreamExt;
use serde::Deserialize;
use std::path::Path;
use std::time::Duration;
use tauri::{AppHandle, Manager};
use tokio::io::{AsyncReadExt, AsyncSeekExt, AsyncWriteExt};

pub const USER_AGENT: &str = concat!("EasyFTP-Desktop/", env!("CARGO_PKG_VERSION"));

/// A failed exchange. `status` 0 means the connection itself failed.
#[derive(Debug, Clone)]
pub struct HttpFail {
    pub status: u16,
    pub problem: Problem,
}

impl HttpFail {
    pub fn net(e: impl std::fmt::Display) -> Self {
        HttpFail { status: 0, problem: Problem { code: None, detail: Some(e.to_string()), title: None } }
    }
    pub fn code(&self) -> Option<&str> {
        self.problem.code.as_deref()
    }
    pub fn detail(&self) -> Option<&str> {
        self.problem.detail.as_deref()
    }
}

#[derive(Debug, Clone, Deserialize)]
pub struct Node {
    pub id: String,
    pub project_id: String,
    #[serde(default)]
    pub parent_id: Option<String>,
    pub kind: String,
    pub name: String,
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub size_bytes: Option<i64>,
    #[serde(default)]
    pub modified_at: String,
    #[serde(default)]
    pub sha256: Option<String>,
    #[serde(default)]
    pub scan_status: Option<String>,
    #[serde(default)]
    pub download_blocked_reason: Option<String>,
    #[serde(default)]
    pub version_count: i64,
    #[serde(default)]
    pub permissions: Vec<String>,
}

impl Node {
    pub fn version(&self) -> Version {
        Version { modified_at: self.modified_at.clone(), version_count: self.version_count, sha256: self.sha256.clone() }
    }
    pub fn can(&self, p: &str) -> bool {
        self.permissions.iter().any(|x| x == p)
    }
}

#[derive(Debug, Deserialize)]
struct SessionInfo {
    csrf_token: String,
    user: SessionUser,
}
#[derive(Debug, Deserialize)]
struct SessionUser {
    #[serde(default)]
    display_name: String,
}

#[derive(Debug, Deserialize)]
struct UploadConfig {
    #[serde(default)]
    tus_endpoint: Option<String>,
    #[serde(default)]
    chunk_size_bytes: i64,
}

/// Read the portal's cookies from the webview's own store (one sign-in). Must run on a worker thread or in an
/// async command, never on the main thread (it dispatches to it and waits; deadlocks on Windows).
pub fn cookie_header(app: &AppHandle, origin: &str) -> Result<String, String> {
    let win = app.get_webview_window("main").ok_or("The app window is not available.")?;
    let url = url::Url::parse(&format!("{origin}/")).map_err(|e| e.to_string())?;
    let cookies = win.cookies_for_url(url).map_err(|e| e.to_string())?;
    Ok(cookies.iter().map(|c| format!("{}={}", c.name(), c.value())).collect::<Vec<_>>().join("; "))
}

pub struct Ctx {
    pub origin: String,
    cookie: String,
    http: reqwest::Client,
}

pub struct Who {
    pub csrf: String,
    pub display_name: String,
}

pub fn client() -> reqwest::Client {
    reqwest::Client::builder()
        .user_agent(USER_AGENT)
        .connect_timeout(Duration::from_secs(10))
        .read_timeout(Duration::from_secs(60))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .expect("http client")
}

/// `GET <origin>/api/v1/meta` must answer like an EasyFTP portal (it has api_version). Returns the version.
pub async fn check_meta(origin: &str) -> Result<String, String> {
    let c = reqwest::Client::builder()
        .user_agent(USER_AGENT)
        .timeout(Duration::from_secs(8))
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|e| e.to_string())?;
    let r = c.get(format!("{origin}/api/v1/meta")).send().await.map_err(|e| {
        if e.is_connect() || e.is_timeout() {
            format!("Could not reach {origin}. Check the address and your connection.")
        } else {
            format!("Could not connect to {origin} securely. If it uses a self-signed certificate, it must be trusted on this PC.")
        }
    })?;
    if !r.status().is_success() {
        return Err(format!("{origin} answered, but it does not look like an EasyFTP portal."));
    }
    let v: serde_json::Value = r.json().await.map_err(|_| format!("{origin} answered, but it does not look like an EasyFTP portal."))?;
    if v.get("api_version").and_then(|x| x.as_str()).is_none() {
        return Err(format!("{origin} answered, but it does not look like an EasyFTP portal."));
    }
    Ok(v.get("version").and_then(|x| x.as_str()).unwrap_or("").to_string())
}

impl Ctx {
    pub fn new(origin: &str, cookie: String) -> Self {
        Ctx { origin: origin.to_string(), cookie, http: client() }
    }
    pub fn cookie_names(&self) -> Vec<String> {
        self.cookie.split("; ").map(|c| c.split('=').next().unwrap_or("").to_string()).collect()
    }
    pub fn has_cookie(&self) -> bool {
        !self.cookie.is_empty()
    }

    fn req(&self, m: reqwest::Method, url: &str) -> reqwest::RequestBuilder {
        self.http.request(m, url).header("Cookie", &self.cookie).header("Origin", &self.origin)
    }

    async fn fail(r: reqwest::Response) -> HttpFail {
        let status = r.status().as_u16();
        let body = r.text().await.unwrap_or_default();
        HttpFail { status, problem: parse_problem(&body) }
    }

    async fn get_json<T: serde::de::DeserializeOwned>(&self, path: &str) -> Result<T, HttpFail> {
        let r = self.req(reqwest::Method::GET, &format!("{}/api/v1{}", self.origin, path)).header("Accept", "application/json").send().await.map_err(HttpFail::net)?;
        if !r.status().is_success() {
            return Err(Self::fail(r).await);
        }
        r.json().await.map_err(HttpFail::net)
    }

    pub async fn who(&self) -> Result<Who, HttpFail> {
        if !self.has_cookie() {
            return Err(HttpFail { status: 401, problem: Problem::default() });
        }
        let s: SessionInfo = self.get_json("/auth/session").await?;
        Ok(Who { csrf: s.csrf_token, display_name: s.user.display_name })
    }

    pub async fn node_by_path(&self, project_id: &str, path: &str) -> Result<Node, HttpFail> {
        let q = url::form_urlencoded::Serializer::new(String::new()).append_pair("path", path).finish();
        self.get_json(&format!("/projects/{project_id}/nodes/by-path?{q}")).await
    }

    pub async fn node(&self, id: &str) -> Result<Node, HttpFail> {
        self.get_json(&format!("/nodes/{id}")).await
    }

    /// Stream `GET /files/{id}/content` into `dest` (via a .part file).
    pub async fn download(&self, id: &str, dest: &Path) -> Result<(), HttpFail> {
        let r = self.req(reqwest::Method::GET, &format!("{}/api/v1/files/{id}/content", self.origin)).send().await.map_err(HttpFail::net)?;
        if !r.status().is_success() {
            return Err(Self::fail(r).await);
        }
        let part = dest.with_extension("easyftp-part");
        let mut f = tokio::fs::File::create(&part).await.map_err(HttpFail::net)?;
        let mut s = r.bytes_stream();
        while let Some(chunk) = s.next().await {
            let b = chunk.map_err(HttpFail::net)?;
            f.write_all(&b).await.map_err(HttpFail::net)?;
        }
        f.flush().await.map_err(HttpFail::net)?;
        drop(f);
        tokio::fs::rename(&part, dest).await.map_err(HttpFail::net)
    }

    async fn upload_config(&self) -> (String, u64) {
        match self.get_json::<UploadConfig>("/uploads/config").await {
            Ok(c) => (c.tus_endpoint.filter(|e| e.starts_with('/')).unwrap_or_else(|| "/uploads/".into()), if c.chunk_size_bytes > 0 { c.chunk_size_bytes as u64 } else { 32 << 20 }),
            Err(_) => ("/uploads/".into(), 32 << 20),
        }
    }

    /// tus 1.0.0 upload of `file`. `resume` is the URL of an interrupted upload; `on_url` is told the upload URL
    /// as soon as it exists so the queue can persist it.
    pub async fn tus_upload(&self, csrf: &str, file: &Path, meta: &[(&str, String)], resume: Option<String>, on_url: impl Fn(&str)) -> Result<(), HttpFail> {
        let (endpoint, chunk) = self.upload_config().await;
        let len = tokio::fs::metadata(file).await.map_err(HttpFail::net)?.len();
        let tus = |m: reqwest::Method, url: &str| self.req(m, url).header("Tus-Resumable", "1.0.0").header("X-CSRF-Token", csrf);

        let mut url: Option<String> = None;
        let mut offset = 0u64;
        if let Some(u) = resume {
            let r = tus(reqwest::Method::HEAD, &u).send().await.map_err(HttpFail::net)?;
            if r.status().is_success() {
                let off = r.headers().get("Upload-Offset").and_then(|v| v.to_str().ok()).and_then(|v| v.parse::<u64>().ok());
                let l = r.headers().get("Upload-Length").and_then(|v| v.to_str().ok()).and_then(|v| v.parse::<u64>().ok());
                if let (Some(off), Some(l)) = (off, l) {
                    if l == len && off <= len {
                        url = Some(u);
                        offset = off;
                    }
                }
            } else if r.status().as_u16() == 401 || r.status().as_u16() == 403 {
                return Err(Self::fail(r).await);
            }
        }
        let url = match url {
            Some(u) => u,
            None => {
                let enc = base64::engine::general_purpose::STANDARD;
                let md = meta.iter().map(|(k, v)| if v.is_empty() { (*k).to_string() } else { format!("{k} {}", enc.encode(v)) }).collect::<Vec<_>>().join(",");
                let r = tus(reqwest::Method::POST, &format!("{}{}", self.origin, endpoint)).header("Upload-Length", len.to_string()).header("Upload-Metadata", md).header("Content-Length", "0").send().await.map_err(HttpFail::net)?;
                if r.status().as_u16() != 201 {
                    return Err(Self::fail(r).await);
                }
                let loc = r.headers().get("Location").and_then(|v| v.to_str().ok()).ok_or_else(|| HttpFail::net("the portal gave no upload address"))?.to_string();
                let base = url::Url::parse(&format!("{}/", self.origin)).map_err(HttpFail::net)?;
                let abs = base.join(&loc).map_err(HttpFail::net)?;
                if abs.origin() != base.origin() {
                    return Err(HttpFail::net("the portal pointed the upload at another site"));
                }
                on_url(abs.as_str());
                abs.to_string()
            }
        };
        if len == 0 {
            // A zero-length upload is complete once created.
            return Ok(());
        }
        let mut f = tokio::fs::File::open(file).await.map_err(HttpFail::net)?;
        while offset < len {
            let n = chunk.min(len - offset) as usize;
            let mut buf = vec![0u8; n];
            f.seek(std::io::SeekFrom::Start(offset)).await.map_err(HttpFail::net)?;
            f.read_exact(&mut buf).await.map_err(HttpFail::net)?;
            let r = tus(reqwest::Method::PATCH, &url).header("Upload-Offset", offset.to_string()).header("Content-Type", "application/offset+octet-stream").body(buf).send().await.map_err(HttpFail::net)?;
            if r.status().as_u16() != 204 && r.status().as_u16() != 200 {
                return Err(Self::fail(r).await);
            }
            offset = r.headers().get("Upload-Offset").and_then(|v| v.to_str().ok()).and_then(|v| v.parse::<u64>().ok()).unwrap_or(offset + n as u64);
        }
        Ok(())
    }
}

/// Metadata for a save-back upload (the keys the web app sends; see h_uploads.go upMetadataKeys).
pub fn save_metadata(node: &Node, file_name: &str, conflict: &str, client_mtime: Option<String>) -> Vec<(&'static str, String)> {
    let mut m = vec![
        ("project_id", node.project_id.clone()),
        ("parent_node_id", node.parent_id.clone().unwrap_or_default()),
        ("filename", file_name.to_string()),
        ("conflict", conflict.to_string()),
    ];
    if let Some(t) = client_mtime {
        m.push(("client_mtime", t));
    }
    m
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn metadata_uses_web_app_keys() {
        let n = Node {
            id: "n".into(),
            project_id: "p".into(),
            parent_id: None,
            kind: "file".into(),
            name: "a.pdf".into(),
            path: "/a.pdf".into(),
            size_bytes: Some(1),
            modified_at: "t".into(),
            sha256: None,
            scan_status: None,
            download_blocked_reason: None,
            version_count: 1,
            permissions: vec!["upload".into(), "overwrite".into()],
        };
        let m = save_metadata(&n, "a.pdf", "replace", Some("2026-01-01T00:00:00Z".into()));
        let keys: Vec<_> = m.iter().map(|(k, _)| *k).collect();
        assert_eq!(keys, vec!["project_id", "parent_node_id", "filename", "conflict", "client_mtime"]);
        assert_eq!(m[1].1, "");
        assert!(n.can("overwrite") && !n.can("delete"));
    }
}
