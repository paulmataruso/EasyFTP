#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Screenshot prototype pages with headless Chromium (Playwright Docker image).
# Usage: design/tools/shoot.sh OUTDIR WIDTHxHEIGHT page.html[?query] [more pages...]
# Add "full:" before a page (full:files.html) for a taller 2400px capture.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../prototype" && pwd)"; OUT="$(mkdir -p "$1" && cd "$1" && pwd)"; SIZE="$2"; shift 2
IMG=mcr.microsoft.com/playwright:v1.49.1-noble
PORT="${PORT:-$((8700 + RANDOM % 250))}"
python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$ROOT" >/dev/null 2>&1 & SRV=$!
trap 'kill $SRV 2>/dev/null || true' EXIT
sleep 0.5
script=""
for p in "$@"; do
  size="${SIZE/x/,}"; page="$p"
  if [[ "$p" == full:* ]]; then page="${p#full:}"; size="${SIZE%x*},2400"; fi
  name="$(echo "$page" | sed -e 's/\.html//' -e 's/[?&=]/_/g')"
  script+="timeout 90 /ms-playwright/chromium_headless_shell-1148/chrome-linux/headless_shell --no-sandbox --disable-gpu --hide-scrollbars --force-device-scale-factor=1 --window-size=$size --virtual-time-budget=3000 --screenshot=/out/$name.png 'http://127.0.0.1:$PORT/$page' >/dev/null 2>&1 || echo 'failed: $page'; echo $OUT/$name.png;"
done
timeout 600 docker run --rm --network host -v "$OUT":/out --entrypoint sh "$IMG" -c "$script"
