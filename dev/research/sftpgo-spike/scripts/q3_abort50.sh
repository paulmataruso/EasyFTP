#!/bin/bash
# Q3b: client abort mid-download with a 50 MiB file (larger than socket buffers)
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"
CSFTP $AU -T $T/50mb.bin "$SFTPURL/Project%20A/big50m.bin"; echo "seed upload rc=$?"
for p in dav sftp ftp; do
  case $p in dav) U="$DAVURL/Project%20A/big50m.bin";; sftp) U="$SFTPURL/Project%20A/big50m.bin";; ftp) U="$FTPURL/Project%20A/big50m.bin";; esac
  MARK "Q3b $p abort 50MB download (kill -9 after 3s @1MB/s)"
  timeout -s KILL 3 curl -s -k $AU --limit-rate 1M -o /tmp/q3-abort.out "$U"; echo "$p abort rc=$? client_got=$(stat -c %s /tmp/q3-abort.out) bytes"
  sleep 4
done
MARK "Q3b ftp ABOR mid-download (lftp in client container)"
docker run --rm --network host sftpgo-spike-client sh -c 'timeout -s INT 3 lftp -u alice,alicepw -e "set net:limit-rate 1000000; get \"/Project A/big50m.bin\" -o /tmp/x; bye" ftp://127.0.0.1:32021; echo lftp rc=$?; ls -la /tmp/x'
sleep 3
MARK "Q3b end"
