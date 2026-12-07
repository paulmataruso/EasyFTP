# Builder image for the EasyFTP Windows app (Tauri 2): cross-builds the NSIS installer from Linux
# with cargo-xwin, and builds a Linux binary for smoke tests under Xvfb.
# Pinned: Rust 1.99 on Debian bookworm (digest below), Node 22, tauri-cli 2.13.0, cargo-xwin 0.24.2.
# All caches (cargo registry, xwin Windows SDK/CRT, target dir, tauri tools) live in the volume
# mounted at /cache (named volume easyftp_desktop_cache); drop it with `make desktop-clean`.
FROM rust:1.99-bookworm@sha256:e6f2cff35d0f309acf8433b4f05878ed77092602c5065cc81801177da0bb3a9c

ARG NODE_VERSION=22.12.0
ARG TAURI_CLI_VERSION=2.13.0
ARG CARGO_XWIN_VERSION=0.24.2

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      nsis nsis-pluginapi llvm clang lld \
      libwebkit2gtk-4.1-dev libgtk-3-dev libsoup-3.0-dev libjavascriptcoregtk-4.1-dev \
      libayatana-appindicator3-dev librsvg2-dev librsvg2-bin libssl-dev pkg-config \
      xvfb xauth xdotool dbus-x11 libgl1-mesa-dri x11-utils \
      curl ca-certificates xz-utils file jq zip unzip git imagemagick \
    && rm -rf /var/lib/apt/lists/*

RUN curl -fsSL "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-x64.tar.xz" \
      | tar -xJ -C /usr/local --strip-components=1 \
    && node --version

RUN rustup target add x86_64-pc-windows-msvc \
    && rustup component add clippy rustfmt \
    && cargo install --locked --root /usr/local cargo-xwin@${CARGO_XWIN_VERSION} tauri-cli@${TAURI_CLI_VERSION} \
    && rm -rf /usr/local/cargo/registry /usr/local/cargo/git

# Debian's NSIS 3.08 lacks Win/RestartManager.nsh, which Tauri's installer template includes (added in NSIS 3.09).
# Take that one header from the upstream NSIS 3.11 tag (zlib licence), pinned by hash.
RUN curl -fsSL -o /usr/share/nsis/Include/Win/RestartManager.nsh https://raw.githubusercontent.com/kichik/nsis/v311/Include/Win/RestartManager.nsh \
    && echo "67149978412da9b283e2e1abe48a360093df9caf6363373e2cabe463978b7c0e  /usr/share/nsis/Include/Win/RestartManager.nsh" | sha256sum -c -

# The owner accepted Microsoft's licence terms for the Windows SDK / CRT that cargo-xwin downloads.
ENV XWIN_ACCEPT_LICENSE=1 \
    CARGO_HOME=/cache/cargo \
    CARGO_TARGET_DIR=/cache/target \
    XWIN_CACHE_DIR=/cache/xwin \
    XDG_CACHE_HOME=/cache/xdg \
    CARGO_TERM_COLOR=never
WORKDIR /src/desktop
