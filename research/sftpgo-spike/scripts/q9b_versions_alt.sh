#!/bin/bash
# Q9b: alternatives to hard links: pre-upload hook MOVES or COPIES the existing target into versions/
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"; D="$DATA/projects/a/files/q9"
rm -f $DATA/versions/*
for mode in version_move version_copy; do
 CTL set actions.pre-upload "{\"mode\":\"$mode\"}"
 for p in sftp dav ftp; do
  f=$mode-$p.txt; cp $T/v1.txt $D/$f; chown 1000:1000 $D/$f
  case $p in sftp) U="$SFTPURL/Project%20A/q9/$f";; dav) U="$DAVURL/Project%20A/q9/$f";; ftp) U="$FTPURL/Project%20A/q9/$f";; esac
  MARK "Q9b $mode $p"
  out=$(curl -sS -k $AU -T $T/v2.txt "$U" -o /dev/null -w '%{http_code}' 2>&1); rc=$?
  echo "$mode $p: client rc=$rc out=$out | target: $( [ -f $D/$f ] && echo "size=$(stat -c %s $D/$f) sha=$(sha256sum < $D/$f | cut -c1-16)" || echo MISSING) | version: $(for v in $DATA/versions/$f.*; do [ -f $v ] && echo -n "size=$(stat -c %s $v) sha=$(sha256sum < $v | cut -c1-16) "; done)"
 done
done
CTL del actions.pre-upload
MARK "Q9b end"
echo "(v1 sha=68a36f335a0f7bbd v2 sha=ac3b2589ab73a382)"
