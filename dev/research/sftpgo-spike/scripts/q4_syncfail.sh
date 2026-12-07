#!/bin/bash
# Q4: hook returns 500 for one action at a time; what does the client see, what is persisted?
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles; AU="-u alice:alicepw"; D="$DATA/projects/a/files/q4"; A="$DAVURL/Project%20A/q4"
SSHOPTS="-oStrictHostKeyChecking=no -oUserKnownHostsFile=/dev/null -oPreferredAuthentications=password -oPubkeyAuthentication=no -oLogLevel=ERROR"
S() { local t0=$(date +%s.%N); sshpass -p alicepw sftp $SSHOPTS -P 32022 alice@127.0.0.1 <<< "cd \"/Project A/q4\""$'\n'"$1" 2>&1 | grep -v '^sftp>' | sed 's/^/    sftp: /'; echo "    (sftp took $(python3 -c "print(round($(date +%s.%N)-$t0,1))")s)"; }
W() { local t0=$(date +%s.%N); local c=$(curl -s -o /tmp/q4-dav.body -w '%{http_code}' $AU "$@"); echo "    dav: http=$c body=$(head -c 120 /tmp/q4-dav.body | tr '\n' ' ') (took $(python3 -c "print(round($(date +%s.%N)-$t0,1))")s)"; }
disk() { echo "    disk: $(cd $D && for f in $(ls -A | sort); do if [ -f $f ]; then echo -n "$f[$(head -c 12 $f)] "; else echo -n "$f/ "; fi; done)"; }
fail() { CTL set actions.$1 '{"status":500}'; }
ok() { CTL del actions.$1; }

# seed
mkdir -p $D && chown 1000:1000 $D
CSFTP $AU -T $T/v1.txt "$SFTPURL/Project%20A/q4/existing-s.txt"; CSFTP $AU -T $T/v1.txt "$SFTPURL/Project%20A/q4/existing-w.txt"
for f in dl ren-s ren-w del-s del-w pdel-s pdel-w; do echo "content-$f" | CSFTP $AU -T - "$SFTPURL/Project%20A/q4/$f.txt"; done
echo "seeded:"; disk

echo "(a) pre-upload=500"; fail pre-upload; MARK "Q4a pre-upload 500"
S "put $T/small.txt new-a-s.txt"; W -T $T/small.txt "$A/new-a-w.txt"; disk; ok pre-upload

echo "(b1) upload=500, new file"; fail upload; MARK "Q4b1 upload 500 new file"
S "put $T/small.txt new-b-s.txt"; W -T $T/small.txt "$A/new-b-w.txt"; disk
echo "(b2) upload=500, overwrite existing (v1 -> v2)"; MARK "Q4b2 upload 500 overwrite"
S "put $T/v2.txt existing-s.txt"; W -T $T/v2.txt "$A/existing-w.txt"; disk; ok upload

echo "(c) pre-download=500"; fail pre-download; MARK "Q4c pre-download 500"
S "get dl.txt /tmp/q4c-s.out"; W "$A/dl.txt"; disk; ok pre-download

echo "(d) download=500"; fail download; MARK "Q4d download 500"
rm -f /tmp/q4d-s.out; S "get dl.txt /tmp/q4d-s.out"; echo "    sftp client file: $(cat /tmp/q4d-s.out 2>&1)"; W "$A/dl.txt"; disk; ok download

echo "(e) rename=500"; fail rename; MARK "Q4e rename 500"
S "rename ren-s.txt ren-s-renamed.txt"; W -X MOVE -H "Destination: $A/ren-w-renamed.txt" "$A/ren-w.txt"; disk; ok rename

echo "(f) mkdir=500"; fail mkdir; MARK "Q4f mkdir 500"
S "mkdir dir-s"; W -X MKCOL "$A/dir-w"; disk; ok mkdir

echo "(g) delete=500"; fail delete; MARK "Q4g delete 500"
S "rm del-s.txt"; W -X DELETE "$A/del-w.txt"; disk; ok delete

echo "(h) pre-delete=500"; fail pre-delete; MARK "Q4h pre-delete 500"
S "rm pdel-s.txt"; W -X DELETE "$A/pdel-w.txt"; disk; ok pre-delete

echo "(i) rmdir=500"; MARK "Q4i rmdir 500 setup"; S "mkdir rd-s"; W -X MKCOL "$A/rd-w"; fail rmdir; MARK "Q4i rmdir 500"
S "rmdir rd-s"; W -X DELETE "$A/rd-w"; disk; ok rmdir

echo "(j) copy=500 (WebDAV COPY + sftpgo-copy)"; fail copy; MARK "Q4j copy 500"
W -X COPY -H "Destination: $A/dl-copy-w.txt" "$A/dl.txt"
sshpass -p alicepw ssh $SSHOPTS -p 32022 alice@127.0.0.1 'sftpgo-copy "/Project A/q4/dl.txt" "/Project A/q4/dl-copy-s.txt"' 2>&1 | sed 's/^/    ssh: /'; disk; ok copy
MARK "Q4 end"
