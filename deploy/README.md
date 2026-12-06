# EasyFTP deployment

Compose stack: `postgres`, `migrate` (one-shot), `app`, `worker`, `sftpgo`, `web` (Caddy + SPA) and optional `clamav` (profile `av`). Design: [docs/deployment/docker.md](../docs/deployment/docker.md).

Requirements: Linux, Docker Engine 24+ with the Compose v2 plugin, Go 1.27 (to build `bin/easyftp` for `init`).

## Quick start

```sh
make images                     # builds easyftp:dev and easyftp-web:dev
make init DIR=/srv/easyftp INIT_ARGS="<flags for your TLS mode, see below>"
make up   DIR=/srv/easyftp      # docker compose up -d with the right override files
make ps DIR=/srv/easyftp        # wait until all services are healthy
curl http://<host>/api/v1/meta  # then check /readyz through the app
```

`easyftp init --dir DIR` writes `DIR/.env` (no secrets), `DIR/config/secrets/*`, `config/sftpgo/` (rendered SFTPGo config and SSH host keys), `config/tls/` and the `data/`, `postgres/`, `logs/` directories. `DIR` defaults to `/srv/easyftp`. Re-running `make up` after editing `.env` recreates changed containers.

`make up` picks compose files from `EASYFTP_TLS_MODE` and `EASYFTP_FTP_ENABLED` in `DIR/.env`. Without make:

```sh
docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml \
  [-f deploy/docker-compose.tls.yml]   `# acme, selfsigned only: publishes HTTPS` \
  [-f deploy/docker-compose.ftp.yml]   `# only if EASYFTP_FTP_ENABLED=true` \
  up -d
```

## TLS modes

Set by `EASYFTP_TLS_MODE`. Caddy loads `deploy/caddy/modes/<mode>.caddy` (`import /etc/caddy/modes/{$EASYFTP_TLS_MODE}.caddy`).

| Mode | Needs | Published web ports | Notes |
|---|---|---|---|
| `acme` | public DNS name, 80/443 reachable | `HTTP_PORT`:80 and `HTTPS_PORT`:443 | `EASYFTP_PUBLIC_HOSTNAME` and `EASYFTP_ACME_EMAIL` are required. HSTS on |
| `selfsigned` | hostname or IP | 80 (redirect) and 443 | Caddy internal CA for `EASYFTP_PUBLIC_HOSTNAME`; browsers warn until the CA is trusted. HSTS on |
| `http` | `EASYFTP_ALLOW_INSECURE_HTTP=true` | `HTTP_PORT`:80 only, 443 never published | Cleartext: trusted LAN or VPN only. No HSTS, no redirect |
| `external` | an existing TLS proxy | `HTTP_PORT`:80 | Set `EASYFTP_TRUSTED_PROXIES` (space-separated CIDRs). The proxy must keep the original `Host`, not buffer `/uploads` and `/dav`, and not cap their body size |

Example `INIT_ARGS` (flag names are the ones `easyftp init --help` reports):

```sh
# acme
make init INIT_ARGS="--tls-mode acme --hostname files.example.com --acme-email ops@example.com"
# selfsigned on an IP
make init INIT_ARGS="--tls-mode selfsigned --hostname 192.168.1.50"
# external proxy
make init INIT_ARGS="--tls-mode external --trusted-proxies 10.0.0.0/8 --http-port 8080"
```

### http on a LAN IP

```sh
./bin/easyftp init --dir /srv/easyftp --tls-mode http --allow-insecure-http \
  --bind-addr 172.16.0.45 --http-port 80 --public-url http://172.16.0.45
make up
```

Published: `172.16.0.45:80` (web) and `172.16.0.45:2222` (SFTP) only. SFTP stays encrypted; web credentials, cookies and files cross the network in cleartext.

## Ports

| Host | Container | Service | When |
|---|---|---|---|
| `EASYFTP_HTTP_PORT` (80) | web:80 | SPA, `/api`, `/uploads`, `/dav` | always |
| `EASYFTP_HTTPS_PORT` (443) | web:443 | same, TLS | acme, selfsigned |
| `EASYFTP_SFTP_PORT` (2222) | sftpgo:2022 | SFTP | always |
| `EASYFTP_FTP_PORT` (21), passive `EASYFTP_FTP_PASSIVE_MIN-MAX` (50000-50049) | sftpgo | explicit FTPS | `docker-compose.ftp.yml`, FTP enabled |

All are bound to `EASYFTP_BIND_ADDR`. Never published: Postgres 5432, app 8080/8081, SFTPGo REST 8080 and WebDAV 8090 (reached only through Caddy at `/dav`). `:8081` hooks are never routed by Caddy.

## Storage and secrets

Bind mounts from `.env`: `EASYFTP_DATA_ROOT` (to `/data`), `EASYFTP_CONFIG_DIR` (secrets, `sftpgo/`, `tls/`; read-only in containers), `EASYFTP_POSTGRES_DIR`, `EASYFTP_LOG_DIR` (`sftpgo/` to `/srv/logs`). Caddy state (ACME account, internal CA) lives in the named volumes `caddy_data` and `caddy_config`.

Each container gets only the secret files it needs, mounted read-only at `/config/secrets/<name>` (app: `db_app_password`, `sftpgo_api_key`, `hook_shared_secret`, `session_key`, `csrf_key`; worker: `db_worker_password`, `sftpgo_api_key`, `audit_signing_key`; migrate: `db_owner_password`). SFTPGo reads its database password and hook secret from the rendered `config/sftpgo/sftpgo.json` (mode 0440). Postgres receives the six `db_*` files as compose secrets; its entrypoint copies them to a postgres-owned tmpfs before the stock entrypoint runs.

## Database bootstrap

`postgres/initdb/01-roles.sh` runs once, when `EASYFTP_POSTGRES_DIR` is empty: it creates the roles `easyftp_owner`, `easyftp_app`, `easyftp_worker`, `easyftp_readonly`, `sftpgo`, the databases `easyftp` and `sftpgo`, the extensions `citext`, `pg_trgm`, `btree_gist`, and revokes `CONNECT` from PUBLIC so each role reaches only its own database. Changing a password secret later requires `ALTER ROLE` (or re-initialising an empty data dir). Migrations run only in the `migrate` service.

## Health checks and startup order

`postgres` (`pg_isready`) then `migrate` (exit 0) then `app` (`/healthz`) then `sftpgo` and `worker`, then `web`. Compose uses `/healthz` for `app` because `/readyz` also checks SFTPGo, which itself waits for `app` (hooks). Check `/readyz` through Caddy after startup.

## Image pins

Third-party images are pinned by tag and digest in `docker-compose.yml`, `Dockerfile` and `deploy/web/Dockerfile`. To bump: `docker pull IMAGE && docker inspect --format '{{index .RepoDigests 0}}' IMAGE`, review, update the digest. SFTPGo uses the `-alpine` variant because its image has a `wget` for the health check.

## Make targets

`build`, `test`, `web`, `images`, `init`, `up`, `down`, `logs`, `ps`, `migrate-check` (migrations up/down/up against a throwaway postgres:18 on 127.0.0.1:55433).
