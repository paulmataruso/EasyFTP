#!/bin/bash
# Q1: external-auth deny matrix. usage: q1_deny.sh <user> <password>
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
U=$1; P=$2
for mode in http403 http500 empty_username empty_body; do
  CTL set auth.users.$U.mode "\"$mode\""
  MARK "Q1 deny $U mode=$mode SFTP"
  out=$(CSFTP -u $U:$P "$SFTPURL/" 2>&1); echo "SFTP $U $mode rc=$? $(echo $out | head -c 120)"
  MARK "Q1 deny $U mode=$mode FTP"
  out=$(curl -sS -u $U:$P "$FTPURL/" 2>&1); echo "FTP  $U $mode rc=$? $(echo $out | head -c 120)"
  MARK "Q1 deny $U mode=$mode DAV"
  out=$(curl -sS -o /dev/null -w '%{http_code}' -X PROPFIND -H 'Depth: 1' -u $U:$P "$DAVURL/" 2>&1); echo "DAV  $U $mode http=$out"
done
CTL del auth.users.$U.mode
MARK "Q1 deny $U done"
