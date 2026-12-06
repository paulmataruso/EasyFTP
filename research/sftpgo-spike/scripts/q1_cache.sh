#!/bin/bash
# Q1: auth hook call counts for WebDAV request sequences and repeated SFTP logins
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
dav5() { # 5 WebDAV requests for user $1/$2
  local U=$1 P=$2 f="$DAVURL/Project%20A/cache-$1.txt"
  echo -n "$U: "
  curl -s -o /dev/null -w '%{http_code} ' -X PROPFIND -H 'Depth: 1' -u $U:$P "$DAVURL/Project%20A/"
  echo "hello $U" | curl -s -o /dev/null -w '%{http_code} ' -T - -u $U:$P "$f"
  curl -s -o /dev/null -w '%{http_code} ' -u $U:$P "$f"
  curl -s -o /dev/null -w '%{http_code} ' -X PROPFIND -H 'Depth: 0' -u $U:$P "$f"
  curl -s -o /dev/null -w '%{http_code}\n' -X DELETE -u $U:$P "$f"
}
for u in wd1 wd2; do MARK "Q1 cache dav5 $u"; dav5 $u ${u}pw; done
for u in wd1 wd2; do MARK "Q1 cache dav5 again $u"; dav5 $u ${u}pw; done
for u in sc1 sc2; do MARK "Q1 cache sftp x3 $u"; for i in 1 2 3; do CSFTP -u $u:${u}pw "$SFTPURL/" -o /dev/null; echo "sftp $u login $i rc=$?"; done; done
MARK "Q1 cache sftp sc2 WRONG password within cache window"; CSFTP -u sc2:WRONG "$SFTPURL/" -o /dev/null; echo "sftp sc2 wrong pw rc=$?"
for u in wd1 wd2; do
  CTL set auth.users.$u.mode '"http403"'
  MARK "Q1 cache dav5 after hook denies $u"; dav5 $u ${u}pw
  MARK "Q1 cache dav after hook denies $u - sftp"; CSFTP -u $u:${u}pw "$SFTPURL/" -o /dev/null; echo "sftp $u rc=$?"
done
MARK "Q1 cache end"
