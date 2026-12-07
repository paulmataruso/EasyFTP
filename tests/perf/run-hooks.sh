#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-only
# usage: run-hooks.sh <project> <secret-file> <project-storage-key> <virtual-path> [extra -e K=V ...]
P=$1; SEC=$2; KEY=$3; VP=$4; shift 4
docker run --rm --user 0 --network ${P}_backend -v "$(cd "$(dirname "$0")" && pwd)":/s:ro -v "$SEC":/secret:ro \
  -e BASE=http://app:8081 -e PROJECT_KEY="$KEY" -e VPATH="$VP" "$@" grafana/k6 run --summary-trend-stats="avg,med,p(90),p(95),p(99),max" /s/hooks.js
