#!/bin/bash
# Q5/Q6: pre-delete "trash" pattern (hook moves file out of the tree, returns 200); WebDAV DELETE on a non-empty collection
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
AU="-u alice:alicepw"; D="$DATA/projects/a/files/q5"; A="$DAVURL/Project%20A/q5"
SSHOPTS="-oStrictHostKeyChecking=no -oUserKnownHostsFile=/dev/null -oPreferredAuthentications=password -oPubkeyAuthentication=no -oLogLevel=ERROR"
S() { sshpass -p alicepw sftp $SSHOPTS -P 32022 alice@127.0.0.1 <<< "cd \"/Project A/q5\""$'\n'"$1" 2>&1 | grep -v '^sftp>' | sed 's/^/    sftp: /'; }
W() { echo "    dav: http=$(curl -s -o /dev/null -w '%{http_code}' $AU "$@")"; }
tree() { echo "    disk q5: $(cd $D && find . -mindepth 1 | sort | tr '\n' ' ')"; echo "    trash:   $(ls $DATA/trash | tr '\n' ' ')"; }
seedtree() { # nested tree under q5/$1
  mkdir -p $D/$1/sub1/sub2; echo f1 > $D/$1/f1.txt; echo f2 > $D/$1/sub1/f2.txt; echo f3 > $D/$1/sub1/sub2/f3.txt; mkdir -p $D/$1/emptydir; chown -R 1000:1000 $D; }
mkdir -p $D; chown 1000:1000 $D
for f in s w f; do echo "trash-me-$f" > $D/t-$f.txt; done; chown -R 1000:1000 $D
seedtree coll-normal; seedtree coll-trash
echo "seeded:"; tree

echo "Q6 normal mode: WebDAV DELETE non-empty collection"; MARK "Q6 dav DELETE collection normal"
W -X DELETE "$A/coll-normal"; tree

CTL set actions.pre-delete '{"mode":"trash"}'
echo "Q5 trash mode: SFTP rm"; MARK "Q5 trash sftp rm"; S "rm t-s.txt"; tree
echo "Q5 trash mode: WebDAV DELETE file"; MARK "Q5 trash dav DELETE"; W -X DELETE "$A/t-w.txt"; tree
echo "Q5 trash mode: FTP DELE"; MARK "Q5 trash ftp DELE"; curl -sS $AU "$FTPURL/" -Q "DELE /Project A/q5/t-f.txt" -o /dev/null; echo "    ftp rc=$?"; tree
echo "Q6 trash mode: WebDAV DELETE non-empty collection"; MARK "Q6 dav DELETE collection trash"; W -X DELETE "$A/coll-trash"; tree
CTL del actions.pre-delete
MARK "Q5 end"
