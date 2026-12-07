# EasyFTP for Windows (desktop shell)

A Tauri 2 shell around the portal's own web app. Design and security model: `dev/architecture/desktop-app.md`.
The window loads the portal origin; this project adds only the native bits a browser tab can't do:
downloads to a folder, **Open in desktop app** with save-back, notifications, single instance.

## Layout

| Path | What |
|---|---|
| `src-tauri/` | Rust shell (commands, edit sessions, watcher, tus save-back, downloads), `tauri.conf.json`, capabilities, NSIS hook |
| `ui/` | Bundled pages: first run (`index.html`) and offline (`offline.html`), plain HTML/CSS/JS |
| `builder.Dockerfile` | Pinned builder image (Rust 1.99, NSIS, LLVM/lld, Node 22, cargo-xwin 0.24.2, tauri-cli 2.13.0, WebKitGTK dev libs, Xvfb) |
| `build.sh` | Runs inside the builder: `windows`, `linux`, `test`, `icons` |
| `smoke/` | Linux smoke test (Xvfb + a loopback portal) |
| `dist/` | Build output (`EasyFTP-Setup-<version>-x64.exe`, `desktop.json`); git-ignored except `.gitkeep` |

## Build

```
make desktop          # Windows x64 NSIS installer -> desktop/dist/ (installer + desktop.json)
make desktop-test     # cargo test + clippy -D warnings, in the builder
make desktop-linux    # Linux binary (E2E=1 adds the smoke-test hook)
make desktop-clean    # drop the cache volume
```

All caches (cargo registry, the Windows SDK/CRT that cargo-xwin downloads, `target/`, Tauri's NSIS tools) live in the
Docker volume `easyftp_desktop_cache` (`make desktop-clean` removes it; check its size with `docker system df -v`).
The builder sets `XWIN_ACCEPT_LICENSE=1`: the owner accepted Microsoft's licence terms for the SDK/CRT download.
The version is `src-tauri/tauri.conf.json` (must equal `Cargo.toml`); `desktop.json` is `{version, file, sha256, size, released_at}`.
The web image copies `desktop/dist/` to `/srv/www/downloads/`.

The installer is **unsigned** in v1 (SmartScreen will warn). It is per-user (no admin), embeds the WebView2 bootstrapper, and a post-install
hook (`src-tauri/windows/hooks.nsh`) stores the installer's own file name (`EasyFTP-Setup--http--192.168.1.50.exe`) as a hint
in `%LOCALAPPDATA%\EasyFTP\installer-hint.txt` for the first-run page.

## Linux smoke test

```
make desktop-linux E2E=1
docker run --rm --network host -v easyftp_desktop_cache:/cache -v "$PWD/desktop:/src/desktop" easyftp-desktop-builder:1 \
  /src/desktop/smoke/run.sh http://127.0.0.1:56611
```

It seeds a project + file through the API, starts the app (Xvfb) pointed at the portal, and from inside the page checks the runtime
capability (granted and denied commands), `desktop_info`, `open_in_app`, a save-back after two quick edits (coalesced into one new
version), and that `on_download` writes into the remembered folder. The `e2e` Cargo feature is test-only and never in release builds.

## Data on disk

`%LOCALAPPDATA%\EasyFTP\`: `settings.json` (remembered portals, download folder), `edit-queue.json` (pending saves), `edit\<portal>\<node>\<name>`
(edit cache, with Mark of the Web), `installer-hint.txt`.

## Not verified without a Windows PC

Installing, the NSIS hook reading `$EXEFILE`, WebView2 behaviour (cookies, downloads, error pages), Mark of the Web, opening files in
Windows programs, the native dialogs and toasts. Test those by hand before a rollout.
