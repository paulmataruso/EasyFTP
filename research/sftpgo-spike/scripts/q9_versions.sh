#!/bin/bash
# Q9: pre-upload hook hard-links the existing target into versions/ before an overwrite (upload_mode=1). Is v1 preserved?
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"; D="$DATA/projects/a/files/q9"
mkdir -p $D; chown 1000:1000 $D; rm -f $DATA/versions/*
V1=$(sha256sum < $T/v1.txt | cut -c1-16); V2=$(sha256sum < $T/v2.txt | cut -c1-16)
echo "sha v1=$V1 v2=$V2"
CTL set actions.pre-upload '{"mode":"version"}'
for p in sftp dav ftp; do
  cp $T/v1.txt $D/doc-$p.txt; chown 1000:1000 $D/doc-$p.txt
  echo "$p: before: inode=$(stat -c %i $D/doc-$p.txt) sha=$(sha256sum < $D/doc-$p.txt | cut -c1-16)"
  case $p in sftp) U="$SFTPURL/Project%20A/q9/doc-$p.txt";; dav) U="$DAVURL/Project%20A/q9/doc-$p.txt";; ftp) U="$FTPURL/Project%20A/q9/doc-$p.txt";; esac
  MARK "Q9 $p overwrite with version hardlink"
  curl -s -k $AU -T $T/v2.txt "$U" -o /dev/null; echo "   upload rc=$?"
  echo "   after: target inode=$(stat -c %i $D/doc-$p.txt) size=$(stat -c %s $D/doc-$p.txt) sha=$(sha256sum < $D/doc-$p.txt | cut -c1-16)"
  for v in $DATA/versions/doc-$p.txt.*; do echo "   version $(basename $v): inode=$(stat -c %i $v) links=$(stat -c %h $v) size=$(stat -c %s $v) sha=$(sha256sum < $v | cut -c1-16) head='$(head -c 24 $v)'"; done
done
CTL del actions.pre-upload
MARK "Q9 end"
