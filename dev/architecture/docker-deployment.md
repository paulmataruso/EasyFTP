# Docker Deployment Architecture

Status: **Phase 1 proposal**. This document fixes topology, networks, ports, storage layout, configuration model and operational strategy. The real `compose.yaml`, image digests and `easyftp init` / `easyftp doctor` are built in Phase 3. Behaviour referenced as "spike Qn" is verified ([dev/research/sftpgo-spike/FINDINGS.md](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)); anything still marked *unverified* or *NOT TESTED* must be checked then.
Related: [overview](../architecture/overview.md) · [storage](../architecture/storage.md) · [database](../architecture/database.md) · [audit-system](../architecture/audit-system.md) · [sftpgo-assessment](../architecture/sftpgo-assessment.md) · [security](../architecture/security.md) · [backup-restore](backup-restore.md)

## 1. Topology

```mermaid
flowchart LR
  Internet((Internet / LAN clients))
  subgraph edge [network: edge]
    web["web (Caddy)"]
    sftpgo_e["sftpgo (published ports)"]
  end
  subgraph backend [network: backend]
    app["app :8080 public, :8081 hooks"]
    worker[worker]
    sftpgo_b[sftpgo]
    clamav["clamav :3310 (profile)"]
  end
  subgraph db [network: db, internal]
    pg[("postgres 18: easyftp + sftpgo")]
    migrate["migrate (one-shot)"]
  end
  Internet -- "80, 443" --> web
  Internet -- "2222->2022, 21, 990, 50000-50049" --> sftpgo_e
  web -- "/api, /uploads" --> app
  web -- "/dav" --> sftpgo_b
  sftpgo_b -- "hooks :8081 + secret" --> app
  app -- "REST :8080" --> sftpgo_b
  worker --> clamav
  app --> pg
  worker --> pg
  sftpgo_b --> pg
  migrate --> pg
  DATA[("/srv/easyftp/data")] -.bind /data.- app
  DATA -.bind /data.- worker
  DATA -.bind /data.- sftpgo_b
  CFG[("/srv/easyftp/config")] -.ro.- web
  CFG -.ro.- sftpgo_b
```

`web` and `sftpgo` sit on `edge` (and `sftpgo` also on `backend` and `db`); `app` and `worker` are never on `edge`. `db` is `internal: true` (no gateway, no outbound). `app`/`worker` need outbound SMTP and optional external anchoring, so they use a route that has egress (the `backend` network is not `internal`; restrict egress at the host firewall if desired).

Invariants:

- The hook listener `:8081` is never routed by Caddy and is not published. It is reachable only from `sftpgo` over `backend`, and additionally requires the shared-secret header.
- SFTPGo REST `:8080` and WebDAV `:8090` are not published. WebDAV is reachable only through Caddy at `/dav`.
- SFTPGo WebAdmin and WebClient are disabled; there is no UI to expose.
- Postgres is never published to the host. Admin access is `docker compose exec postgres psql`.

## 2. Services

Images are pinned by **tag and digest** in Phase 3 (`image: name:tag@sha256:...`), updated by a deliberate, reviewed change. Tags below are the intended lines.

| Service | Image | Role | Command | User | Networks | depends_on (`service_healthy` unless noted) | Restart |
|---|---|---|---|---|---|---|---|
| `postgres` | `postgres:18` (alpine or debian variant; pick one and pin) | Both databases | default; `shared_buffers`/`max_connections` tuned via config | `postgres` image UID (data dir owned accordingly) | db | none | unless-stopped |
| `migrate` | EasyFTP image | One-shot: schema migrations as owner role; creates/updates roles and grants | `easyftp migrate up` | `${UID}:${GID}` | db | postgres | `no` |
| `app` | EasyFTP image | API, tus uploads, downloads, hook listener | `easyftp serve` | `${UID}:${GID}` | backend, db | postgres; `migrate` (`service_completed_successfully`); sftpgo (soft: app starts, `/readyz` reports degraded) | unless-stopped |
| `worker` | EasyFTP image | Sealer, reconcilers, AV, thumbnails, purge, outbox | `easyftp worker` | `${UID}:${GID}` | backend, db | postgres; migrate (completed); app | unless-stopped |
| `sftpgo` | `ghcr.io/drakkan/sftpgo:v2.7.6` | SFTP, FTP/FTPS, WebDAV | `sftpgo serve` | `1000:1000` default = `${UID}:${GID}` | edge, backend, db | postgres; migrate (completed); app (hooks must be answerable) | unless-stopped |
| `web` | `caddy:2.11` (custom build only if a plugin is needed, e.g. DNS-01) | TLS, SPA, reverse proxy | `caddy run --config /etc/caddy/Caddyfile` | non-root, `NET_BIND_SERVICE` | edge, backend | app | unless-stopped |
| `clamav` | `clamav/clamav:1.5` (or `1.4` LTS: lower churn, same clamd protocol) | Optional scanner (profile `av`) | image default | image default | backend | none | unless-stopped |

Notes:

- **SFTPGo image variant.** Upstream publishes a Debian-based default and `-slim` / `-alpine` variants (*unverified for v2.7.6; check tags in Phase 3*). Choose **`-alpine`** or **`-slim`** if it contains no features we need (plugins, bundled git/rclone are unused); otherwise default. The decision is driven by: no shell tooling needed, smaller attack surface, musl compatibility (none expected for a static Go binary). Record the choice in the pinned tag.
- **UID/GID.** `app`, `worker` and `sftpgo` all run as the same `UID:GID` (default 1000:1000) with umask 027, because they share `/data` and rely on atomic renames, the pre-delete trash move and pre-upload version copies across their writes. `postgres`, `web` and `clamav` run as their own image users and never touch `/data`.
- **Filesystem hardening** (Phase 3 compose): `read_only: true` root FS with `tmpfs` for `/tmp`, `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]`; add back only `NET_BIND_SERVICE` where needed.
- **Resources.** ClamAV loads the signature database into memory: budget **about 1.5 to 3 GB RAM** (higher during signature reload, which briefly doubles use unless `ConcurrentDatabaseReload no`). Do not set a memory limit below 3 GB. App and worker: 256 to 512 MB each at small scale. SFTPGo: 256 MB. Postgres: 512 MB to 1 GB. Caddy: 64 MB. Set `mem_limit` on every container so a runaway scan cannot starve the audit sealer.
- **Compose profiles.** `av` enables ClamAV. When disabled, the worker's scan job records `av.skipped` in the audit trail and the admin UI shows scanning as off.

## 3. Ports and firewall

| Host port | Proto | Container target | Purpose | Default | Notes |
|---|---|---|---|---|---|
| 80 | tcp | web:80 | ACME HTTP-01, redirect to 443 | open | Closed if TLS mode is `files` or `external-proxy` and nobody needs redirect. In `http` mode this is the web port itself (or `EASYFTP_HTTP_PORT`, e.g. 8080) |
| 443 | tcp | web:443 | SPA, API, tus, WebDAV (`/dav`) | open | Also UDP 443 if HTTP/3 is enabled (off by default). Not published in `http` mode; in `selfsigned` mode the same port serves the internal-CA certificate |
| 2222 | tcp | sftpgo:2022 | SFTP | open, `EASYFTP_SFTP_PORT=2222` | Set to 22 only if host sshd has been moved |
| 21 | tcp | sftpgo:21 | FTP control, **explicit FTPS** (`tls_mode=1`, TLS required) | open if FTP enabled | Plain FTP off by default |
| 990 | tcp | sftpgo:990 | Implicit FTPS | off | Optional, legacy clients only |
| 50000-50049 | tcp | sftpgo same | FTP passive data | open if FTP enabled | Configurable; see below |
| everything else | | | Postgres 5432, hooks 8081, SFTPGo REST 8080, WebDAV 8090, clamd 3310 | **not published** | Internal only |

**Why a narrow passive range.** Docker publishes each port in a range as its own forwarding rule plus (by default) one `docker-proxy` process per port. A range of thousands of ports costs memory, start-up time and file descriptors. 50 ports (50000-50049) supports roughly 50 concurrent data connections, plenty for a company exchanging drawings (clients typically open 1 to 4). Raise the range only if `doctor` or the audit log shows passive exhaustion. To remove per-port proxy processes, set `"userland-proxy": false` in the host's `/etc/docker/daemon.json` (iptables handles forwarding instead; this changes hairpin/loopback behaviour for host-local clients, *unverified, test in Phase 3*). The range in `EASYFTP_FTP_PASSIVE_MIN/MAX` must match the published range exactly, because Docker will not remap passive ports.

**ufw example** (Docker bypasses ufw for published ports; use `DOCKER-USER` or bind published ports to a specific IP):

```sh
# Host-level rules for published ports (ufw)
ufw allow 80/tcp; ufw allow 443/tcp; ufw allow 2222/tcp; ufw allow 21/tcp; ufw allow 50000:50049/tcp
# Docker-published ports bypass ufw's INPUT rules. Restrict in DOCKER-USER, which sees
# post-DNAT (container-side) ports, so match the ORIGINAL destination port via conntrack:
iptables -I DOCKER-USER -i eth0 -m conntrack --ctstate NEW \
  -m conntrack ! --ctorigdstport 443 -p tcp -j DROP   # illustrative single-port form
```

*The DOCKER-USER rule is an illustrative sketch* (a real rule set needs one ACCEPT per published port before a final DROP): Phase 3 ships a tested rule set (using `--ctorigdstport`) as `easyftp firewall print`, rather than relying on ufw alone. Admins who prefer ufw must use `ufw-docker` style rules or publish only on a chosen interface address (`EASYFTP_BIND_ADDR`).

**NAT / port-forward notes.** Behind a router forward the same set: 80, 443, SFTP, 21, and the passive range, to the Docker host. FTP is the fragile one:

| Client location | Setting | Why |
|---|---|---|
| WAN | `force_passive_ip` = public IP or DNS-resolved IP (`EASYFTP_FTP_PASSIVE_IP`) | Server must advertise the address clients can reach, not the container's |
| LAN and WAN both | `passive_ip_overrides` with LAN CIDR to LAN IP (`EASYFTP_FTP_PASSIVE_IP_LAN`) | Avoids hairpin NAT for internal users |
| Public hostname only | Hostname is resolved at start; changes need a restart (*unverified whether SFTPGo re-resolves*) | Use a static IP where possible |

Many routers and firewalls inspect plain FTP; with explicit FTPS the control channel is encrypted, so ALG helpers cannot rewrite PASV replies. That is why the passive IP must be set explicitly.

## 4. Persistent storage

All state is in **bind mounts** (not named volumes): the paths are visible, backed up with ordinary tools, snapshot-able by the host filesystem, and ownership is explicit rather than hidden in `/var/lib/docker`.

| Host path | Mounted in | Owner | Mode | Backup class | Contents |
|---|---|---|---|---|---|
| `${DATA_ROOT}` = `/srv/easyftp/data` | app, worker, sftpgo at `/data` (rw) | `UID:GID` | 0750 | **critical** (see sub-paths) | See below |
| `.../projects/<uuid>/files/` | | | 0750 | critical | Live tree; SFTPGo virtual folder `mapped_path` |
| `.../trash/`, `.../versions/` | | | 0750 | critical | Recoverable deletions and prior versions |
| `.../quarantine/` | | | 0750 | critical | AV-flagged files held for review |
| `.../staging/tus/`, `.../staging/sftpgo-tmp/` | | | 0750 | derived (exclude) | In-flight uploads; purged when abandoned |
| `.../homes/empty/` | sftpgo (ro intent) | `UID:GID` | 0550 | derived | Empty SFTPGo home |
| `.../branding/` | app, worker, web (ro) | `UID:GID` | 0750 | critical | Logos, themes |
| `.../previews/` | app, worker | `UID:GID` | 0750 | derived (exclude) | Thumbnails, rendered previews; rebuildable |
| `/srv/easyftp/postgres` | postgres | postgres UID | 0700 | **critical via dump** (never copy live files) | PG data directory |
| `/srv/easyftp/config` | web (ro), sftpgo (ro subset), app/worker (ro) | root:`GID` | dir 0750, secrets 0440 | **critical** | `easyftp.yaml`, `secrets/`, `tls/`, `sftpgo/` generated config, SSH host keys |
| `/srv/easyftp/backups` | backup job (rw) | `UID:GID` | 0700 | n/a (output) | Dumps, local restic repo (optional) |
| `/srv/easyftp/logs/sftpgo` | sftpgo (rw), worker (ro) | `UID:GID` | 0750 | derived (not required) | JSON logs the worker ingests |
| `/srv/easyftp/audit-archive` | worker (rw) | `UID:GID` | 0750 | **critical** | Verified exports of archived audit partitions |

**One filesystem for `${DATA_ROOT}`.** Trash relies on `rename(2)` (the pre-delete hook moves the file into `trash/`), versions rely on a reflink clone or copy into `versions/` before SFTPGo overwrites a file, and uploads rely on atomic `rename(2)` from `staging/` into `projects/`. Moves and reflinks fail across mount points (`EXDEV`). Do not mount different disks or volumes on `projects/`, `trash/`, `staging/` or `versions/`, do not use an overlay or union over them, and do not place `${DATA_ROOT}` on a network filesystem whose rename and reflink semantics are unproven. If capacity must grow, grow the one filesystem (LVM, ZFS pool, btrfs device add); do not split it. Mounting `${DATA_ROOT}` as a single bind mount in all three containers is deliberate: separate mounts for subfolders would reintroduce the cross-device problem inside the container.

**`easyftp doctor`** (host preflight, also run at `serve` start for the container-visible subset) verifies:

| Check | Fails when |
|---|---|
| Same device | `projects/`, `trash/`, `versions/`, `staging/` report different `st_dev` |
| Move and rename probe | An atomic rename across those directories (`staging/` to `projects/`, `projects/` to `trash/`) fails |
| Reflink capability | Reported, not a failure: `reflink` (XFS/btrfs) or `full-copy` (ext4, warns that protocol overwrites are full copies bounded by `versioning.protocol_copy_max_bytes`) |
| SFTPGo upload mode and temp path | `upload_mode` is not `1`, or `temp_path` is not on the same device as `projects/` |
| SFTPGo service API access | The service admin API key is rejected (profile lacks `allow_api_key_auth`) |
| Ownership and mode | Any path not `UID:GID` or more permissive than the table above; secrets world-readable |
| Free space | Below the configured upload-refusal threshold or below 2x largest expected batch |
| Ports | A published port is already bound (e.g. host sshd on 22) |
| Passive range | Published range differs from the SFTPGo setting |
| Clock | NTP not synchronised (see section 11) |
| Docker | Engine and Compose below minimum; `userland-proxy` state reported |

**SFTPGo settings that affect deployment** (rendered by `easyftp`, verified in the spike):

| Setting | Value | Why |
|---|---|---|
| HTTP client timeout (hooks) | **>= 60 s** | `pre-upload` makes the version copy before answering; on ext4 a large copy can take a while ([spike Q8/Q9](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `http.retry_max` | `3` (explicit) | SFTPGo retries 5xx three times (+2, +6, +14 s; 4 deliveries) for pre-hooks, sync actions and post-connect; 4xx and external auth are never retried ([spike Q1/Q4/Q11](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)). Hook handlers are idempotent; deliberate denies answer 403, transient failures 503 |
| `temp_path` | `/data/staging/sftpgo-tmp` (same device) | Keeps `.sftpgo-upload.*` temp files out of listings; honoured for virtual-folder overwrites: **NOT TESTED** (Phase 3) |
| Log level | `info` | Failed logins are logged only at debug level; EasyFTP's external auth is the record of credential attempts ([spike Q12](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| `external_auth_cache_time` | `300` | Without it the hook (an argon2id verify) runs on every WebDAV request ([spike Q1](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) |
| Hook auth header (`http.headers`) | shared secret | SFTPGo sends no auth header by default: **NOT TESTED** (Phase 3); network isolation remains the primary control |

## 5. Configuration

**Single source of truth.** Admins edit EasyFTP settings (`config/easyftp.yaml` for host-level values; the web UI for runtime values stored in the `easyftp` DB). The `easyftp` binary **renders the SFTPGo configuration** (as `SFTPGO_*` environment overrides and a generated `sftpgo.json`) from those settings. Nobody edits an SFTPGo config by hand; the generated files carry a "do not edit" header and are overwritten. A drift detector in the worker flags SFTPGo state changed outside EasyFTP.

Runtime change flow: an admin changes a protocol setting in the UI (e.g. enable FTP, change passive range, toggle implicit FTPS) → validated by the app → stored and audited → config re-rendered into `config/sftpgo/` → `app` asks the supervisor (compose helper / Docker API socket proxy limited to restarting `sftpgo`, *design open: see below*) to **restart `sftpgo`** in a controlled way: new logins blocked, in-flight transfers allowed to finish up to a timeout, then restart. The restart, its reason, the actor and the outcome are audit events. Changes that alter published ports cannot be applied from inside a container; the UI marks them "pending host action" and `easyftp apply` on the host recreates containers.

*Open question:* giving `app` any ability to restart containers means mounting a Docker socket, which is root-equivalent. Preferred design: a tiny host-side systemd path unit that watches a flag file in `config/` and runs `easyftp apply`; no socket in any container.

### Environment variables

Read from `/srv/easyftp/.env` (written by `easyftp init`, no secrets in it).

| Variable | Default | Purpose |
|---|---|---|
| `EASYFTP_PUBLIC_HOSTNAME` | required for `acme` | Public DNS name (TLS, cookies `__Host-`, links, ACME); a bare IP is allowed in `selfsigned` and `http` modes |
| `EASYFTP_PUBLIC_URL` | derived from hostname | Canonical base URL for share links, emails, WebDAV URLs and connection instructions (e.g. `http://192.168.1.50:8080`); must match how users reach the site |
| `EASYFTP_DATA_ROOT` | `/srv/easyftp/data` | Host path mounted at `/data` |
| `EASYFTP_CONFIG_DIR`, `_POSTGRES_DIR`, `_BACKUP_DIR`, `_LOG_DIR` | under `/srv/easyftp` | Host paths |
| `EASYFTP_UID`, `EASYFTP_GID` | 1000, 1000 | Runtime identity of app, worker, sftpgo |
| `EASYFTP_HTTP_PORT` / `_HTTPS_PORT` | 80 / 443 | Published web ports |
| `EASYFTP_SFTP_PORT` | 2222 | Host port to container 2022 |
| `EASYFTP_FTP_ENABLED`, `_FTP_PORT`, `_FTPS_IMPLICIT_PORT` | off, 21, off | FTP control and implicit FTPS (990) |
| `EASYFTP_FTP_PASSIVE_MIN` / `_MAX` | 50000 / 50049 | Passive range, published and set in SFTPGo |
| `EASYFTP_FTP_PASSIVE_IP`, `_PASSIVE_IP_LAN` | empty | `force_passive_ip` and `passive_ip_overrides` |
| `EASYFTP_BIND_ADDR` | `0.0.0.0` | Interface for published ports |
| `EASYFTP_TLS_MODE` | `acme` | `acme`, `selfsigned`, `http`, `external` (D6); `files` remains as a variant of `acme` for operator-supplied certificates (section 6) |
| `EASYFTP_ALLOW_INSECURE_HTTP` | `false` | Must be `true` with `EASYFTP_TLS_MODE=http`, otherwise startup refuses |
| `EASYFTP_ACME_EMAIL`, `_ACME_CA` | empty | ACME account, optional staging CA |
| `EASYFTP_TRUSTED_PROXIES` | empty | CIDRs allowed to set `X-Forwarded-*` |
| `EASYFTP_SMTP_HOST`, `_PORT`, `_USER`, `_FROM`, `_TLS` | empty | Email outbox (password is a secret) |
| `EASYFTP_MAX_UPLOAD_BYTES`, `_TUS_CHUNK_BYTES`, `_MIN_FREE_BYTES` | per-file cap unset, 64 MiB, 5% | Upload policy |
| `EASYFTP_DB_HOST`, `_PORT`, `_NAME`, `_SFTPGO_DB_NAME`, `_SSLMODE` | `postgres`, 5432, `easyftp`, `sftpgo`, `disable` (private network) or `verify-full` | Connection settings; roles are fixed (see database.md) |
| `EASYFTP_CLAMAV_ENABLED`, `_CLAMAV_ADDR` | off, `clamav:3310` | AV integration |
| `SFTPGO_*` | generated | Overrides rendered by `easyftp`; **not** edited by hand (e.g. `SFTPGO_FTPD__BINDINGS__0__FORCE_PASSIVE_IP`, `SFTPGO_COMMON__ACTIONS__...`; exact keys verified in Phase 3) |

### Secrets

Generated by `easyftp init` into `config/secrets/` (0440, group `GID`), mounted read-only, consumed through `*_FILE` variables. Never in images, `.env`, `docker inspect` output or logs.

| File | Used by | Notes |
|---|---|---|
| `db_owner_password` | migrate only | Not mounted elsewhere |
| `db_app_password`, `db_worker_password`, `db_readonly_password` | app, worker, reporting | Per role |
| `db_sftpgo_password` | sftpgo | Different role, different DB |
| `sftpgo_api_key` | app, worker | Service admin (`easyftp-svc`) API key for REST, format `<id>.<secret>`. Generated by `easyftp init`; SFTPGo gets only its bcrypt hash, through `config/sftpgo/bootstrap.json` (loaded at start). Never an env var; no default admin or bootstrap password exists. Lost or invalid: `easyftp admin sftpgo-reset` on the host. See [file transfer §3](../architecture/file-transfer.md) |
| `hook_shared_secret` | app, sftpgo | Header on every hook call to `:8081` |
| `session_key`, `csrf_key` | app | Cookie/CSRF HMAC; rotation invalidates sessions |
| `audit_signing_key` (Ed25519) | worker | Signs checkpoints. Public key published/exported; back up offline |
| `smtp_password` | worker | |

Rotation: `easyftp secrets rotate <name>` rewrites the file and the dependent config, then restarts affected services; each rotation is audited by name, never by value. Backups of `config/secrets` are encrypted (section 9).

## 6. TLS

Decision D6: the production default is a public hostname with 80/443 open and automatic ACME via Caddy, but EasyFTP also runs on a bare IP address with no TLS. The mode is set by `EASYFTP_TLS_MODE` and can be changed later by editing `.env` and re-running `easyftp apply`; existing data is unaffected.

| Mode | Requirements | Ports | Certificate source | Who should use it |
|---|---|---|---|---|
| `acme` (default) | Public DNS name, 80/443 reachable from the internet | 80, 443 | Caddy ACME (Let's Encrypt) | Internet-facing production |
| `selfsigned` | IP or hostname | 443 (80 optional, redirect) | Caddy `tls internal`; users must accept or trust the certificate | Recommended middle ground for IP deployments |
| `http` | IP or hostname; `EASYFTP_ALLOW_INSECURE_HTTP=true` | web port 80 or e.g. 8080 (`EASYFTP_HTTP_PORT`) | none (plain HTTP) | Trusted LAN or VPN only |
| `external` | Existing TLS-terminating proxy | internal HTTP port | the proxy's | Sites that already run a proxy (see below) |

**`http` mode.** Web and WebDAV credentials (Basic auth), session cookies and file contents cross the network in cleartext. Use it only on a trusted LAN or VPN, and keep the published web port off any untrusted interface (`EASYFTP_BIND_ADDR`, firewall rules as in section 3). Set `EASYFTP_PUBLIC_URL` to the exact URL including the port. SFTP is unaffected (SSH encryption) and is the recommended protocol; see [security 4.14](../architecture/security.md#414-transport-security) for the controls (HSTS off, `ef_session` cookie, banner, audit). `easyftp doctor` warns while `http` mode is active, flags `selfsigned` certificates nearing expiry, and fails if `http` is set without `EASYFTP_ALLOW_INSECURE_HTTP=true`.

**FTPS certificate per mode.** `acme`: the exported ACME certificate (below). `files`: the operator's files. `selfsigned`, `http` and IP deployments: `easyftp init` generates a self-signed certificate in `config/tls/` for SFTPGo, and FTPS clients will prompt to accept it. Plain FTP stays off by default (D4).

Operator-supplied certificates and the proxy variant:

| Mode | Use when | How |
|---|---|---|
| `acme` (default) | Public DNS name, 80/443 reachable from the internet | Caddy obtains and renews via HTTP-01 or TLS-ALPN-01; DNS-01 needs a custom Caddy build |
| `files` | Corporate CA or purchased cert, or air-gapped | Admin places `fullchain.pem` + `privkey.pem` in `config/tls/`; `easyftp tls reload` |
| `external` | Existing reverse proxy or load balancer terminates TLS | Caddy serves plain HTTP on an internal port; see below |

**FTPS and SFTP.** SFTPGo needs the certificate too (explicit/implicit FTPS). Caddy's ACME storage is not a stable interface, so the design exports it: a small post-renewal step (Caddy event handler or a worker job that watches the cert) copies the issued cert and key for `EASYFTP_PUBLIC_HOSTNAME` into `config/tls/live/` (0440, group `GID`), which `sftpgo` mounts **read-only**; then it triggers an SFTPGo certificate reload (SFTPGo supports periodic cert reload; *unverified: exact mechanism, else controlled restart*). In `files` mode both services read the same files. Plain FTP stays off by default and FTPS `tls_mode=1` is required when FTP is on. **SFTP host keys** are generated once and persisted in `config/sftpgo/keys/`; losing them makes every client see a host-key-changed warning. Back them up with config.

**Behind an external reverse proxy:**

- Set `EASYFTP_TRUSTED_PROXIES` to the proxy CIDRs. The app and Caddy honour `X-Forwarded-For` / `-Proto` / `-Host` **only** from those sources; otherwise they are discarded. Audit IP and rate limiting use the resulting client IP, so a wrong value either blinds the audit or lets clients spoof it.
- WebDAV `COPY` and `MOVE` carry a `Destination` header holding an absolute URL. The proxy **must pass the original `Host`** (and not rewrite the path under `/dav`), or SFTPGo rejects or misroutes the operation.
- The proxy must not buffer request bodies or impose body limits or short timeouts on `/uploads`, `/dav`, and download paths (section 8).
- SFTP, FTP and FTPS are raw TCP, not HTTP: they bypass the HTTP proxy and need direct port forwards (or a TCP/stream proxy that preserves client IP via PROXY protocol, *not supported in v1*; client IPs would otherwise appear as the proxy's).

## 7. Health checks and startup order

| Service | Check | Meaning |
|---|---|---|
| `postgres` | `pg_isready -U postgres -d easyftp` | Accepting connections |
| `migrate` | exit 0 | Schema at expected version |
| `app` | `GET /healthz` (liveness: process up) | Restart trigger |
| `app` | `GET /readyz` (readiness) | DB reachable, SFTPGo API reachable, **audit sealer lag below threshold**, `/data` writable. Used by Caddy upstream checks and compose `healthcheck` |
| `worker` | `easyftp worker --healthcheck` (heartbeat row in DB newer than N seconds) | Job loop alive |
| `sftpgo` | `GET /healthz` on its REST port (internal) | Serving |
| `clamav` | `clamdscan --ping` or TCP `PING` -> `PONG` | Signature DB loaded (start period 2 to 5 minutes) |
| `web` | `caddy validate` / admin endpoint `GET /config/` on localhost | Config loaded |

Start order: `postgres` → `migrate` (completes) → `app` and `sftpgo` (`sftpgo` needs `app` to answer its hooks; with the audit store down the `upload` hook fails closed after its retries, and the kill switch below closes connections; other post-hooks cannot block a change that has already happened, see [spike Q4](https://github.com/paulmataruso/EasyFTP/blob/v1.0.0/dev/research/sftpgo-spike/FINDINGS.md)) → `worker` → `web`. Compose `depends_on: condition: service_healthy` (or `service_completed_successfully` for `migrate`) enforces this. **Migrations run only in the `migrate` service**, never at `app` or `worker` start, so two replicas cannot race and runtime roles never hold DDL rights. `app` refuses to start if the schema version is not the one it was built for. A failing `/readyz` on the audit dimension also triggers the audit kill switch: SFTPGo connections are closed and hooks deny until the store recovers.

## 8. Reverse proxy and upload limits (Caddy)

| Path | Upstream | Settings |
|---|---|---|
| `/uploads/*` (tus) | app:8080 | No request body limit; `flush_interval -1` and no buffering (`request_buffers`/`response_buffers` off); tus chunk size default **64 MiB** so each PATCH is bounded and resumable; read/write timeouts generous (30 min per request) |
| `/api/*` | app:8080 | Normal body limit (e.g. 10 MiB), standard timeouts |
| download endpoints | app:8080 | Streaming, no buffering, long write timeout, honour `Range` |
| `/dav/*` | sftpgo:8090 | Preserve `Host`; pass `Destination`; no buffering; long timeouts; all WebDAV methods (PROPFIND, COPY, MOVE, LOCK...) allowed |
| `/` and assets | static SPA | `Cache-Control` immutable for hashed assets; strict CSP and security headers set here and in app |
| hooks `:8081` | not routed | Never reachable through Caddy |

Do not put a CDN or WAF with body-size limits in front of `/uploads`. Per-file limits belong in the app (`EASYFTP_MAX_UPLOAD_BYTES`), where they are audited, not in the proxy.

**Windows WebDAV caveat.** The Windows WebClient service (Explorer "Map network drive", Office) defaults to a **50,000,000 byte (about 50 MB)** limit on file transfers, adjustable via registry `FileSizeLimitInBytes` under `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`, with a ceiling around 4 GB (*per Microsoft documentation, unverified here*). It also sends basic auth only over HTTPS by default. Recommendation to clients: use the web UI (tus, resumable) or SFTP for large CAD or photo sets; treat WebDAV as a convenience for small files. State this in the end-user help.

## 9. Backup and restore (design level)

Full procedures: `backup-restore.md` (later). This section fixes the strategy.

**What to back up**

| Item | Method | Class |
|---|---|---|
| `easyftp` DB | `pg_dump -Fc` (custom format) | critical |
| `sftpgo` DB | `pg_dump -Fc`, optional (derived; can be regenerated) | derived |
| `${DATA_ROOT}` minus `staging/`, `previews/` | filesystem snapshot or restic/borg | critical |
| `config/` (secrets, TLS, SFTP host keys, `easyftp.yaml`) | encrypted copy | critical |
| `audit-archive/` | with data | critical |
| SFTPGo logs | not required (worker has ingested them into audit) | skip |

Two databases are dumped separately, each in custom format, so either can be restored alone. The `easyftp` dump is the only authoritative DB backup.

**Consistency approaches**

| Approach | Procedure | Restore outcome |
|---|---|---|
| **Preferred: quiesce + snapshot** | `easyftp maintenance on`: the app rejects new mutations (web, API, and via hooks for SFTP/FTP/WebDAV), waits for in-flight transfers up to a timeout, then (1) creates a ZFS/btrfs/LVM snapshot of `${DATA_ROOT}`, (2) runs `pg_dump` in the same window, (3) `maintenance off`. Window is seconds to a few minutes. Back up from the snapshot at leisure. | Dump and files are mutually consistent |
| **Fallback: no snapshot** | `pg_dump`, then restic/borg of files while live | DB and files can diverge; restore must run **index reconciliation** (file index vs disk) and **audit verify** |
| **Larger installs: PITR** | WAL archiving with pgBackRest for `easyftp`; still needs file consistency via snapshots | Restore to a chosen time; combine with snapshot at nearest point |

**After any restore:** run `easyftp reconcile --full` (index vs filesystem; discrepancies become audit events) and `easyftp audit verify` (hash chain and checkpoint signatures; a restore to an older point yields a truncated chain that must be explained by the restore record, which is itself audited). Keep the checkpoint public key and recent checkpoints off-host so a restored-from-tampered-backup chain is detectable.

**Off-host and encryption.** Use restic (or borg) with client-side encryption to an off-host repository (S3-compatible, SFTP, another site); keep the repository password separate from the host. At least one copy outside the host's failure and compromise domain; consider append-only credentials for the backup writer. Secrets are backed up only inside the encrypted repository.

**Drills and limits.** Restore drill at least quarterly into a scratch environment, with the result recorded. Known limits: files changed between the dump and the file backup in the fallback mode; trash and versions are covered only to the extent of retention (purged items are gone); the sftpgo DB is not restored from backup but regenerated; losing `audit_signing_key` is unrecoverable for future checkpoint continuity.

## 10. Upgrade procedure (outline)

1. Read release notes; check `easyftp upgrade --check` (schema delta, config changes, SFTPGo/Postgres minor bumps).
2. **Back up** (section 9, snapshot mode) and confirm the backup restores.
3. Update pinned tags and digests in compose (reviewed change); `docker compose pull`.
4. `easyftp maintenance on`; `docker compose up -d` (recreates in dependency order; `migrate` runs first).
5. Wait for health (`docker compose ps`, `/readyz`), run `easyftp doctor`, then `maintenance off`.
6. Verify: login, upload, download, one SFTP session, WebDAV listing, `audit verify`.

Rollback: image rollback is possible only if the migration was additive-compatible; **migrations are forward-only** (no down migrations in production). If the release applied a migration, rollback means restoring the pre-upgrade backup (DB + snapshot) and the previous pinned images, losing writes made after the backup. Hence step 2 is mandatory. Major Postgres upgrades (18 to a later major) are a separate procedure: dump/restore or `pg_upgrade` into a new data dir, never an in-place image swap.

## 11. Host requirements

| Item | Requirement |
|---|---|
| OS / arch | Linux x86_64 or arm64 (images multi-arch; *verify per image at pin time*) |
| Docker | Engine 24+ with Compose v2 plugin |
| Time | NTP synchronised (chrony or systemd-timesyncd). Audit timestamps and checkpoint signatures depend on it; `doctor` warns on drift |
| Filesystem | **XFS with reflink (default in current `mkfs.xfs`) or btrfs strongly recommended** for `${DATA_ROOT}`: protocol overwrites are versioned by an instant reflink clone. ext4 works, but each protocol overwrite makes a full copy (bounded by `versioning.protocol_copy_max_bytes`, default 5 GiB; above it the overwrite is denied by default), so large-file overwrites are slow and use real space. `easyftp doctor` reports which applies. ZFS or btrfs also suit snapshots (quiesce + snapshot backup). Not NFS/SMB for `${DATA_ROOT}` unless rename and reflink semantics are proven |
| Network | Public DNS name; ports per section 3; outbound 443 (ACME, updates), SMTP |

**Sizing** (starting points, *unverified; calibrate in Phase 3 testing*)

| Profile | Users | CPU | RAM | Disk |
|---|---|---|---|---|
| Small | up to ~50 users, light concurrency | 2 vCPU | 4 GB (6 GB with ClamAV) | OS 20 GB + data sized for projects x 1.5 (versions, trash) + 20% free; SSD for Postgres |
| Medium | 50 to a few hundred users, many large CAD/photo transfers | 4 to 8 vCPU | 8 to 16 GB | Data on dedicated array or ZFS pool; separate spindle or SSD for Postgres; 25% free; off-host backup capacity at least 2x data |

Data growth is dominated by `projects/`, plus `versions/` and `trash/` under their retention policy; the disk-free threshold refuses new uploads before the disk fills, so the audit store and Postgres keep working.
