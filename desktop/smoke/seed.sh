#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Smoke-test seed: sign in as admin, create a client + project, upload spike.pdf through tus.
# Prints "<project_id> <node_id>". Usage: seed.sh http://127.0.0.1:56611
set -euo pipefail
O=${1:?portal origin}; B=$O/api/v1; J=$(mktemp)
H=(-H "Origin: $O" -H 'content-type: application/json')
T=$(curl -sS -c "$J" "${H[@]}" -d '{"username":"admin","password":"admin"}' "$B/auth/login" | jq -r .csrf_token)
api() { curl -sS -b "$J" -c "$J" "${H[@]}" -H "X-CSRF-Token: $T" "$@"; }
r=$RANDOM
cid=$(api -d "{\"name\":\"Smoke Co $r\",\"master\":{\"display_name\":\"Smoke Master\",\"username\":\"smoke$r\",\"initial_password\":{\"password\":\"Sm0ke-Master-Passw0rd!\"}}}" "$B/admin/clients" | jq -r .id)
pid=$(api -d "{\"code\":\"SMK-$r\",\"name\":\"Smoke project\",\"primary_client_id\":\"$cid\"}" "$B/admin/projects" | jq -r .id)
printf '%%PDF-1.4\n%% EasyFTP smoke test v1\n' > /tmp/spike.pdf
len=$(stat -c %s /tmp/spike.pdf)
md="project_id $(printf %s "$pid" | base64 -w0),filename $(printf spike.pdf | base64 -w0),conflict $(printf replace | base64 -w0),parent_node_id"
loc=$(curl -sS -i -b "$J" -H "Origin: $O" -H "X-CSRF-Token: $T" -H 'Tus-Resumable: 1.0.0' -H "Upload-Length: $len" -H "Upload-Metadata: $md" -X POST "$O/uploads/" | tr -d '\r' | awk 'tolower($1)=="location:"{print $2}')
curl -sS -o /dev/null -b "$J" -H "Origin: $O" -H "X-CSRF-Token: $T" -H 'Tus-Resumable: 1.0.0' -H 'Upload-Offset: 0' -H 'Content-Type: application/offset+octet-stream' -X PATCH --data-binary @/tmp/spike.pdf "$O$loc"
sleep 2
nid=$(api "$B/projects/$pid/nodes/by-path?path=%2Fspike.pdf" | jq -r .id)
echo "$pid $nid"
