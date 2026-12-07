#!/bin/bash
# Q10: REST API connection management against externally-authenticated users
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
SESS() { docker run -d --rm --network host -v $SPIKE/scripts:/s:ro sftpgo-spike-client python3 /s/q10_session.py "$@"; }
OUT=$SPIKE/evidence/q10-api.txt; : > $OUT
say() { echo "$*" | tee -a $OUT; }
# (a) list + close connection
MARK "Q10a list and DELETE connection"
c=$(SESS a 12); sleep 3
say "== GET /connections"; API GET /connections | tee -a $OUT | jq -c '.[] | {username,connection_id,protocol,connection_time,last_activity}' | tee -a $OUT
CID=$(API GET /connections | jq -r '.[] | select(.username=="alice" and .protocol=="SFTP") | .connection_id' | head -1)
say "== DELETE /connections/$CID"; API DELETE "/connections/$CID" | tee -a $OUT
sleep 3; say "== session output:"; docker logs $c 2>&1 | tee -a $OUT; docker rm -f $c >/dev/null 2>&1
# (b) PUT user ?disconnect=1
MARK "Q10b PUT user disconnect=1"
c=$(SESS b 12); sleep 3
API GET /users/alice > /tmp/alice.json
say "== PUT /users/alice?disconnect=1 (body = current user object)"; curl -s -o /tmp/put.out -w 'http=%{http_code}\n' -X PUT -H "Authorization: Bearer $(TOKEN)" -H 'Content-Type: application/json' --data @/tmp/alice.json "http://127.0.0.1:32081/api/v2/users/alice?disconnect=1" | tee -a $OUT; cat /tmp/put.out | tee -a $OUT; echo | tee -a $OUT
sleep 3; say "== session output:"; docker logs $c 2>&1 | tee -a $OUT; docker rm -f $c >/dev/null 2>&1
# (c) DELETE user while session open
MARK "Q10c DELETE user while SFTP session open"
c=$(SESS c 15); sleep 3
say "== DELETE /users/alice"; API DELETE /users/alice | tee -a $OUT
say "== GET /connections after delete"; API GET /connections | jq -c '.[] | {username,connection_id,protocol}' | tee -a $OUT
sleep 8; say "== session output:"; docker logs $c 2>&1 | tee -a $OUT; docker rm -f $c >/dev/null 2>&1
say "== GET /users/alice after session (recreated?)"; API GET /users/alice | jq -c '{username,id,error,message}' | tee -a $OUT
MARK "Q10c relogin alice after delete"
say "== new SFTP login alice"; CSFTP -u alice:alicepw "$SFTPURL/Project%20A/" -o /dev/null; say "rc=$?"; API GET /users/alice | jq -c '{username,id,first_upload}' | tee -a $OUT
# (d) folder quota usage update
MARK "Q10d folder quota usage update"
say "== GET /folders/proj-a (before)"; API GET /folders/proj-a | jq -c '{name,used_quota_size,used_quota_files,last_quota_update}' | tee -a $OUT
say "== PUT /quotas/folders/proj-a/usage?mode=add {used_quota_size:1000,used_quota_files:2}"; API PUT "/quotas/folders/proj-a/usage?mode=add" -d '{"used_quota_size":1000,"used_quota_files":2}' | tee -a $OUT
say "== GET /folders/proj-a (after add)"; API GET /folders/proj-a | jq -c '{name,used_quota_size,used_quota_files,last_quota_update}' | tee -a $OUT
say "== PUT /quotas/folders/proj-a/usage?mode=reset {used_quota_size:5,used_quota_files:1}"; API PUT "/quotas/folders/proj-a/usage?mode=reset" -d '{"used_quota_size":5,"used_quota_files":1}' | tee -a $OUT
say "== GET /folders/proj-a (after reset)"; API GET /folders/proj-a | jq -c '{name,used_quota_size,used_quota_files,last_quota_update}' | tee -a $OUT
MARK "Q10 end"
