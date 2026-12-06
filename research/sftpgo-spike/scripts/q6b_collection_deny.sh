#!/bin/bash
# Q6b: WebDAV DELETE of a non-empty collection while pre-delete denies (403, no retries) one file / all files
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
D="$DATA/projects/a/files/q6b"; A="$DAVURL/Project%20A/q6b"
seed() { mkdir -p $D/$1/sub1/sub2 $D/$1/emptydir; echo f1 > $D/$1/f1.txt; echo f2 > $D/$1/sub1/f2.txt; echo f3 > $D/$1/sub1/sub2/f3.txt; chown -R 1000:1000 $D; }
tree() { echo "    disk: $(cd $D && find . -mindepth 1 | sort | tr '\n' ' ')"; }
mkdir -p $D; seed all; tree
CTL set actions.pre-delete '{"status":403}'
MARK "Q6b dav DELETE collection, pre-delete denies every file"
echo "    dav: http=$(curl -s -o /dev/null -w '%{http_code}' -u alice:alicepw -X DELETE "$A/all")"; tree
CTL del actions.pre-delete
MARK "Q6b end"
