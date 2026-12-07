#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-only
# End-to-end SFTP: N parallel sessions, each doing login+ls (timed) and then login+ls+put of a 1 MB file.
# usage: SSHPASS=... sftp_e2e.sh <host> <port> <user> <remote-dir> [N=20] [outfile]
# (credential via the SSHPASS env var of a throwaway test user; sftp -b disables password auth, so commands go via stdin)
HOST=$1; PORT=$2; USERN=$3; RDIR=$4; N=${5:-20}; OUT=${6:-/dev/stdout}
: "${SSHPASS:?set SSHPASS to the test-user password}"
T=$(mktemp -d); head -c 1048576 /dev/urandom > $T/payload.bin
SF="sshpass -e sftp -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -P $PORT"
one() {
  i=$1
  s=$(date +%s%N); printf 'ls "%s"\n' "$RDIR" | $SF $USERN@$HOST >$T/o$i 2>$T/e$i; rc1=$?; grep -qiE "couldn't|can't|not found|no such|failure|denied" $T/o$i $T/e$i && rc1=9; e=$(date +%s%N)
  login_ms=$(( (e-s)/1000000 ))
  s=$(date +%s%N); printf 'ls "%s"\nput %s "%s/e2e-%s-%s.bin"\n' "$RDIR" "$T/payload.bin" "$RDIR" "$$" "$i" | $SF $USERN@$HOST >$T/p$i 2>>$T/e$i; rc2=$?; grep -qiE "couldn't|can't|not found|no such|failure|denied" $T/p$i $T/e$i && rc2=9; e=$(date +%s%N)
  echo "$i $login_ms $(( (e-s)/1000000 )) $rc1 $rc2"
}
for i in $(seq 1 $N); do one $i & done > $T/res.txt; wait
cp $T/res.txt "$OUT" 2>/dev/null
python3 - "$T/res.txt" <<'P'
import sys
rows=[list(map(int,l.split())) for l in open(sys.argv[1]) if l.strip()]
def pct(v,p):
    v=sorted(v); return v[min(len(v)-1,int(round(p/100*(len(v)-1))))]
lg=[r[1] for r in rows]; tt=[r[2] for r in rows]
print(f"sessions={len(rows)} failures={sum(1 for r in rows if r[3] or r[4])}")
print(f"login+ls ms  p50={pct(lg,50)} p95={pct(lg,95)} max={max(lg)}")
print(f"ls+put 1MB ms p50={pct(tt,50)} p95={pct(tt,95)} max={max(tt)}")
P
# every put must have landed: list the directory and count this run's files
n=$(printf 'ls -1 "%s"\n' "$RDIR" | $SF $USERN@$HOST 2>/dev/null | grep -c "e2e-$$-")
echo "files present after run: $n of $N"
rm -rf $T
