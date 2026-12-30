#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Smoke and lock-down check of the CAD converter sidecar image. It starts a
# throwaway container with the limits of deploy/docker-compose.yml, converts the
# sample drawings, feeds it bad input and checks what the container can reach.
#   scripts/check-cadconvert.sh [image]      (default easyftp-cadconvert:dev)
set -uo pipefail
cd "$(dirname "$0")/.."
image="${1:-easyftp-cadconvert:dev}"
name="easyftp-cadconvert-check-$$"
dir=$(mktemp -d)
chmod 0777 "$dir" # the container's uid creates the socket
mkdir "$dir/sock" "$dir/work"
chmod 0777 "$dir/sock"
trap 'docker rm -f "$name" >/dev/null 2>&1; rm -rf "$dir" 2>/dev/null' EXIT
fail=0
check() { # label, command...
  local label=$1
  shift
  if "$@" >/dev/null 2>&1; then echo "ok   $label"; else
    echo "FAIL $label"
    fail=1
  fi
}

docker run -d --name "$name" --network none --read-only --cap-drop ALL --security-opt no-new-privileges \
  --user 10001:10001 --memory 1536m --memory-swap 1536m --cpus 2 --pids-limit 64 \
  --tmpfs /tmp:size=512m,uid=10001,gid=10001,mode=0700,noexec,nosuid,nodev \
  -v "$dir/sock:/run/cadconvert" "$image" >/dev/null || exit 1
for _ in $(seq 50); do [[ -S $dir/sock/convert.sock ]] && break; sleep 0.2; done

call() { curl -s -m 150 --unix-socket "$dir/sock/convert.sock" "$@"; }
convert() { # format, input file, output file; prints the status
  call -o "$3" -w '%{http_code}' -H 'Content-Type: application/octet-stream' --data-binary "@$2" "http://c/convert?format=$1"
}
answers() { # format, input, status, code
  local got
  got=$(convert "$1" "$2" "$dir/work/answer")
  [[ $got == "$3" ]] && grep -q "\"$4\"" "$dir/work/answer"
}
is_dxf() { # format, input
  local out="$dir/work/out.dxf"
  [[ $(convert "$1" "$2" "$out") == 200 ]] &&
    [[ $(head -n 40 "$out" | tr -d '\r ' | grep -m1 -x -A0 'SECTION') == SECTION ]] &&
    tail -n 2 "$out" | grep -q EOF && grep -q 'CONFERENCE' "$out"
}

check "health" call -f http://c/healthz
check "DWG sample converts to DXF" is_dxf dwg "web/e2e/fixtures/cad/A-101 Floor Plan.dwg"
check "DGN V7 sample converts to DXF" is_dxf dgn "web/e2e/fixtures/cad/A-101 Floor Plan.dgn"
printf '\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1rest' >"$dir/work/v8.dgn"
check "DGN V8 is refused" answers dgn "$dir/work/v8.dgn" 422 dgn_v8_unsupported
echo '<OGRVRTDataSource/>' >"$dir/work/vrt.dgn"
check "another GDAL format named .dgn is refused" answers dgn "$dir/work/vrt.dgn" 422 unsupported_file
{ printf 'AC1015'; head -c 4000 /dev/urandom; } >"$dir/work/bad.dwg"
check "a corrupt DWG fails cleanly" answers dwg "$dir/work/bad.dwg" 422 conversion_failed
truncate -s $((101 << 20)) "$dir/work/big.dwg"
check "an oversized input is refused" bash -c '[[ $(curl -s -o /dev/null -w "%{http_code}" -m 60 --unix-socket "$1" -H "Expect: 100-continue" --data-binary "@$2" "http://c/convert?format=dwg") == 413 ]]' _ "$dir/sock/convert.sock" "$dir/work/big.dwg"
check "still healthy, still running" call -f http://c/healthz

inspect() { docker inspect -f "$1" "$name"; }
check "no network but loopback" test "$(docker exec "$name" sh -c 'ls /sys/class/net')" = lo
check "not root" test "$(docker exec "$name" id -u)" = 10001
check "no capabilities" test "$(docker exec "$name" awk '/^CapEff/{print $2}' /proc/self/status)" = 0000000000000000
check "no new privileges" test "$(docker exec "$name" awk '/^NoNewPrivs/{print $2}' /proc/self/status)" = 1
check "root filesystem is read-only" test "$(inspect '{{.HostConfig.ReadonlyRootfs}}')" = true
check "scratch is left empty" test -z "$(docker exec "$name" ls -A /tmp)"
want=$(sed -nE 's/^const ConverterVersion = "libredwg-([0-9.]+)\.[0-9]+"$/\1/p' internal/cadpreview/cadpreview.go)
check "dwg2dxf is LibreDWG $want" sh -c "docker exec $name dwg2dxf --version | grep -qx 'dwg2dxf $want'"
check "LibreDWG licence and source are in the image" docker exec "$name" test -s /usr/src/libredwg/libredwg-source.tar.xz -a -s /usr/share/licenses/libredwg/COPYING

# The compose file must keep the lock-down.
svc=$(sed -n '/^  cadconvert:$/,/^  clamav:$/p' deploy/docker-compose.yml)
for want in '<<: *hardening' 'network_mode: none' 'user: "10001:10001"' 'mem_limit:' 'pids_limit:' 'cpus:'; do
  check "compose: $want" grep -qF -- "$want" <<<"$svc"
done

[[ $fail == 0 ]] && echo "cadconvert: all checks passed" || docker logs "$name" 2>&1 | tail -20
exit $fail
