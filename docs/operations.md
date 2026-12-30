# Operations

This page is for the person who keeps an EasyFTP server running: upgrading, backing up and restoring, monitoring, verifying the audit log, managing disk space and removing the install. Install first with [install.md](install.md); settings and file locations are in [configuration.md](configuration.md).

Contents: [Upgrading](#upgrading) · [Backup and restore](#backup-and-restore) · [The easyftp command](#the-easyftp-command) · [Health and monitoring](#health-and-monitoring) · [Audit log verification](#audit-log-verification) · [Disk space](#disk-space) · [Antivirus updates](#antivirus-updates) · [The Windows app installer](#the-windows-app-installer) · [Uninstalling](#uninstalling)

Commands that start with `make` run from the repository directory. Pass `DIR=` if your install is not in `/srv/easyftp`. Commands that talk to Docker need root or membership of the `docker` group.

## Upgrading

Take a backup first (see below). Then:

```sh
git pull
make images
sudo make up DIR=/srv/easyftp
make ps DIR=/srv/easyftp
```

`make images` rebuilds the `easyftp:dev`, `easyftp-web:dev` and `easyftp-cadconvert:dev` images; `make up` recreates the containers that changed. Database migrations run automatically: the one-shot `migrate` service runs before `app` starts, and `app` and `worker` wait for it. You do not run `easyftp migrate` yourself.

The host `bin/easyftp` command is copied out of the image by `make init` and `make cli`. After an upgrade run `make cli` so the host command matches the server (`./bin/easyftp version` shows the version and commit). `backup` and `restore` refuse a backup whose schema is newer than the binary, so keep them in step.

Run `easyftp apply` only when a release changes how transport settings are rendered (`.env`, the SFTPGo config, published ports), or when the web Settings show a pending-apply notice. A routine upgrade does not need it.

## Backup and restore

`easyftp backup` and `easyftp restore` run on the Docker host as root (or a user who can run `docker` and read `DIR`). They drive `docker compose`; no Docker socket is mounted into any container. Common flags are `--dir` (default `/srv/easyftp`), `--deploy-dir` (the directory holding `docker-compose.yml`, default `deploy`, so run from the repository directory) and `-p/--project` (Compose project name).

### Backup

The stack must be running.

```sh
sudo ./bin/easyftp backup --dir /srv/easyftp --keep 7
```

This writes `DIR/backups/easyftp-backup-<UTC time>/` (change with `--out`), built as a `.partial` directory and renamed when complete. Contents:

| File | Content |
|---|---|
| `easyftp.dump`, `sftpgo.dump` | `pg_dump` custom-format dumps of the application and SFTPGo databases |
| `config.tar` | everything in `config/`: secrets, audit signing key, SFTP host keys, TLS, rendered SFTPGo config |
| `dotenv` | the host `.env` |
| `audit-archive.tar` | archived audit partitions and `anchors.jsonl` |
| `data.tar` or `data/` | only when data is included, see below |
| `manifest.json` | easyftp and Postgres versions, schema version, audit chain head, TLS mode, time, sha256 of every part |

The backup contains secrets. Store it encrypted and keep the key apart from the host.

Data handling flags:

| Flag | Effect |
|---|---|
| `--no-data` | Skip the data directory. This is the default; the manifest records a warning. |
| `--include-data` | Also tar the data directory (upload staging and previews are excluded as derived). |
| `--data-mode none\|tar\|rsync` | `rsync` makes a hardlink snapshot against the previous backup, so unchanged files cost no space. |
| `--keep N` | Keep the newest N backups and prune older ones (default 7, `0` keeps all). |

For large data sets, prefer a filesystem snapshot (ZFS, btrfs, LVM) of `DIR/data` and use `--no-data`. Files written while a backup runs are not consistent with the database dump.

Not included: logs, the Caddy volumes (certificates are re-issued, the self-signed CA is regenerated), `postgres/` itself, ClamAV signatures and container images.

Copy `backups/` off the host after every run. Also copy `DIR/audit-archive/anchors.jsonl` separately and more often, to storage the server cannot rewrite (another machine, append-only or object-lock storage): the anchors are what let `audit verify` detect a rewritten history. See [security.md](security.md).

Schedule it with cron, for example daily at 02:30:

```sh
30 2 * * * cd /opt/EasyFTP && ./bin/easyftp backup --dir /srv/easyftp --keep 14 >> /var/log/easyftp-backup.log 2>&1
```

### Restore

```sh
sudo ./bin/easyftp restore --from /srv/easyftp/backups/easyftp-backup-<UTC time> --dir /srv/easyftp
```

Before touching anything, restore checks every part's sha256 against the manifest, checks that the backup's schema is not newer than the binary, checks that the backup's paths match `--dir`, and asks for confirmation (`--yes` skips it). Then it stops the stack, renames the existing `config/`, `audit-archive/`, `.env` and (if the backup has data) `data/` to `<name>.pre-restore-<UTC time>` (never deleted; remove them yourself once satisfied), extracts the backup, drops and reloads both databases, runs migrations, starts the stack and waits for it to be healthy, runs `audit verify`, and checks that the restored chain head equals or extends the backup's. A successful run ends with `RESTORE OK`.

A backup made without data restores the database but not files; the report says so. After restoring to an older point, `audit verify` against independent anchors will flag the gap: that gap is the restore.

Rehearse a restore on a spare host at least quarterly: restore, sign in, open a few files, run `audit verify`, and note the date.

## The easyftp command

`./bin/easyftp` is the host command. Some subcommands run inside the containers (marked below). Use `easyftp <command> --help` for full flags.

| Command | Purpose | Key flags |
|---|---|---|
| `init` | Create directories, secrets, keys, certificate, SFTPGo config and `.env`. | See [configuration.md](configuration.md#easyftp-init-flags). |
| `apply` | Apply pending transport and protocol settings: re-render `.env` and the SFTPGo config, show a diff, recreate affected services. | `--dir`, `--yes`, `--allow-insecure-http`, `--deploy-dir`, `-p` |
| `backup` | Back up databases, config, secrets, audit archives and optionally data. | `--dir`, `--out`, `--keep`, `--include-data`, `--no-data`, `--data-mode` |
| `restore` | Restore a backup, then verify the audit chain. | `--from`, `--dir`, `--yes` |
| `doctor` | Check storage, secrets and TLS configuration. | `--dir` (host layout; without it container paths are checked) |
| `audit verify` | Verify content hashes, hash chain, signed and anchored checkpoints and archives. Exit 1 on failure. | `--json`, `--deep`, `--from`, `--to`, `--bundle FILE`, `--pubkey PEM`, `--no-archives`, `--record` |
| `audit export` | Export a verifiable bundle of a chain segment (JSONL) and verify it. | `--from`, `--to`, `--out FILE` |
| `audit checkpoint now` | Seal pending events, sign a checkpoint, send it to the anchor sinks. | none |
| `audit key show` | Print the checkpoint public key and fingerprint. | none |
| `admin bootstrap` | Create the first portal admin, or reset its password. Run in the `app` container. For the first admin, `sudo make admin DIR=/srv/easyftp` does this for you. | `--username`, `--generate`, `--password-stdin`, `--reset-password`, `--display-name`, `--email` |
| `admin sftpgo-reset` | Recover a lost or invalid SFTPGo API key: stops SFTPGo, removes every SFTPGo admin and API key, writes a new key, restarts `app` and `worker`, records an audit event. Users, folders and quotas are untouched. Run on the host. | `--dir`, `--yes`, `--deploy-dir`, `-p` |
| `sftpgo bootstrap` | Check that SFTPGo accepts the service API key. Changes nothing. Run in the `app` container. | none |
| `migrate up\|down\|status\|version` | Manage the database schema as the owner role. Normally only the `migrate` service uses it. | `--wait`, `down --all` |
| `serve` | Run the API server (:8080) and hook listener (:8081). Container entrypoint. | none |
| `worker` | Run the background worker (heartbeat, audit sealer, checkpoints, verification, archival). Container entrypoint. | `--healthcheck` |
| `version` | Print version and commit. | none |
| `completion` | Generate a shell completion script. | none |

Audit and admin commands that need database access or secrets run inside a container, from the repository directory:

```sh
docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml exec worker easyftp audit verify
```

## Health and monitoring

- `make ps DIR=/srv/easyftp` shows every service and its health. Startup order is `postgres`, then `migrate` (exits 0), then `app`, then `sftpgo` and `worker`, then `web`.
- `make logs DIR=/srv/easyftp` follows the last 200 lines of every service. For one service: `docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml logs -f app`. SFTPGo also writes files to `DIR/logs/sftpgo/`.
- `GET /api/v1/meta` is reachable through the web port and confirms the portal answers.
- `/healthz` (process is up) and `/readyz` (database, SFTPGo and other dependencies are reachable; returns 503 with per-check detail when not) are served by the app on port 8080 and are not routed by Caddy. Check them from the host:

```sh
docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml exec web wget -qO- http://app:8080/readyz
```

- `./bin/easyftp doctor --dir /srv/easyftp` checks the host layout, secrets permissions and TLS configuration and reports free space against the upload refusal threshold.
- The admin dashboard shows service status, the audit trail, storage and active sessions at a glance.

![Admin dashboard](screenshots/admin-dashboard.png)

Things to watch: any service not `healthy`, free disk space, failed audit verification (below), and the age of your last off-host backup. If something is wrong, see [troubleshooting.md](troubleshooting.md).

## Audit log verification

The audit log is a hash chain with signed checkpoints, so any edit, deletion or reordering of sealed events is detectable. The worker verifies it in the background and records each run. If the latest run finds a mismatch, every active portal administrator gets an in-app notification and an email (once per run, within 24 hours). To verify on demand:

```sh
docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml exec worker easyftp audit verify
```

It exits 0 when everything checks out and 1 on any failure, naming the first bad sequence number. Add `--json` for a machine-readable report and `--deep` to also re-verify every archive bundle offline. To hand a segment to an auditor, export it and let them verify it offline with the public key (`audit key show`):

```sh
docker compose ... exec worker easyftp audit export --from 1 --to 5000 --out /srv/easyftp/backups/audit-1-5000.jsonl
easyftp audit verify --bundle audit-1-5000.jsonl --pubkey audit-public.pem
```

If verification fails:

1. Do not delete or "fix" rows. Keep the output (`--json`) and the current state as evidence.
2. Note the first bad sequence number and the failure kind. A mismatch right after a restore to an older backup is expected (the chain is shorter than the off-host anchors); see the restore note above.
3. Compare with your independent copies: the off-host `anchors.jsonl` and the most recent backup's `manifest.json` (it records the chain head). A chain that disagrees with copies stored off the host means the on-host data changed.
4. Check who had root or database access, and review `docker compose logs worker` around the time the problem begins.
5. If the data is damaged, restore from the last backup whose `audit verify` passes ([restore](#restore)).

Never run `easyftp init --force` to "reset" the audit key; it replaces the signing key and makes old checkpoints unverifiable.

## Disk space

Uploads are refused when free space on the data filesystem would fall below a floor. The floor is the larger of a percentage of the filesystem (default 5%) and an optional absolute byte amount. Both are admin Settings under storage (`disk_free_floor_percent`, `disk_free_floor_bytes`) and apply within seconds. The check applies to web uploads, SFTP, FTPS and WebDAV, and an upload is also refused if it alone would take free space below the floor. The web uploader reports `insufficient_storage` (HTTP 507), and the admin dashboard raises a low-disk item. `easyftp doctor` reports "below the upload-refusal threshold" and also honours `EASYFTP_MIN_FREE_BYTES` from `.env`.

To recover space: empty the trash and purge old file versions from the admin area, delete unneeded projects, or grow the volume. The `trash/`, `versions/` and `quarantine/` directories under `DIR/data` count against the same disk.

## Antivirus updates

With ClamAV enabled (`--clamav`), the `clamav` container keeps its signature database in the `clamav_db` volume, and the official ClamAV image refreshes signatures itself while it runs. `make ps` shows the service healthy only once signatures are loaded; the first start takes several minutes. To update the ClamAV program, change the pinned image in `deploy/docker-compose.yml` (tag and digest) in a reviewed change, then `make up`. Restarting the stack does not discard signatures.

## The Windows app installer

The EasyFTP for Windows installer (`EasyFTP-Setup-<version>-x64.exe`) and its `desktop.json` ship inside the web image and are served from `/downloads`, so users can download it from the portal. See [windows-app.md](windows-app.md) for what the app does.

The repository build already includes the current installer in `desktop/dist/`. To rebuild it:

```sh
make desktop       # builds the pinned builder image and the Windows installer into desktop/dist/
make images        # bake desktop/dist into the web image
sudo make up DIR=/srv/easyftp
```

The builder image keeps its caches (Rust registry, Windows SDK, build output) in the Docker volume `easyftp_desktop_cache`, about 9 GB. Remove it when you no longer need to rebuild:

```sh
make desktop-clean
```

## Uninstalling

This deletes all files, databases and users. Take a backup and copy it off the host first if there is any chance you need it.

```sh
sudo make down DIR=/srv/easyftp          # stop and remove containers
docker volume rm easyftp_caddy_data easyftp_caddy_config easyftp_clamav_db
docker image rm easyftp:dev easyftp-web:dev easyftp-cadconvert:dev
sudo rm -rf /srv/easyftp                 # data, database, secrets, backups
make desktop-clean                       # only if you built the Windows app
```

`make down` keeps the named volumes and `DIR`, so a later `make up` restores the running system. Check volume names with `docker volume ls` before removing them; Compose prefixes them with the project name (`easyftp`).
