#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Check what Caddy lets through to the OnlyOffice Document Server on a running
# stack: the editor's paths pass, its server-to-server and admin APIs are 404.
#   scripts/check-office-proxy.sh [base URL]      (default http://127.0.0.1)
set -uo pipefail
base="${1:-http://127.0.0.1}"
base="${base%/}/onlyoffice"
fail=0

code() { curl -sk --path-as-is -m 20 -o /dev/null -w '%{http_code}' "$@"; }

expect() { # want, label, curl args...
  local want=$1 label=$2 got
  shift 2
  got=$(code "$@")
  if [[ $got == "$want" ]]; then echo "ok   $got $label"; else echo "FAIL $got (want $want) $label"; fail=1; fi
}

# The versioned prefix the running Document Server hands out.
editor=/web-apps/apps/documenteditor/main/index.html
loc=$(curl -sk -m 20 -o /dev/null -w '%{redirect_url}' "$base$editor")
ver=$(sed -nE 's#.*/onlyoffice/([0-9]+\.[0-9]+\.[0-9]+[.-][0-9A-Za-z_]+)/web-apps/.*#\1#p' <<<"$loc")
if [[ -z $ver ]]; then
  echo "FAIL no versioned prefix in the redirect for $editor ($loc)"
  exit 1
fi
echo "version prefix: $ver"

for p in /web-apps/apps/api/documents/api.js /healthcheck "/$ver$editor" "/$ver/themes.json" \
  "/$ver/plugins.json" "/$ver/doc/proxycheck/c/?EIO=4&transport=polling"; do
  expect 200 "GET $p" "$base$p"
done
# Signed cache links: an unsigned one is refused by the Document Server itself.
expect 403 "GET /cache/files/data/x/y (reaches the Document Server)" "$base/cache/files/data/x/y"

denied=(converter Converter ConvertService.ashx command coauthoring/CommandService.ashx info/ info/info.json
  internal/cluster/inactive welcome/ example/ admin/ adminpanel/ ai-proxy/x '')
for prefix in "" "/$ver" /1.1.1.x /1.1.1-a_b "/$ver/$ver"; do
  for p in "${denied[@]}"; do
    expect 404 "GET  $prefix/$p" "$base$prefix/$p"
    expect 404 "POST $prefix/$p" -X POST -H 'Content-Type: application/json' -d '{"c":"version"}' "$base$prefix/$p"
  done
done
# Paths that normalise to a private one.
for p in /web-apps/../converter /doc/%2e%2e/converter /doc/x%2f..%2f..%2fconverter /%63onverter \
  //converter "/$ver//command"; do
  expect 404 "POST $p" -X POST "$base$p"
done

[[ $fail == 0 ]] && echo "office proxy: all checks passed"
exit $fail
