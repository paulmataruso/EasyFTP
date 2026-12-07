# Development guide

Backend: Go 1.27, single binary `easyftp` built from `./cmd/easyftp`. Module `github.com/paulmataruso/easyftp`.

## Build and test

```sh
go build -ldflags "-X github.com/paulmataruso/easyftp/internal/version.Version=0.1.0 \
                   -X github.com/paulmataruso/easyftp/internal/version.Commit=$(git rev-parse --short HEAD)" \
         -o bin/easyftp ./cmd/easyftp
gofmt -l .            # must print nothing
go vet ./...
go test -race ./...
```

Unit tests need no database or Docker.

## Run migrations against a local Postgres

Migrations run as `easyftp_owner` and assume the roles, databases and extensions exist. In the deployed stack the Postgres init script creates them; locally, do it by hand:

```sh
docker run -d --rm --name ef-pg -e POSTGRES_PASSWORD=x -p 127.0.0.1:55433:5432 postgres:18-alpine
docker exec -i ef-pg psql -U postgres -v ON_ERROR_STOP=1 <<'SQL'
CREATE ROLE easyftp_owner    LOGIN PASSWORD 'ownerpw';
CREATE ROLE easyftp_app      LOGIN PASSWORD 'apppw';
CREATE ROLE easyftp_worker   LOGIN PASSWORD 'workerpw';
CREATE ROLE easyftp_readonly LOGIN PASSWORD 'ropw';
CREATE ROLE sftpgo           LOGIN PASSWORD 'sgpw';
CREATE DATABASE easyftp OWNER easyftp_owner;
CREATE DATABASE sftpgo  OWNER sftpgo;
\c easyftp
CREATE EXTENSION citext; CREATE EXTENSION pg_trgm; CREATE EXTENSION btree_gist;
SQL

mkdir -p /tmp/ef-secrets
printf ownerpw  > /tmp/ef-secrets/db_owner_password
printf apppw    > /tmp/ef-secrets/db_app_password
printf workerpw > /tmp/ef-secrets/db_worker_password
export EASYFTP_SECRETS_DIR=/tmp/ef-secrets EASYFTP_DB_HOST=127.0.0.1 EASYFTP_DB_PORT=55433

bin/easyftp migrate up
bin/easyftp migrate status
bin/easyftp migrate down --all     # then up again to check reversibility
docker rm -f ef-pg
```

Migrations live in `internal/migrations/sql/` (goose format, embedded in the binary). Every file has a working `Down`. Production policy is forward-only (docker.md section 10); `down` exists for development and CI.

Notes on the schema:

- `audit.events` is partitioned monthly. The first migration creates the current month plus three; the worker will create further partitions in a later phase.
- Append-only triggers on `audit.events`, `attachments`, `checkpoints` and `chain_head` reject UPDATE, DELETE and TRUNCATE for every role, the owner included. `audit.verification_runs` and `audit.archives` stay mutable because the worker updates them.
- `audit.seal_batch()` and `audit.drop_archived_partition()` are Phase 3 stubs with the final signatures and privileges.

## Running the services locally

```sh
export EASYFTP_TLS_MODE=http EASYFTP_ALLOW_INSECURE_HTTP=true EASYFTP_PUBLIC_HOSTNAME=127.0.0.1
export EASYFTP_LISTEN_ADDR=127.0.0.1:8080 EASYFTP_HOOK_LISTEN_ADDR=127.0.0.1:8081 EASYFTP_DATA_ROOT=/tmp/ef-data
mkdir -p /tmp/ef-data && printf 'dev-hook-secret' > /tmp/ef-secrets/hook_shared_secret
bin/easyftp serve     # /readyz stays 503 until SFTPGo answers at EASYFTP_SFTPGO_URL
bin/easyftp worker    # heartbeat every 10 s
bin/easyftp worker --healthcheck
```

## CLI reference

| Command | Purpose |
|---|---|
| `easyftp serve` | Public API on `:8080` (`/healthz`, `/readyz`, `/api/v1/meta`) and SFTPGo hook listener on `:8081`. |
| `easyftp worker [--healthcheck]` | Background loop (heartbeat only for now). `--healthcheck` exits 0 when the heartbeat is under 30 s old. |
| `easyftp migrate up` / `down [--all]` / `status` / `version` | Schema management as `easyftp_owner`. `--wait` (default 30s) waits for the database. |
| `easyftp init --dir DIR [flags]` | Create the host layout, secrets, SFTP host keys, FTPS certificate, `sftpgo.json` and `.env`. Never overwrites existing secrets or keys without `--force`. Run as root to apply ownership. |
| `easyftp doctor [--dir DIR]` | Same-device check, rename probe, secret permissions, TLS rule, free space. Exit 1 on a failure. With `--dir` it inspects the host layout. |
| `easyftp version` | Version and commit (`-ldflags`, default `dev`). |

`init` flags: `--dir` (default `/srv/easyftp`), `--tls-mode acme|selfsigned|http|external`, `--public-hostname`, `--public-url`, `--bind-addr`, `--http-port`, `--https-port`, `--sftp-port`, `--acme-email` (required in acme mode), `--allow-insecure-http`, `--ftp-enabled`, `--uid`, `--gid`, `--force`.

Exit codes: `0` success, `1` failure, `2` configuration error (for example `EASYFTP_TLS_MODE=http` without `EASYFTP_ALLOW_INSECURE_HTTP=true`).

## Configuration

Environment variables are the `EASYFTP_*` names in [docker.md section 5](architecture/docker-deployment.md#5-configuration). `EASYFTP_DATA_ROOT` and `EASYFTP_CONFIG_DIR` are host paths on the host and `/data` and `/config` inside containers (compose overrides them). Each container mounts only the secret files it needs; the binary reads only those. Additions used inside containers, all with defaults: `EASYFTP_SECRETS_DIR` (`/config/secrets`), `EASYFTP_LISTEN_ADDR` (`:8080`), `EASYFTP_HOOK_LISTEN_ADDR` (`:8081`), `EASYFTP_SFTPGO_URL` (`http://sftpgo:8080`), `EASYFTP_LOG_LEVEL` (`info`). Secrets are files under the secrets directory, never environment variables. Logs are JSON on stdout; keys and values that look like secrets are redacted.
