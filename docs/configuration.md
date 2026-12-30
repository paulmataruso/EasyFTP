# Configuration reference

This page is for the person who installs and maintains an EasyFTP server. It lists every `easyftp init` flag, every variable in the generated `.env`, where secrets live, how the install directory is laid out, and how to change settings after the first start. For the install steps see [install.md](install.md); for upgrades, backups and the full command list see [operations.md](operations.md).

Contents: [init flags](#easyftp-init-flags) · [The .env file](#the-env-file) · [Secrets](#secrets) · [Directory layout](#directory-layout) · [Changing settings later](#changing-settings-later) · [Never re-run init --force](#never-re-run-init---force-on-a-live-install) · [Reverse proxy notes](#reverse-proxy-notes) · [Ports](#ports)

## easyftp init flags

`easyftp init` only writes files: the directory tree, secrets, SFTP host keys, a self-signed FTPS certificate, the rendered SFTPGo configuration and `.env`. Run it as root so ownership can be applied. `make init DIR=... INIT_ARGS="..."` runs it for you. Existing secrets, keys and files are never overwritten unless `--force` is given, so re-running `init` with different flags on an existing directory does **not** change `.env`; use `easyftp apply` for that.

| Flag | Default | Meaning |
|---|---|---|
| `--dir` | `/srv/easyftp` | Base directory for everything EasyFTP stores. |
| `--tls-mode` | `acme` | `acme`, `selfsigned`, `external` or `http`. See [install.md](install.md#tls-modes). |
| `--public-hostname` | none | Public DNS name or IP. Names the FTPS certificate and builds the public URL. Required unless `--public-url` is given. |
| `--public-url` | derived from hostname, mode and port | Canonical base URL used in links and emails. |
| `--acme-email` | none | ACME account email. Required in `acme` mode. |
| `--allow-insecure-http` | off | Required with `--tls-mode http`. Acknowledges that traffic is cleartext. |
| `--bind-addr` | `0.0.0.0` | Interface address every published port binds to. |
| `--http-port` | `80` | Published HTTP port. |
| `--https-port` | `443` | Published HTTPS port (`acme`, `selfsigned`). |
| `--sftp-port` | `2222` | Published SFTP port. |
| `--ftp-enabled` | off | Enable explicit FTPS in the SFTPGo config. |
| `--ftp-port` | `21` | Published explicit FTPS port (with `--ftp-enabled`). |
| `--ftps-implicit-port` | `0` (off) | Implicit FTPS port shown to users. |
| `--trusted-proxies` | the Compose backend network | CIDRs or IPs whose `X-Forwarded-For` is trusted. Repeat the flag or separate with commas; `init` writes them to `.env` space-separated. |
| `--clamav` | off | Enable ClamAV scanning: starts the `clamav` service (profile `av`), about 1 to 3 GB RAM. |
| `--uid` | `1000` | Runtime user ID for `app`, `worker` and `sftpgo`. Data files are owned by it. |
| `--gid` | `1000` | Runtime group ID. |
| `--force` | off | Overwrite existing secrets, keys and generated files. See [below](#never-re-run-init---force-on-a-live-install). |

## The .env file

`DIR/.env` is written by `init` and rewritten by `easyftp apply`. It contains no secrets. Compose reads it through `--env-file`, and `make up` reads `EASYFTP_TLS_MODE` and `EASYFTP_FTP_ENABLED` from it to choose the Compose override files. Edit it by hand only for variables that have no flag or Settings page, then run `make up` to recreate changed containers.

| Variable | Default | Meaning |
|---|---|---|
| `EASYFTP_TLS_MODE` | `acme` | `acme`, `selfsigned`, `external` or `http`. |
| `EASYFTP_PUBLIC_HOSTNAME` | from `--public-hostname` | Public name or IP; also used by Caddy as its site name. |
| `EASYFTP_PUBLIC_URL` | derived | Canonical base URL. |
| `EASYFTP_ACME_EMAIL` | from `--acme-email` | Let's Encrypt account email. |
| `EASYFTP_ACME_CA` | empty | Reserved. Written by `init`, but nothing in the 1.0.0 stack reads it; Caddy uses Let's Encrypt. |
| `EASYFTP_ALLOW_INSECURE_HTTP` | `false` | `true` is required for `http` mode. |
| `EASYFTP_TRUSTED_PROXIES` | empty | Space-separated trusted proxy addresses (commas are accepted too). Empty means the Compose backend subnet (`EASYFTP_BACKEND_SUBNET`). |
| `EASYFTP_BACKEND_SUBNET` | `172.30.77.0/24` | Compose backend network. Not written by `init`; add it only if it clashes with your network. |
| `EASYFTP_BIND_ADDR` | `0.0.0.0` | Address published ports bind to. |
| `EASYFTP_HTTP_PORT` | `80` | Published HTTP port. |
| `EASYFTP_HTTPS_PORT` | `443` | Published HTTPS port. |
| `EASYFTP_SFTP_PORT` | `2222` | Published SFTP port. |
| `EASYFTP_FTP_ENABLED` | `false` | Whether explicit FTPS is on; `true` adds the FTP port overlay. |
| `EASYFTP_FTP_PORT` | `21` | Published explicit FTPS port. |
| `EASYFTP_FTP_PASSIVE_MIN` / `_MAX` | `50000` / `50049` | Passive data port range, published 1:1. |
| `EASYFTP_FTP_PASSIVE_IP` | empty | Public IP advertised to FTP clients in passive mode (set when behind NAT). |
| `EASYFTP_FTP_PASSIVE_IP_LAN` | empty | Address advertised to clients on the LAN, when it differs from the public one. |
| `EASYFTP_FTPS_IMPLICIT_PORT` | `0` | Implicit FTPS port shown to users (0 = off). |
| `EASYFTP_CLAMAV_ENABLED` | `false` | Scan uploads with ClamAV. |
| `EASYFTP_CLAMAV_ADDR` | `clamav:3310` | ClamAV daemon address. |
| `COMPOSE_PROFILES` | `av` with `--clamav`, else absent | Compose profile that starts the `clamav` service. |
| `EASYFTP_SMTP_HOST`, `_PORT`, `_USER`, `_FROM`, `_TLS` | empty | Reserved. SMTP is configured in the web Settings, not here, and no SMTP password is ever an environment variable. |
| `EASYFTP_MAX_UPLOAD_BYTES` | empty | Reserved. Loaded by the app but not enforced in 1.0.0. |
| `EASYFTP_TUS_CHUNK_BYTES` | `67108864` (64 MiB) | Reserved. Loaded by the app but not used to size uploads in 1.0.0. |
| `EASYFTP_MIN_FREE_BYTES` | empty | Absolute free-space minimum used by `easyftp doctor`. The upload refusal floor itself is a Settings value, see [operations.md](operations.md#disk-space). |
| `EASYFTP_DB_HOST` / `_PORT` / `_NAME` | `postgres` / `5432` / `easyftp` | Application database location. |
| `EASYFTP_SFTPGO_DB_NAME` | `sftpgo` | SFTPGo's database name. |
| `EASYFTP_DB_SSLMODE` | `disable` | Postgres TLS mode. The database is on an internal Docker network. |
| `EASYFTP_DATA_ROOT` | `DIR/data` | Host path of the data directory (mounted at `/data`). |
| `EASYFTP_CONFIG_DIR` | `DIR/config` | Host path of config, secrets, SFTPGo config and TLS files. |
| `EASYFTP_POSTGRES_DIR` | `DIR/postgres` | Host path of the PostgreSQL data directory. |
| `EASYFTP_LOG_DIR` | `DIR/logs` | Host path of SFTPGo logs. |
| `EASYFTP_AUDIT_ARCHIVE_HOST_DIR` | `DIR/audit-archive` | Host path of archived audit partitions and `anchors.jsonl`. |
| `EASYFTP_BACKUP_DIR` | `DIR/backups` | Default backup destination. |
| `EASYFTP_UID` / `EASYFTP_GID` | `1000` / `1000` | Runtime user and group for the containers. |

## Secrets

Secrets are files under `DIR/config/secrets/`, mode 0440, never environment variables, so they do not appear in `docker inspect` or process listings. `init` generates all of them. Each container is given only the files it needs, mounted read-only at `/config/secrets/<name>`.

| File | Used by |
|---|---|
| `db_postgres_password` | Postgres superuser (first boot) |
| `db_owner_password` | `migrate` (schema owner) |
| `db_app_password` | `app` |
| `db_worker_password` | `worker` |
| `db_readonly_password` | read-only role |
| `db_sftpgo_password` | SFTPGo's database; also in the rendered `sftpgo.json` |
| `sftpgo_api_key` | `app`, `worker` talking to SFTPGo |
| `hook_shared_secret` | SFTPGo to `app` hook authentication |
| `session_key`, `csrf_key` | `app` session cookies and CSRF tokens; `session_key` also signs the office content and callback links (`app`, `worker`) |
| `audit_signing_key` | `worker`: signs audit checkpoints |
| `office_jwt_secret` | JWT signing between `app` and the OnlyOffice `documentserver` |

`EASYFTP_OFFICE_URL` (default `http://documentserver`) is where the app and worker reach the Document Server, and `EASYFTP_OFFICE_APP_URL` (default `http://app:8080`) is where it reaches the app. The defaults match the Compose stack.

### Office editing and project quotas

- **Conversions** are checked against the size of the result, inside the transaction that would store it: a result that takes the project over its quota fails the job with `quota_exceeded`, is audited and writes nothing. The free-disk floor applies too.
- **Editor saves are never refused for quota**, so edits are not lost; a project can end up somewhat over its quota that way. Instead, no new edit session starts in a project at or over its quota (`409 quota_exceeded`; the file still opens for viewing). Joining a session that is already open stays possible.
- The free-disk floor applies to saves. A save that hits it, or any other temporary failure, is answered with `503` and the Document Server posts it again (by default three retries within a few seconds).

### Office networks

The Document Server shares no Docker network with SFTPGo, ClamAV or PostgreSQL: it is on `office` (with `app` and `worker`) and `office_web` (with `web`). Through Caddy, `/onlyoffice/` serves only the paths the browser editor loads; check a running stack with `scripts/check-office-proxy.sh https://your.host`.

Upgrading an existing install: run `easyftp init` again (same flags, without `--force`) before `make up`. It creates only the secrets that are missing.

Back these up (they are part of `easyftp backup`) and keep the backup encrypted. Losing `audit_signing_key` means checkpoints can no longer be verified; losing the database passwords means you cannot connect to an existing database.

## Directory layout

Everything lives under `DIR` (default `/srv/easyftp`):

| Path | Contents |
|---|---|
| `.env` | Generated environment for Compose. No secrets. |
| `config/secrets/` | The secret files above. |
| `config/sftpgo/` | Rendered `sftpgo.json`, `bootstrap.json` and the SFTP host keys in `keys/`. Do not replace the host keys: clients pin them. |
| `config/tls/` | Self-signed certificate and key used for FTPS. |
| `data/` | User files: `projects/`, `trash/`, `versions/`, `quarantine/`, `previews/`, `branding/`, `homes/`, and upload staging in `staging/`. |
| `postgres/` | PostgreSQL data directory. Never copy it while running. |
| `audit-archive/` | Archived audit partitions and `anchors.jsonl`. |
| `backups/` | Default `easyftp backup` output. |
| `logs/sftpgo/` | SFTPGo logs. |

Caddy's state (ACME account, certificates, internal CA) is in the named Docker volumes `caddy_data` and `caddy_config`; ClamAV signatures are in `clamav_db`. These are not in `DIR` and are not backed up.

## Changing settings later

Transport and protocol settings (TLS mode, public URL, trusted proxies, SFTP port, FTP and FTPS enablement and ports, passive range and IP) are saved in the web UI under **Settings**. They take effect only when you apply them on the host, because they change `.env`, the SFTPGo config and published ports. The UI shows a "pending apply" notice until you do:

```sh
sudo ./bin/easyftp apply --dir /srv/easyftp
```

`apply` re-renders `.env` and `config/sftpgo/sftpgo.json`, prints a diff (secrets redacted), asks for confirmation (`--yes` skips it), recreates the affected containers, restarts SFTPGo if its config changed, and clears the pending notice. It exits with "nothing to apply" when nothing differs. Switching to `http` additionally needs `--allow-insecure-http`.

| You changed | Do this |
|---|---|
| TLS mode, public URL, ports, FTP, trusted proxies in Settings | `easyftp apply` |
| A variable in `.env` by hand (for example `EASYFTP_BIND_ADDR`, a port, `EASYFTP_UID`) | `make up DIR=...` (recreates changed containers). Changes that also affect the SFTPGo config (FTP passive range or IP) belong in Settings plus `easyftp apply` |
| Settings that do not touch transport (branding, users, SMTP, storage floor, retention) | Nothing: they apply immediately |
| Image upgrade | `make images` then `make up`, see [operations.md](operations.md#upgrading) |

Hand edits to `.env` for variables `apply` also manages can be overwritten the next time you run `apply`.

## Never re-run init --force on a live install

`--force` overwrites existing secrets, SFTP host keys, the FTPS certificate, the SFTPGo config and `.env` with freshly generated ones. On a running install this breaks things:

- The new database passwords no longer match the passwords stored inside the existing `postgres/` directory (they are set only on its first initialisation), so the stack cannot connect to its database. `init` prints a warning about this.
- A new `audit_signing_key` cannot verify checkpoints signed by the old one.
- New `session_key` and `csrf_key` sign out every user. New SFTP host keys make every SFTP client warn about a changed host key.

`--force` exists for a fresh, empty `DIR` that you are starting over (for example after a failed first attempt). To change a setting, use `easyftp apply` or edit `.env`. If you really have lost a file, restore it from a backup ([operations.md](operations.md#backup-and-restore)); for a lost SFTPGo API key use `easyftp admin sftpgo-reset`.

## Reverse proxy notes

Use `--tls-mode external` when a proxy you operate terminates TLS. EasyFTP's Caddy then serves plain HTTP on `EASYFTP_HTTP_PORT` and trusts `X-Forwarded-*` headers only from `EASYFTP_TRUSTED_PROXIES`.

- Set `--trusted-proxies` to the proxy's address or network. Otherwise lockout and the audit log record the proxy's address instead of the real client IP. List several proxies if you need to; `.env` holds them space-separated, which is what Caddy expects, and the app also accepts commas.
- Forward the original `Host` header, and send `X-Forwarded-For` and `X-Forwarded-Proto`.
- Do not buffer request or response bodies for `/uploads` and `/dav`, and do not cap their size. Allow long read and write timeouts there: uploads and WebDAV transfers can run for hours.
- Only `/api`, `/uploads`, `/dav` and the web app are reachable through Caddy. The internal health endpoints (`/healthz`, `/readyz`) and the SFTPGo hook listener are not routed.
- SFTP and FTPS are not proxied over HTTP. Forward those TCP ports to the EasyFTP host, or let clients connect to it directly.
- Set the public URL (`--public-url` or `--public-hostname`) to the address users see in the browser, with `https`.

## Ports

| Host port (default) | Container | Service | When |
|---|---|---|---|
| `EASYFTP_HTTP_PORT` (80) | web:80 | Web app, `/api`, `/uploads`, `/dav` | always |
| `EASYFTP_HTTPS_PORT` (443) | web:443 | Same, over TLS | `acme`, `selfsigned` |
| `EASYFTP_SFTP_PORT` (2222) | sftpgo:2022 | SFTP | always |
| `EASYFTP_FTP_PORT` (21) and `EASYFTP_FTP_PASSIVE_MIN`-`MAX` (50000-50049) | sftpgo | Explicit FTPS | FTP enabled |

All are bound to `EASYFTP_BIND_ADDR`. Never published: Postgres (5432), the app (8080) and hook listener (8081), SFTPGo's REST API (8080) and WebDAV listener (8090). WebDAV is reached only through Caddy at `/dav`.
