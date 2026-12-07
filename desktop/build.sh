#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Runs INSIDE the builder image (see the desktop targets in the root Makefile).
#   build.sh windows   build the NSIS installer, write desktop/dist/EasyFTP-Setup-<version>-x64.exe + desktop.json
#   build.sh linux     build the Linux binary (smoke tests); E2E=1 enables the e2e self-test hook
#   build.sh test      cargo test + clippy -D warnings (host target)
#   build.sh icons     regenerate src-tauri/icons from ui/mark.svg
set -euo pipefail
cd /src/desktop
fix_owner() { if [ -n "${HOST_UID:-}" ]; then chown -R "$HOST_UID:${HOST_GID:-$HOST_UID}" "$@" 2>/dev/null || true; fi; }
version=$(jq -r .version src-tauri/tauri.conf.json)
case "${1:-}" in
windows)
  grep -q "^version = \"$version\"" src-tauri/Cargo.toml || { echo "Cargo.toml version differs from tauri.conf.json ($version)" >&2; exit 1; }
  cargo tauri build --runner cargo-xwin --target x86_64-pc-windows-msvc --bundles nsis
  src=$(ls -t "$CARGO_TARGET_DIR"/x86_64-pc-windows-msvc/release/bundle/nsis/*-setup.exe | head -1)
  out="EasyFTP-Setup-$version-x64.exe"
  mkdir -p dist
  cp "$src" "dist/$out"
  sha=$(sha256sum "dist/$out" | cut -d' ' -f1)
  size=$(stat -c %s "dist/$out")
  jq -n --arg v "$version" --arg f "$out" --arg s "$sha" --argjson z "$size" --arg t "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    '{version:$v,file:$f,sha256:$s,size:$z,released_at:$t}' > dist/desktop.json
  fix_owner dist src-tauri/gen src-tauri/Cargo.lock
  echo "built dist/$out ($size bytes, sha256 $sha)"
  ;;
linux)
  cd src-tauri
  cargo build --release ${E2E:+--features e2e}
  echo "binary: $CARGO_TARGET_DIR/release/easyftp"
  fix_owner Cargo.lock gen
  ;;
test)
  cd src-tauri
  cargo test
  cargo clippy --all-targets -- -D warnings
  fix_owner Cargo.lock gen
  ;;
icons)
  rsvg-convert -w 1024 -h 1024 -b none ui/mark.svg -o /tmp/icon-1024.png
  cargo tauri icon /tmp/icon-1024.png
  fix_owner src-tauri/icons
  ;;
*) echo "usage: build.sh windows|linux|test|icons" >&2; exit 2 ;;
esac
