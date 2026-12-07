#!/bin/bash
# Q13: data-provider action hook for REST-driven user add/update/delete vs external-auth driven create/update; plus API-key auth (Q10 note)
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
MARK "Q13 REST add user"
API POST /users -d '{"username":"localuser","password":"localpw-123","status":1,"home_dir":"/srv/data/homes/localuser","permissions":{"/":["*"]}}' | jq -c '{username,id}'
MARK "Q13 REST update user"
API PUT /users/localuser -d '{"username":"localuser","status":1,"home_dir":"/srv/data/homes/localuser","permissions":{"/":["list","download"]},"description":"updated by spike"}'
MARK "Q13 REST delete user"
API DELETE /users/localuser
MARK "Q13 external auth creates new user (frank)"
CTL set auth.users.frank '{"password":"frankpw"}'
CSFTP -u frank:frankpw "$SFTPURL/" -o /dev/null; echo "frank first login rc=$?"
MARK "Q13 external auth updates existing user (frank, cache_time changed)"
CTL set auth.users.frank.cache_time 5
CSFTP -u frank:frankpw "$SFTPURL/" -o /dev/null; echo "frank second login rc=$?"
API GET /users/frank | jq -c '{username,filters_cache:.filters.external_auth_cache_time,updated_at}'
MARK "Q13 API key: enable api key auth on admin profile + create key"
API PUT /admin/profile -d '{"email":"","description":"","allow_api_key_auth":true}'
KEY=$(API POST /apikeys -d '{"name":"spike-key","scope":1,"admin":"admin"}' | tee /dev/stderr | jq -r .key)
echo "api key call: $(curl -s -o /dev/null -w 'http=%{http_code}' -H "X-SFTPGO-API-KEY: $KEY" http://127.0.0.1:32081/api/v2/connections)"
MARK "Q13 end"
