#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Linux smoke test of the first-run flow: installer-name hint, validation, navigation to the portal.
# Usage (inside the builder, --network host): desktop/smoke/run-firstrun.sh http://127.0.0.1:56611
set -uo pipefail
O=${1:?portal origin}; HP=${O#http://}
S=/tmp/smoke-fr; rm -rf "$S"; mkdir -p "$S/data/EasyFTP"
printf 'EasyFTP-Setup--http--%s (1).exe' "${HP/:/--}" > "$S/data/EasyFTP/installer-hint.txt"
{ printf 'window.__E2E_ADDR__="%s";' "$HP"; cat /src/desktop/smoke/firstrun.js; } > "$S/script.js"
export XDG_DATA_HOME=$S/data HOME=$S EASYFTP_E2E_SCRIPT=$S/script.js WEBKIT_DISABLE_COMPOSITING_MODE=1 NO_AT_BRIDGE=1
timeout 60 xvfb-run -a dbus-run-session -- "$CARGO_TARGET_DIR/release/easyftp" > "$S/app.log" 2>&1 &
APP=$!
for _ in $(seq 1 40); do grep -q 'E2E_TITLE Sign in' "$S/app.log" 2>/dev/null && break; sleep 1; done
kill $APP 2>/dev/null; sleep 1
sed -n 's/^E2E_TITLE E2E_RESULT://p' "$S/app.log" | tail -1 | jq .
grep '^E2E_TITLE' "$S/app.log" | tail -3
echo "settings.json:"; cat "$S/data/EasyFTP/settings.json"; echo; ls "$S/data/EasyFTP"
