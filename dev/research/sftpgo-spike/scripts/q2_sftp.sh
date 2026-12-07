#!/bin/bash
# Q2: one SFTP session exercising every action (OpenSSH sftp via sshpass)
source /home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts/lib.sh
T=$SPIKE/testfiles
SSHOPTS="-oStrictHostKeyChecking=no -oUserKnownHostsFile=/dev/null -oPreferredAuthentications=password -oPubkeyAuthentication=no -oLogLevel=ERROR"
MARK "Q2 sftp session"
sshpass -p alicepw sftp $SSHOPTS -P 32022 alice@127.0.0.1 <<CMDS
cd "/Project A"
put $T/small.txt q2-sftp.txt
put $T/small.txt q2-sftp.txt
get q2-sftp.txt /tmp/q2-sftp.dl
mkdir q2dir
rename q2-sftp.txt q2dir/q2-renamed.txt
copy q2dir/q2-renamed.txt q2-copy.txt
rm q2-copy.txt
rm q2dir/q2-renamed.txt
rmdir q2dir
ls -la
CMDS
echo "sftp rc=$?"
MARK "Q2 ssh_cmd sha256sum"
echo hi > /tmp/hi.txt
sshpass -p alicepw sftp $SSHOPTS -P 32022 alice@127.0.0.1 <<< $'put /tmp/hi.txt "/Project A/hash.txt"' >/dev/null
sshpass -p alicepw ssh $SSHOPTS -p 32022 alice@127.0.0.1 'sha256sum "/Project A/hash.txt"'; echo "ssh_cmd rc=$?"
MARK "Q2 ssh_cmd sftpgo-copy"
sshpass -p alicepw ssh $SSHOPTS -p 32022 alice@127.0.0.1 'sftpgo-copy "/Project A/hash.txt" "/Project A/hash-copy.txt"'; echo "sftpgo-copy rc=$?"
MARK "Q2 ssh_cmd sftpgo-remove"
sshpass -p alicepw ssh $SSHOPTS -p 32022 alice@127.0.0.1 'sftpgo-remove "/Project A/hash-copy.txt"'; echo "sftpgo-remove rc=$?"
MARK "Q2 sftp end"
ls -la "$DATA/projects/a/files"
