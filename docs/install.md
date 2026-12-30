# Install EasyFTP

This page is for the person setting up an EasyFTP server for the first time. It takes you from a clean Linux host to a running portal with a first administrator signed in. Once you are done, [admin-guide.md](admin-guide.md) covers the day-to-day setup (users, projects, branding).

Contents: [Requirements](#requirements) · [Ports](#ports) · [Quick start](#quick-start) · [First sign-in](#first-sign-in) · [TLS modes](#tls-modes) · [Optional: FTP and FTPS](#optional-ftp-and-ftps) · [Optional: antivirus](#optional-antivirus) · [Email](#email) · [Next steps](#next-steps)

## Requirements

- A Linux host (x86-64) with Docker Engine 24 or newer and the Docker Compose v2 plugin (`docker compose version`).
- `git`, `make` and root (or `sudo`) access. `easyftp init` sets file ownership, so run it as root.
- No Go or Node toolchain is needed. `make images` builds everything inside Docker, and `make init` copies the `easyftp` command out of the built image into `bin/easyftp`.

Sizing guidance (a starting point, not a hard limit):

| Resource | Guidance |
|---|---|
| CPU / RAM | 2 cores and 4 GB RAM for a small team. Add 1 to 3 GB of RAM if you enable ClamAV. |
| Disk for the program | About 5 GB for images and the database. |
| Disk for files | Your uploads, plus headroom: the data directory also holds trash, file versions, quarantine and upload staging. Put `DIR` (default `/srv/easyftp`) on a disk with room to grow. |
| Disk for backups | Backups go to `DIR/backups` by default and contain database dumps and secrets. Copy them off the host (see [operations.md](operations.md#backup-and-restore)). |

EasyFTP refuses new uploads when free space on the data disk falls below a floor (5% by default). See [Disk space](operations.md#disk-space).

## Ports

| Port | Purpose | When |
|---|---|---|
| 80 | Web portal (HTTP; redirects or serves, depending on mode) | always |
| 443 | Web portal over HTTPS | `acme`, `selfsigned` |
| 2222 | SFTP | always |
| 21 and 50000-50049 | Explicit FTPS control and passive data ports | only if FTP is enabled |

All ports can be changed with `easyftp init` flags and are bound to `--bind-addr` (default all interfaces). Database, application and SFTPGo admin ports are never published. The full table is in [configuration.md](configuration.md#ports).

## Quick start

```sh
git clone https://github.com/paulmataruso/EasyFTP.git
cd EasyFTP
make images
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode acme --public-hostname files.example.com --acme-email ops@example.com"
sudo make up DIR=/srv/easyftp
make ps DIR=/srv/easyftp
```

- `make images` builds the `easyftp:dev`, `easyftp-web:dev` and `easyftp-cadconvert:dev` (DWG and DGN previews) images. The last one compiles GNU LibreDWG and takes several minutes the first time.
- `make init` copies `bin/easyftp` out of the image and runs `easyftp init`. It writes `DIR/.env` (no secrets), generates every secret and SFTP host key under `DIR/config/`, and creates the data directories. Replace `INIT_ARGS` with the flags for your TLS mode, see [TLS modes](#tls-modes).
- `make up` starts the stack, choosing the Compose override files from `EASYFTP_TLS_MODE` and `EASYFTP_FTP_ENABLED` in `DIR/.env`.
- `make ps` lists the services. Wait until all are `healthy`. The first start runs database migrations in the one-shot `migrate` service, and the first ClamAV start downloads signatures (several minutes).

Check that the portal answers:

```sh
curl -k https://files.example.com/api/v1/meta
```

## First sign-in

A fresh install has no user accounts. The first administrator is created from the command line, inside the `app` container, and its password is never stored in `.env`. Run from the repository directory:

```sh
sudo make admin DIR=/srv/easyftp
```

This runs `easyftp admin bootstrap --username admin --generate` in the `app` container (`ADMIN=name` picks another username). For the other options, run the command yourself:

```sh
docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml \
  exec app easyftp admin bootstrap --username admin --generate
```

`--generate` prints a random password once. Copy it, sign in at your portal URL as `admin`, and the portal forces you to choose a new password at first login. Other options:

- `--password-stdin` reads the password from standard input instead (use `docker compose exec -T`).
- `--display-name` and `--email` set the profile fields.
- `--reset-password` resets the password of the existing admin. Without it the command refuses when an admin already exists, so it is also your recovery path for a lost admin password.

The password must be 12 to 128 characters, not a common password, and must not contain the username. The only exception is a new admin on an install with `EASYFTP_TLS_MODE=http` and `EASYFTP_ALLOW_INSECURE_HTTP=true` (a LAN test box): a weak password is then accepted with a warning and an audit event. Resets never accept weak passwords.

After signing in, continue with [admin-guide.md](admin-guide.md).

## TLS modes

`--tls-mode` decides how the portal is reached and who terminates TLS. Pick one at `init` time. You can change it later through the web Settings and `easyftp apply` ([configuration.md](configuration.md#changing-settings-later)).

| Mode | Use it when | Published web ports |
|---|---|---|
| `acme` (default) | The server has a public DNS name and ports 80 and 443 are reachable from the internet. Certificates come from Let's Encrypt automatically. | 80, 443 |
| `selfsigned` | The server is reached by IP or a private name (LAN). Caddy issues a certificate from its own CA; browsers warn until the CA is trusted. | 80 (redirect), 443 |
| `external` | A reverse proxy you already run terminates TLS and forwards to EasyFTP over HTTP. | 80 (or `--http-port`) |
| `http` | Trusted LAN or VPN only. Cleartext: passwords and files cross the network unencrypted. | 80 only |

### acme: public hostname

Point a DNS record for `files.example.com` at the server and open ports 80 and 443.

```sh
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode acme --public-hostname files.example.com --acme-email ops@example.com"
sudo make up DIR=/srv/easyftp
```

`--public-hostname` and `--acme-email` are required. HSTS is enabled.

### selfsigned: IP or LAN name

```sh
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode selfsigned --public-hostname 192.168.1.50"
sudo make up DIR=/srv/easyftp
```

Visitors see a certificate warning until they trust Caddy's internal CA. HSTS is enabled.

### external: behind your reverse proxy

EasyFTP listens on plain HTTP and trusts forwarded headers only from the addresses you list.

```sh
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode external --public-hostname files.example.com --http-port 8080 --trusted-proxies 10.0.0.5"
sudo make up DIR=/srv/easyftp
```

Your proxy must forward the original `Host` header, must not buffer or limit the body of `/uploads` and `/dav`, and should allow long timeouts there. Details in [configuration.md](configuration.md#reverse-proxy-notes). SFTP (and FTPS, if enabled) are not HTTP and are not proxied: clients connect to the EasyFTP host directly on their ports.

### http: trusted LAN only

```sh
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode http --allow-insecure-http --bind-addr 192.168.1.50 --http-port 80 --public-url http://192.168.1.50"
sudo make up DIR=/srv/easyftp
```

This publishes only `192.168.1.50:80` (web) and `192.168.1.50:2222` (SFTP). SFTP stays encrypted. Web credentials, cookies and files are cleartext, so use it only on a network you trust. There is no HSTS and no redirect. The portal logs a `security.insecure_transport` audit event at startup and daily.

Windows refuses to send a WebDAV password over plain HTTP, so mapped drives need a registry change on each PC: see [troubleshooting.md](troubleshooting.md#windows-network-drive).

## Optional: FTP and FTPS

SFTP is always on. Explicit FTPS is off by default. Enable it at init time:

```sh
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode acme --public-hostname files.example.com --acme-email ops@example.com --ftp-enabled"
```

This publishes port 21 plus the passive range 50000-50049. If the server sits behind NAT, set the passive IP in **Settings**, **Protocols and transport**, run `easyftp apply` ([configuration.md](configuration.md#changing-settings-later)), and forward the passive range. You can also enable FTPS later in the web Settings and run `easyftp apply`.

## Optional: antivirus

Add `--clamav` to `init` to start the ClamAV service (Compose profile `av`, capped at 3 GB of RAM, roughly 1 to 3 GB in use). Uploads are scanned, and infected files are quarantined. ClamAV downloads its signature database on first start, which takes a few minutes; `make ps` shows it healthy when ready.

```sh
sudo make init DIR=/srv/easyftp INIT_ARGS="--tls-mode acme --public-hostname files.example.com --acme-email ops@example.com --clamav"
```

To turn it on for an existing install, set `EASYFTP_CLAMAV_ENABLED=true` and `COMPOSE_PROFILES=av` in `DIR/.env`, then run `make up`. Signature updates are covered in [operations.md](operations.md#antivirus-updates).

## Email

Email notifications use an SMTP server you provide. It is configured in the web UI under **Settings**, **Email**, not on the command line. Sign in as the admin, open **Settings**, and enter the SMTP host, port, security mode, user, password and from address. See [admin-guide.md](admin-guide.md).

## Next steps

- [admin-guide.md](admin-guide.md): create users and projects, brand the portal, review the audit trail.
- [configuration.md](configuration.md): every `init` flag, the `.env` file, secrets and the directory layout.
- [operations.md](operations.md): upgrades, backups, monitoring and uninstalling. Schedule your first backup now.
- [security.md](security.md): what EasyFTP protects and how.
