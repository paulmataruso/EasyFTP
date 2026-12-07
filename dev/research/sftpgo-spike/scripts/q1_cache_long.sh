#!/bin/bash
# Q1: does continuous activity extend external_auth_cache_time beyond its nominal window?
# user ext: cache_time=900s. Allowed login at T0, then the hook denies; log in via FTP every 60s for ~18 min.
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
OUT=$SPIKE/evidence/q1-cache-long-ext.txt
: > $OUT
CTL set auth.users.ext '{"password":"extpw","cache_time":900}'
r=$(curl -s -o /dev/null -w '%{http_code}' -u ext:extpw "$FTPURL/" ; echo " rc=$?")
echo "$(date -u +%T) T0 allowed FTP login (hook allow) -> $r" | tee -a $OUT
CTL set auth.users.ext.mode '"http403"'
echo "$(date -u +%T) hook now denies ext (403)" | tee -a $OUT
for i in $(seq 1 19); do
  sleep 60
  curl -s -o /dev/null -u ext:extpw "$FTPURL/"; rc=$?
  echo "$(date -u +%T) +${i}min FTP login rc=$rc ($( [ $rc = 0 ] && echo ALLOWED || echo DENIED))" | tee -a $OUT
done
