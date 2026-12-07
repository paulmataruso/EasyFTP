# source me. Helpers for the spike.
SPIKE=/home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike
CTL() { python3 $SPIKE/scripts/ctl.py "$@"; }
HOOKS() { python3 $SPIKE/scripts/hooks.py "$@"; }
MARK() { curl -s -o /dev/null "http://127.0.0.1:32090/mark?label=$(python3 -c 'import sys,urllib.parse;print(urllib.parse.quote(sys.argv[1]))' "$1")"; echo "=== MARK $1"; }
TOKEN() { curl -s -u admin:spike-admin-pw http://127.0.0.1:32081/api/v2/token | python3 -c 'import sys,json;print(json.load(sys.stdin)["access_token"])'; }
API() { local m=$1 p=$2; shift 2; curl -s -X "$m" -H "Authorization: Bearer $(TOKEN)" -H 'Content-Type: application/json' "http://127.0.0.1:32081/api/v2$p" "$@"; echo; }
SFTPURL=sftp://127.0.0.1:32022
FTPURL=ftp://127.0.0.1:32021
DAVURL=http://127.0.0.1:32080
DATA=$SPIKE/data
LOGF=$SPIKE/logs/sftpgo.log
# curl sftp needs -k (unknown host key)
CSFTP() { curl -sS -k "$@"; }
