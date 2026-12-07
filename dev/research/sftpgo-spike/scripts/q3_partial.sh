#!/bin/bash
# Q3: download file_size/status semantics for partial and aborted downloads (1 MiB file)
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"
CSFTP $AU -T $T/1mb.bin "$SFTPURL/Project%20A/big1m.bin"; echo "seed upload rc=$?"
MARK "Q3 dav full GET";        curl -s $AU -o /tmp/q3.out -w "http=%{http_code} bytes=%{size_download}\n" "$DAVURL/Project%20A/big1m.bin"
MARK "Q3 dav Range 0-99";      curl -s $AU -o /tmp/q3.out -r 0-99 -w "http=%{http_code} bytes=%{size_download}\n" "$DAVURL/Project%20A/big1m.bin"
MARK "Q3 dav Range 500000-500099"; curl -s $AU -o /tmp/q3.out -r 500000-500099 -w "http=%{http_code} bytes=%{size_download}\n" "$DAVURL/Project%20A/big1m.bin"
MARK "Q3 dav HEAD";            curl -s $AU -I -o /dev/null -w "http=%{http_code}\n" "$DAVURL/Project%20A/big1m.bin"
MARK "Q3 sftp range 0-99";     CSFTP $AU -r 0-99 -o /tmp/q3.out -w "bytes=%{size_download}\n" "$SFTPURL/Project%20A/big1m.bin"; echo "rc=$?"
MARK "Q3 sftp range 500000-500099"; CSFTP $AU -r 500000-500099 -o /tmp/q3.out -w "bytes=%{size_download}\n" "$SFTPURL/Project%20A/big1m.bin"; echo "rc=$?"
MARK "Q3 ftp range 0-99";      curl -sS $AU -r 0-99 -o /tmp/q3.out -w "bytes=%{size_download}\n" "$FTPURL/Project%20A/big1m.bin"; echo "rc=$?"
MARK "Q3 ftp range 500000-500099"; curl -sS $AU -r 500000-500099 -o /tmp/q3.out -w "bytes=%{size_download}\n" "$FTPURL/Project%20A/big1m.bin"; echo "rc=$?"
for p in dav sftp ftp; do
  case $p in dav) U="$DAVURL/Project%20A/big1m.bin";; sftp) U="$SFTPURL/Project%20A/big1m.bin";; ftp) U="$FTPURL/Project%20A/big1m.bin";; esac
  MARK "Q3 $p abort mid-download (kill -9 after 3s @100KB/s)"
  timeout -s KILL 3 curl -s -k $AU --limit-rate 100k -o /tmp/q3-abort.out "$U"; echo "$p abort rc=$? got=$(stat -c %s /tmp/q3-abort.out) bytes"
  sleep 3
done
MARK "Q3 end"
