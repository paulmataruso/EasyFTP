# EasyFTP for Windows: desktop app plan

Status: v2 (2026-12-07), revised after an independent critique (§10); version 0.1.0 built, see §11 for what differs from the plan and what still needs a Windows PC.

## 1. Goal

A Windows app anyone with an EasyFTP account can download from their portal, install without admin rights, sign in to, and use exactly like the web app: same screens, same themes and branding, same permissions. It must feel fast and modern, and it must do the things a browser tab can't do well:

- its own window and taskbar icon, staying signed in between launches;
- downloads of large files and whole folders straight to a chosen folder, with progress and resume;
- **Open in desktop app**: open a drawing or document in its Windows program (Acrobat, AutoCAD, Word…), and when the user saves, the change goes back to the portal as a new version;
- native notifications ("Download finished", "Saved to the portal").

It replaces Windows mapped WebDAV drives for most people, which are limited to 50 MB per file by default and need HTTPS or a registry change.

Out of scope for v1 (later phases, §9): dragging files out of the app to Explorer, a real drive letter (Cloud Files API), `easyftp://` links, tray icon, native ARM64 build, silent self-update.

## 2. Stack

**Tauri 2** (Rust shell, system WebView2 on Windows 10/11).

| Option | Reuse of the React app | Installer | Memory | Build from Linux | Verdict |
|---|---|---|---|---|---|
| Tauri 2 | 100% | ~5-10 MB | ~60-120 MB | NSIS via cargo-xwin (experimental) | chosen |
| Electron | 100% | ~90-150 MB | 200-350 MB | electron-builder + Wine | fallback |
| Wails (Go) | 100% | ~8 MB | like Tauri | yes | weaker plugin ecosystem (dialogs, updater, opener) |
| WinUI 3 / WPF + WebView2 | 100% | small | moderate | no (needs Windows tooling) | rejected: no Windows build host |
| Flutter, Avalonia, MAUI | rewrite | – | – | – | rejected: not an exact duplicate |

Rust is new to the repo; the shell is small (a few hundred lines) and isolated in `desktop/`.

## 3. Architecture: the window shows the portal itself

The app window loads the user's portal URL (for example `http://192.168.1.50/`) directly. The UI is the server's own web app:

- always the same version as the server: no UI updates to ship, no API version skew;
- cookies, CSRF and the Origin check behave exactly as in a browser, because the page origin *is* the portal;
- branding and themes come from the server as today.

The rejected alternative (UI bundled in the app, API called cross-origin from `http://tauri.localhost`) breaks SameSite cookies and the Origin check, needs CORS, and drifts from the server version.

### First run

A small page bundled in the app asks for the portal address. Nobody should have to type it: the portal's download link names the installer after the portal (`EasyFTP-Setup--http--192.168.1.50.exe`, `EasyFTP-Setup--https--files.acme.com.exe`; a browser's " (1)" suffix is tolerated), an NSIS post-install hook reads its own file name and leaves the address as a hint, and the first-run page shows it pre-filled for the user to confirm. The shell normalises the address (scheme, no path), checks `GET /api/v1/meta` returns an EasyFTP answer, stores the origin, and navigates there. Several portals are remembered (contractors work for several companies); **Change portal** returns to this page. When the portal is not HTTPS, the page says so plainly. Self-signed HTTPS needs the certificate trusted on the PC (WebView2 refuses it otherwise); the offline page says so.

### Native bridge (the security boundary)

Native commands are exposed only to the stored portal origin, using a Tauri capability built at runtime for that exact origin (`CapabilityBuilder::remote(origin)` with the `dynamic-acl` feature), never a wildcard; `withGlobalTauri` stays off. No generic filesystem or shell plugin is exposed to web content. The window never leaves the portal: `on_navigation` allows only the stored origin (other sites open in the default browser), new-window requests follow the same rule, and the portal's CSP (`frame-ancestors 'none'`, same-origin frames only) keeps foreign iframes out. On a plain-HTTP portal, where anyone on the network could tamper with pages, every command that opens a program asks for native confirmation naming the file and the portal. Commands (all arguments validated in Rust):

| Command | What it does | Guard rails |
|---|---|---|
| `desktop_info` | Shell version, OS, update availability | read-only |
| `open_in_app(node_id)` | Download the file to the app's edit cache, open it in its default program, watch it | file fetched by Rust from the portal origin only; path chosen by Rust; only document types (§5.3); never executables or scripts; native confirmation on HTTP portals |
| `edit_sessions()` / `stop_edit(node_id)` / `retry_save(node_id)` / `save_copy_as(node_id)` | List, end, retry or rescue watched files | edit cache only; "save copy as" uses a native Save dialog |
| `set_download_folder()` / `change_portal()` | Native folder picker; back to first run | no paths from web content |

Downloads need no command: WebView2 download events are intercepted by the shell (§5.1).

The web app detects the shell (`window.__TAURI_INTERNALS__` plus `desktop_info`) and shows desktop-only actions only there: **Open in desktop app** on files, and in the user menu **Files open for editing**, **Download folder…**, **Change portal** and **About this app**. No native menu bar: everything stays in the portal's own modern UI.

### Session

The shell uses the webview's own cookie store (`Webview::cookies_for_url`, which returns HttpOnly cookies; called only from async commands or worker threads, since it deadlocks on the main thread on Windows) when Rust calls the portal (edit-cache download and save-back upload), so there is one sign-in. The session cookie is `ef_session` over HTTP and `__Host-ef_session` over HTTPS. Unsafe requests from Rust send exactly the portal `Origin` and the CSRF token from `GET /api/v1/auth/session`. Session length is the server's; when it expires mid-edit, saves wait in the queue and the app asks the user to sign in again, then retries.

## 4. Look and feel

- Same UI and themes (it is the web app). Window title follows the page title ("Files · Harbor Builders").
- Native window with remembered size, position and maximised state; minimum 1024×700.
- While the portal loads: the window background matches the theme (no white flash); a bundled "Can't reach your portal" page with **Try again** and **Change portal** replaces WebView2's error page.
- Links to other sites open in the default browser. `target=_blank` portal links open in the same window.
- Release builds: no developer tools; standard text context menu kept (copy/paste).
- Zoom with Ctrl +/-/0; printing via Ctrl+P works (WebView2).

## 5. Native features

### 5.1 Downloads

The web app's download buttons (single file, several items as a streaming zip, folder) already produce plain `GET` downloads. WebView2 itself does the transfer (it already streams to disk, shows progress, keeps the session cookie and applies the Mark of the Web). The shell's `on_download` handler only sets the destination: the remembered download folder (default `Downloads\EasyFTP`, changed with **Download folder…**), never a dialog per file, with Windows-safe names (reserved names, long paths) and no overwrites (`name (2).ext`). When a download finishes, a notification offers **Show in folder**. A custom resumable downloader is deferred (§9).

### 5.2 Uploads

Unchanged: the web app's tus uploads run inside WebView2, including drag and drop from Explorer into the window.

### 5.3 Open in desktop app (edit and save back)

1. **Open in desktop app** on a file (needs download permission; save-back also needs upload and overwrite permission, otherwise it opens a read-only copy and says so).
2. Rust downloads it to `%LOCALAPPDATA%\EasyFTP\edit\<portal>\<node>\<name>` and records the version it opened. The file keeps the **Mark of the Web**, exactly like a browser download, so Office opens it in Protected View with **Enable Editing** and blocks internet macros; files clients upload are never trusted more than a browser would trust them.
3. Allowed types only: documents, drawings, images and text (pdf, dwg, dxf, dwf, rvt, ifc, docx, xlsx, pptx, doc, xls, ppt, rtf, odt, ods, txt, csv, jpg, jpeg, png, tif, tiff, heic). Refused: executables, installers, scripts, shortcuts, macro-enabled Office files (docm, xlsm, pptm), AutoLISP (lsp, fas, vlx) and files without an extension. No default program installed: "Windows has no program for .xyz files".
4. The watcher watches the file's folder, not just the file, because Office, Acrobat and AutoCAD save by writing a temporary file and renaming it. It ignores lock and backup files (`~$*`, `*.tmp`, `*.bak`, `*.dwl`, `*.dwl2`, `*.sv$`), waits until the file is 2 s stable and readable, coalesces quick successive saves, and keeps at most one pending upload per file (always the latest content).
5. Each save uploads as a new version through the portal's tus endpoint. Before uploading, the shell checks whether the server version changed since the file was opened; if someone else changed it, a native dialog offers **Save as a copy** (default: `name (Dana's copy).ext` next to the original) or **Replace their version** (theirs stays in Versions).
6. Pending saves live in a queue on disk, so quitting the app or losing the network loses nothing; the queue resumes at the next start, and quitting with unsent saves asks first.
7. Every outcome is shown, as a notification and in **Files open for editing**: saved; saved and being virus-scanned (re-opening waits until the scan is clean); signed out (sign in again, then it retries); no longer allowed, project archived or file removed (keep the local copy, offer **Save a copy as…**); too large or type not allowed by the portal's upload rules; out of space or quota. The local copy is never deleted while a save is unsent.
8. An edit session ends when the user chooses **Stop editing**, or after 7 days without changes once every save is confirmed; then its cache folder is removed.

### 5.4 Notifications and single instance

Native toasts for downloads and saves. A second launch focuses the running window.

### 5.5 Updates

The UI updates with the server. The shell itself changes rarely: on start it compares its version with `/downloads/desktop.json` on the portal and offers **Download the new version** (opens the installer link). No silent self-update in v1 (§9).

## 6. Distribution

- The web image serves `/downloads/EasyFTP-Setup-<version>-x64.exe` and `/downloads/desktop.json` (`{version, file, sha256, size}`).
- **Connect a drive or FTP app** gets a first panel, **EasyFTP for Windows**, for everyone: download button (the file is named after the portal, so the app knows where to connect), size, checksum, and what Windows will show. The user menu has **Get the Windows app** when an installer is published; both are hidden inside the app.
- NSIS installer, per-user (no admin), WebView2 bootstrapper embedded (installs WebView2 if a PC lacks it).
- The download link uses the portal-named file name (§3) and the panel shows the installer's SHA-256.
- Unsigned in v1: Windows SmartScreen shows "Windows protected your PC" and users must choose **More info → Run anyway**; some antivirus products are suspicious of new unsigned programs. The panel explains this with the exact clicks. Code signing (an OV certificate, or Azure Artifact Signing where available) should be in place before clients are asked to install it: an owner decision (§9).
- The shell's update check only prompts; it never downloads or runs anything by itself.

## 7. Build

- `desktop/` holds the Tauri project (Rust shell, bundled first-run and offline pages, icons, config).
- `make desktop` builds in a pinned Docker builder image (Rust, cargo-xwin, NSIS, LLVM/LLD, Node): `cargo tauri build --runner cargo-xwin --target x86_64-pc-windows-msvc --bundles nsis`, writes the installer and `desktop.json` to `desktop/dist/` (git-ignored). The web image copies `desktop/dist/` into `/srv/www/downloads/` when present.
- cargo-xwin downloads Microsoft's Windows SDK and CRT, which requires accepting Microsoft's licence terms (owner decision before the first build).
- Pinned: builder image digest, Rust toolchain, `Cargo.lock`, `package-lock.json`, the xwin SDK version. Version stamped from the repo into `tauri.conf.json`, the exe resources and `desktop.json`; an upgrade installs over the previous version in place.
- Disk: the builder, SDK cache and `target/` need about 3-6 GB on a host that also runs the live install (its upload floor is 5% free); everything but the installer is pruned after a build.
- `desktop/dist/` exists in git (`.gitkeep`) so the web image builds without an installer; the Connect panel hides itself when `/downloads/desktop.json` is missing.

## 8. Testing

- Rust unit tests (address normalisation, type allowlist, path handling, resume logic, watcher debounce) run on Linux.
- The same shell builds for Linux (WebKitGTK) for a smoke test under Xvfb: first run, capability scoping, download interception, offline page.
- The web parts (Connect panel, desktop-only actions) get vitest tests and a Playwright check.
- Real Windows testing is by the owner on a Windows PC (install, sign in, download a large file, open in app and save back, upgrade over a previous version). A GitHub Actions Windows runner (build and smoke test) is added when the repo is published.
- Spike first, before building on them: the runtime remote capability for an http origin with a port, `on_download` on `WebviewWindowBuilder`, `cookies_for_url` returning the session cookie, NSIS hooks reading `$EXEFILE`.

## 9. Later phases

1. Code signing and silent self-update (Tauri updater, Ed25519-signed manifests on the portal); a resumable downloader for multi-GB files.
2. Drag files out of the window to Explorer (needs a Windows spike: files must exist locally before the drag).
3. Real drive letter through the Windows Cloud Files API (placeholders like OneDrive), as a separate project.
4. `easyftp://` links, tray icon, native ARM64 build.

## 10. Critique and changes

An independent review of v1 found, and v2 fixes:

- **Bridge on an HTTP origin** could let anyone tampering with LAN traffic open programs: navigation pinned to the portal, minimal commands, native confirmation for opening programs on HTTP portals.
- **Edit-cache files without the Mark of the Web** would have opened client-uploaded documents with macros enabled and without Protected View: they keep it, and macro-enabled and script types are refused.
- **Save-back ignored the scan hold, sign-out, permission changes and conflicts**: explicit outcomes, a persistent queue, and "save as a copy" by default on conflicts instead of silently replacing a colleague's drawing.
- **Watching a single file** misses Office/Acrobat/AutoCAD temp-and-rename saves: watch the folder, ignore lock and backup files, wait for stability, coalesce.
- **A custom downloader** needed cookie plumbing that deadlocks if done in the download callback: WebView2 downloads to a remembered folder instead.
- **Typing the portal address** is hostile to non-technical users: portal-named installer and a pre-filled first-run page; several portals.
- **Unsigned installers** will meet SmartScreen and antivirus suspicion: explained in the download panel; signing before client rollout.
- Pinning, disk use on the live host, and an upgrade test were missing from the build plan.

## 11. As built (0.1.0)

Code: `desktop/` (Rust shell in `src-tauri/`, bundled first-run and offline pages in `ui/`, builder image, smoke tests), `web/src/desktop/` (bridge and desktop-only UI), `/downloads/*` in `deploy/caddy/common.caddy`. Build with `make desktop` (Windows installer and `desktop.json` into `desktop/dist/`, then `make images`); `make desktop-test` runs the Rust tests; `make desktop-clean` drops the build cache volume (about 9 GB).

Differences from the plan:

- The download notification names the file and folder; it has no **Show in folder** button (Tauri's desktop notifications have no actions).
- The offline page appears when the portal can't be reached at start-up and after **Try again**; if the connection drops mid-session, WebView2 shows its own error page until the user reloads.
- A portal connected to earlier in the session keeps its command permission until the app restarts; navigation and every command are still checked against the active portal.
- **Stop editing** is refused while a save is unsent; a failed program launch removes the new edit session; read-only opens are not listed in **Files open for editing**.
- Conflicts compare the server's version count and modified time (or SHA-256 when both sides have it).

Verified on Linux (same code, WebKitGTK under Xvfb, against a loopback portal, driving the real portal UI): sign-in, ⋯ → **Open in desktop app**, edit, save-back as a new version, **Files open for editing** states, commands refused to pages other than the portal, download destination, first-run hint parsing and portal validation. Verified by building for Windows: compile, NSIS per-user installer with the WebView2 bootstrapper and the post-install hook.

Needs a Windows PC: the installer and its file-name hint, SmartScreen wording, WebView2 sign-in and downloads, Mark of the Web on edit files and Office Protected View, opening files in their programs, native dialogs and notifications, single instance, window restore, and upgrading over a previous version.

