#!/bin/bash
# Q1: after the hook starts denying, how long does a cached external-auth user keep working?
# wd2: cache_time=60, hook denies since ~20:06:47; poll WebDAV every 10s.
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
OUT=$SPIKE/evidence/q1-cache-expiry-wd2.txt
: > $OUT
for i in $(seq 1 10); do
  c=$(curl -s -o /dev/null -w '%{http_code}' -X PROPFIND -H 'Depth: 0' -u wd2:wd2pw "$DAVURL/")
  echo "$(date -u +%T) wd2 DAV PROPFIND -> $c" | tee -a $OUT
  sleep 10
done
