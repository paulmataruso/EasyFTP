#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-only
# Creates the perf fixture through the admin API: one client, projects LIST, SHARED, DL and S01..S20, a granted
# client user "uone" (2 projects, SFTP) with a known password. Writes ids to $OUT/projects.txt.
# usage: BASE=http://127.0.0.1:56400 ADMIN_PASS=admin COMPOSE="docker compose -p efacc-perf --env-file ... -f deploy/docker-compose.yml" OUT=./out setup.sh
set -euo pipefail
BASE=${BASE:?}; ADMIN_PASS=${ADMIN_PASS:-admin}; OUT=${OUT:-./out}; COMPOSE=${COMPOSE:?}; UPASS=${UPASS:-Perf-Test-Pass-9731!}
mkdir -p "$OUT"; CJ=$OUT/cj
curl -s -c $CJ -H "Origin: $BASE" -H 'Content-Type: application/json' -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASS\"}" $BASE/api/v1/auth/login > $OUT/login.json
CSRF=$(python3 -c "import json;print(json.load(open('$OUT/login.json'))['csrf_token'])")
api(){ m=$1; p=$2; shift 2; curl -s -b $CJ -X $m -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' "$BASE/api/v1$p" "$@"; }
jid(){ python3 -c "import sys,json;print(json.load(sys.stdin)['id'])"; }
api POST /auth/reauth -d "{\"password\":\"$ADMIN_PASS\"}" >/dev/null
CID=$(api POST /admin/clients -d '{"name":"Perf Client","master":{"email":"m@example.com","display_name":"Master"},"allowed_protocols":["sftp"]}' | jid)
api PATCH /admin/clients/$CID -d '{"allowed_protocols":["sftp"]}' >/dev/null
: > $OUT/projects.txt
for n in LIST SHARED DL $(seq -f "S%02g" 1 20); do
  id=$(api POST /admin/projects -d "{\"code\":\"$n\",\"name\":\"perf $n\",\"primary_client_id\":\"$CID\"}" | jid)
  api POST /admin/projects/$id/grants -d "{\"principal_type\":\"client\",\"principal_id\":\"$CID\",\"profile\":\"full\"}" >/dev/null
  echo "$n $id" >> $OUT/projects.txt
done
P1=$(awk '$1=="S01"{print $2}' $OUT/projects.txt); P2=$(awk '$1=="S02"{print $2}' $OUT/projects.txt)
api POST /admin/clients/$CID/users -d "{\"email\":\"u1@example.com\",\"display_name\":\"U One\",\"username\":\"uone\",\"allowed_protocols\":[\"sftp\"],\"access\":{\"mode\":\"selected\",\"projects\":[{\"project_id\":\"$P1\",\"profile\":\"full\"},{\"project_id\":\"$P2\",\"profile\":\"full\"}]}}" >/dev/null
sleep 6  # the invitation token is only in the email outbox (SMTP is off): read it with the read-only role
TOKEN=$($COMPOSE exec -T postgres sh -c "PGPASSWORD=\$(cat /run/secrets/db_readonly_password 2>/dev/null || cat /config/secrets/db_readonly_password) psql -h 127.0.0.1 -U easyftp_readonly -d easyftp -At -c \"select payload->>'token' from app.email_outbox where to_address='u1@example.com' order by created_at desc limit 1\"")
curl -s -o /dev/null -w 'invite accept: %{http_code}\n' -H "Origin: $BASE" -H 'Content-Type: application/json' -d "{\"password\":\"$UPASS\"}" $BASE/api/v1/auth/invitations/$TOKEN/accept
echo "projects: $OUT/projects.txt"
