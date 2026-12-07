#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# List first-party source files missing "SPDX-License-Identifier: AGPL-3.0-only"
# in their first 15 lines. Covers *.go *.ts *.tsx *.css *.sh and *.sql (migrations).
# Excludes generated code (files carrying the standard generated-file marker, *.gen.go, schema.d.ts),
# sqlc query files (internal/store/queries: sqlc copies leading comments into the generated
# code's doc comments; they are covered by the repository LICENSE),
# vendored and build output (node_modules, vendor, dist, bin, coverage, test-results, .git).
# Set INCLUDE_RESEARCH=1 to also scan dev/research/ (spikes, excluded by default).
# Usage: scripts/check-spdx.sh [-q]   (-q prints only the count). Exit 1 if any file is missing.
set -euo pipefail
cd "$(dirname "$0")/.."
quiet=0; [ "${1:-}" = "-q" ] && quiet=1
want='SPDX-License-Identifier: AGPL-3.0-only'
prune=(-name node_modules -o -name vendor -o -name dist -o -name bin -o -name coverage -o -name test-results -o -name .git -o -name playwright-report)
[ "${INCLUDE_RESEARCH:-0}" = 1 ] || prune+=(-o -path ./dev/research)
missing=0; total=0
while IFS= read -r f; do
  case "$f" in *.gen.go|*/schema.d.ts|*.d.ts|internal/store/queries/*.sql) continue ;; esac
  hdr=$(head -n 15 "$f" || true)
  case "$hdr" in *'Code generated'*|*'DO NOT EDIT'*) continue ;; esac
  total=$((total+1))
  if [[ "$hdr" != *"$want"* ]]; then
    missing=$((missing+1)); [ "$quiet" = 1 ] || echo "$f"
  fi
done < <(find . \( "${prune[@]}" \) -prune -o -type f \( -name '*.go' -o -name '*.ts' -o -name '*.tsx' -o -name '*.css' -o -name '*.sh' -o -name '*.sql' \) -print | sed 's|^\./||' | sort)
echo "check-spdx: $missing of $total first-party files lack '$want'" >&2
[ "$missing" -eq 0 ]
