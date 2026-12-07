#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
# Regenerate internal/store/sqlc from internal/migrations/sql and internal/store/queries.
# Usage: scripts/sqlc.sh [vet]   (vet runs sqlc's query checks instead of generating)
set -eu
cd "$(dirname "$0")/.."
SQLC="github.com/sqlc-dev/sqlc/cmd/sqlc@${SQLC_VERSION:-v1.30.0}"
exec go run "$SQLC" "${1:-generate}"
