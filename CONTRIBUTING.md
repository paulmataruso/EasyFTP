# Contributing to EasyFTP

Thanks for helping. Bug reports, documentation fixes and pull requests are all welcome.

## Reporting bugs and asking for features

Open an issue using the bug report or feature request template. Include the EasyFTP version (shown on the portal's **About** page), your TLS mode, and the steps to reproduce. Leave out real client names, files and IP addresses.

Security problems are different: please report them privately as described in [SECURITY.md](SECURITY.md).

## Working on the code

| Part | Where | Stack |
|---|---|---|
| API, worker and `easyftp` command | `cmd/`, `internal/` | Go 1.27, PostgreSQL 18 |
| API contract | `api/openapi.yaml` | OpenAPI 3.1; server and client types are generated from it |
| Web app | `web/` | React, TypeScript, Vite, vitest, Playwright |
| Windows app | `desktop/` | Tauri 2 (Rust), built in Docker with `make desktop` |
| Deployment | `deploy/`, `Dockerfile` | Docker Compose, Caddy, SFTPGo |

The [development guide](dev/development.md) covers building, running a local database, tests and code generation. The checks a pull request must pass are the ones in [`.github/workflows/ci.yml`](.github/workflows/ci.yml):

```sh
gofmt -l cmd internal && go vet ./... && go test -race ./...
make gen-check                       # generated code matches api/openapi.yaml and the SQL
cd web && npx tsc --noEmit && npx eslint . && npx vitest run && npm run build
```

Every source file starts with `SPDX-License-Identifier: AGPL-3.0-only` (`scripts/check-spdx.sh` checks it).

## Design and architecture

The architecture documents, design system, prototypes and research behind EasyFTP are in [`dev/`](dev/README.md). Read the relevant one before changing permissions, the audit log or the file-transfer integration.

## License

By contributing you agree that your contribution is licensed under the [GNU AGPL v3.0 only](LICENSE), like the rest of EasyFTP.
