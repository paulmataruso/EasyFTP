#!/bin/bash
# Q8: kill -9 the client mid-upload of a 50 MiB file; observe temp files, final state, upload action
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"; D="$DATA/projects/a/files/q8"
mkdir -p $D; chown 1000:1000 $D
echo "pre-existing content v1" > $D/existing.bin; chown 1000:1000 $D/existing.bin
snap() { echo "    [$1] disk q8: $(ls -la $D | tail -n +4 | awk '{print $5" "$9}' | tr '\n' ';')"; echo "    [$1] temp files anywhere under data/: $(find $DATA -name '.sftpgo-upload*' -printf '%p(%s) ' 2>/dev/null)"; }
for p in sftp dav ftp; do
 for target in new-$p.bin existing.bin; do
  case $p in sftp) U="$SFTPURL/Project%20A/q8/$target";; dav) U="$DAVURL/Project%20A/q8/$target";; ftp) U="$FTPURL/Project%20A/q8/$target";; esac
  [ $target = existing.bin ] && [ $p != sftp ] && continue   # overwrite case only once (SFTP)
  MARK "Q8 $p interrupted upload -> $target"
  curl -s -k $AU --limit-rate 5M -T $T/50mb.bin "$U" & CP=$!
  sleep 2; snap "during"
  if [ $p = sftp ]; then echo "    [during] user-visible listing via SFTP: $(CSFTP $AU "$SFTPURL/Project%20A/q8/" | awk '{print $5" "$9}' | tr '\n' ';')"; fi
  if [ $p = dav ]; then echo "    [during] user-visible PROPFIND hrefs: $(curl -s $AU -X PROPFIND -H 'Depth: 1' "$DAVURL/Project%20A/q8/" | grep -o '<D:href>[^<]*' | sed 's/<D:href>//' | tr '\n' ' ')"; fi
  sleep 1; kill -9 $CP; wait $CP 2>/dev/null; echo "    client killed at ~3s"
  sleep 4; snap "after"
  echo "    existing.bin content now: $(head -c 40 $D/existing.bin)"
 done
done
MARK "Q8 end"
