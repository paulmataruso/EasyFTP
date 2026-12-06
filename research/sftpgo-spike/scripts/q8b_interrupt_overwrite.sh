#!/bin/bash
# Q8b: interrupted OVERWRITE of an existing file via WebDAV and FTP (SFTP case is in q8_interrupt.sh)
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"; D="$DATA/projects/a/files/q8"
snap() { echo "    [$1] disk q8: $(ls -la $D | tail -n +4 | awk '{print $5" "$9}' | tr '\n' ';')"; }
for p in dav ftp; do
  echo "pre-existing content v1 ($p)" > $D/existing-$p.bin; chown 1000:1000 $D/existing-$p.bin
  case $p in dav) U="$DAVURL/Project%20A/q8/existing-$p.bin";; ftp) U="$FTPURL/Project%20A/q8/existing-$p.bin";; esac
  MARK "Q8b $p interrupted overwrite -> existing-$p.bin"
  snap "before"
  curl -s -k $AU --limit-rate 5M -T $T/50mb.bin "$U" & CP=$!
  sleep 2; snap "during"
  sleep 1; kill -9 $CP; wait $CP 2>/dev/null; echo "    client killed at ~3s"
  sleep 4; snap "after"
  echo "    existing-$p.bin head now: $(head -c 40 $D/existing-$p.bin 2>&1 | tr -d '\0' | head -c 60)"
done
MARK "Q8b end"
