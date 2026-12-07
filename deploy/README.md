# EasyFTP deployment

Compose stack: `postgres`, `migrate` (one-shot), `app`, `worker`, `sftpgo`, `web` (Caddy + SPA) and optional `clamav` (profile `av`). Design: [docs/deployment/docker.md](../docs/deployment/docker.md).

Requirements: Linux, Docker Engine 24+ with the Compose v2 plugin, Go 1.27 (to build `bin/easyftp` for `init`).

## Quick start

```sh
make images                     # builds easyftp:dev and easyftp-web:dev
make init DIR=/srv/easyftp INIT_ARGS="<flags for your TLS mode, see below>"
make up   DIR=/srv/easyftp      # docker compose up -d with the right override files
make ps DIR=/srv/easyftp        # wait until all services are healthy
curl http://<host>/api/v1/meta  # reachable through Caddy; /readyz and /healthz are internal (not routed by Caddy)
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
make init INIT_ARGS="--tls-mode acme --public-hostname files.example.com --acme-email ops@example.com"
# selfsigned on an IP
make init INIT_ARGS="--tls-mode selfsigned --public-hostname 192.168.1.50"
# any mode: add --clamav for virus scanning (starts the clamav service, profile av)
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

Windows mapped drives (WebDAV) and plain HTTP: Windows only sends a password to a WebDAV server over HTTPS, so on an `http` install **Map network drive** fails until each PC is told to allow it. For testing only, on the Windows PC in an administrator Command Prompt:

```bat
reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v BasicAuthLevel /t REG_DWORD /d 2 /f
reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f
net stop webclient & net start webclient
```

Then map `http://172.16.0.45/dav` with **Connect using different credentials**. The second line raises Windows' 50 MB per-file limit for mapped drives to 4 GB (it applies over HTTPS too). Over HTTPS (any other TLS mode) the first line isn't needed. Caddy answers Windows' WebDAV discovery requests at the site root (`OPTIONS /`, `PROPFIND /`); files are only ever served under `/dav`, after authentication.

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

`postgres` (`pg_isready`) then `migrate` (exit 0) then `app` (`/healthz`) then `sftpgo` and `worker`, then `web`. Compose uses `/healthz` for `app` because `/readyz` also checks SFTPGo, which itself waits for `app` (hooks). Caddy does not route `/readyz` or `/healthz` to the internet; check readiness from the host with `docker compose exec web wget -qO- http://app:8080/readyz`.

## Image pins

Third-party images are pinned by tag and digest in `docker-compose.yml`, `Dockerfile` and `deploy/web/Dockerfile`. To bump: `docker pull IMAGE && docker inspect --format '{{index .RepoDigests 0}}' IMAGE`, review, update the digest. SFTPGo uses the `-alpine` variant because its image has a `wget` for the health check.

## Make targets

`build`, `test`, `web`, `images`, `init`, `up`, `down`, `logs`, `ps`, `migrate-check` (migrations up/down/up against a throwaway postgres:18 on 127.0.0.1:55433).

## Portal admin bootstrap

The portal admin is created once, inside the app container (no password is ever stored in `.env`):

```sh
docker compose exec app easyftp admin bootstrap --username admin --generate            # prints a random password once; change forced at first login
printf '%s' "$PW" | docker compose exec -T app easyftp admin bootstrap --username admin --password-stdin [--display-name N] [--email E]
docker compose exec app easyftp admin bootstrap --username admin --generate --reset-password   # reset the existing admin
```

It refuses when an admin already exists (unless `--reset-password`). The password must pass the policy (12-128 characters, not common, not containing the username). The single exception: with `EASYFTP_TLS_MODE=http` **and** `EASYFTP_ALLOW_INSECURE_HTTP=true`, a weak password (for example `admin`/`admin` on a LAN test box) is accepted for a new admin, with a warning and an audit event (`security.weak_password_bootstrap`). Never use this on a network you do not trust. Resets never accept weak passwords.

Unattended alternative, read at `serve` startup: set `EASYFTP_BOOTSTRAP_ADMIN_USERNAME` in the app environment and put the password in the secret file `/config/secrets/bootstrap_admin_password` (mounted read-only like the other secrets). If no admin exists and both are present, the admin is created (same rules, logged); otherwise nothing happens. Remove the secret file afterwards. Set `EASYFTP_TRUSTED_PROXIES` to the compose network CIDR so the real client IP is taken from Caddy's `X-Forwarded-For` (otherwise lockout and audit see the proxy address).
