#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Linux smoke test, run INSIDE the builder image with --network host (see desktop/README.md):
#   desktop/smoke/run.sh http://127.0.0.1:56611
# Needs the binary from `make desktop-linux E2E=1` and a portal with admin/admin.
set -uo pipefail
O=${1:?portal origin}
S=/tmp/smoke; rm -rf "$S"; mkdir -p "$S/data/EasyFTP" "$S/dl"
read -r PID NID < <(/src/desktop/smoke/seed.sh "$O")
echo "seeded project=$PID node=$NID"
printf '{"portals":["%s"],"active":"%s","download_folder":"%s"}' "$O" "$O" "$S/dl" > "$S/data/EasyFTP/settings.json"
{ printf 'window.__E2E__=%s;' "{\"projectId\":\"$PID\",\"nodeId\":\"$NID\"}"; cat /src/desktop/smoke/spike.js; } > "$S/script.js"
export XDG_DATA_HOME=$S/data HOME=$S EASYFTP_E2E_SCRIPT=$S/script.js EASYFTP_E2E_NO_LAUNCH=1 WEBKIT_DISABLE_COMPOSITING_MODE=1 NO_AT_BRIDGE=1
# Simulate the editor: once the cache file exists, rewrite it twice (the 2 s stability rule must coalesce them).
( for _ in $(seq 1 60); do f=$(find "$S/data/EasyFTP/edit" -name spike.pdf 2>/dev/null | head -1); [ -n "$f" ] && break; sleep 1; done
  sleep 3; echo "edit 2 by user" >> "$f"; sleep 0.7; echo "edit 3 by user" >> "$f" ) &
timeout 120 xvfb-run -a dbus-run-session -- "$CARGO_TARGET_DIR/release/easyftp" > "$S/app.log" 2>&1 &
APP=$!
for _ in $(seq 1 100); do grep -q 'E2E_TITLE E2E_RESULT' "$S/app.log" 2>/dev/null && break; sleep 1; done
kill $APP 2>/dev/null; sleep 1
echo '--- app log (tail)'; grep -v 'Gtk\|libEGL\|MESA' "$S/app.log" | tail -40 | cut -c1-600
echo '--- result'; sed -n 's/^E2E_TITLE E2E_RESULT://p' "$S/app.log" | tail -1 | jq .
echo '--- downloaded files'; ls -la "$S/dl"
echo '--- server version count after save-back'
J=$(mktemp); curl -s -c "$J" -H "Origin: $O" -H 'content-type: application/json' -d '{"username":"admin","password":"admin"}' "$O/api/v1/auth/login" >/dev/null
curl -s -b "$J" "$O/api/v1/nodes/$NID" | jq '{version_count,size_bytes,modified_at}'
curl -s -b "$J" "$O/api/v1/files/$NID/content" | tail -3
