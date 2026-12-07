#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Regenerate everything derived from api/openapi.yaml (the source of truth):
#   internal/httpapi/gen/api.gen.go        oapi-codegen (pinned via the go.mod tool directive)
#   internal/httpapi/gen/opsmeta.go        tools/opsmeta
#   internal/httpapi/gen/unimplemented.go  tools/opsmeta
#   web/src/api/schema.d.ts                openapi-typescript (web/package-lock.json)
# Requires go; runs `npm ci` in web/ when node_modules is missing.
set -euo pipefail
cd "$(dirname "$0")/.."

go tool oapi-codegen -config internal/httpapi/gen/gen.yaml api/openapi.yaml
go run ./tools/opsmeta -spec api/openapi.yaml -out internal/httpapi/gen

[ -d web/node_modules ] || (cd web && npm ci)
(cd web && npm run --silent gen:api >/dev/null)
echo "generated"
