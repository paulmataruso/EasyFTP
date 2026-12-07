# Backup, restore and apply

Related: [docker deployment](docker-deployment.md) (section 9 is the design) · [audit-system](../architecture/audit-system.md) · [security](../architecture/security.md)

Three host-side commands, run on the Docker host as root (or a user who can run `docker` and read `/srv/easyftp`). They shell out to `docker compose`; no Docker socket is ever mounted into a container. Common flags: `--dir` (default `/srv/easyftp`), `--deploy-dir` (the directory holding `docker-compose.yml`, default `deploy`), `-p/--project` (compose project name).

## Backup

```
easyftp backup --dir /srv/easyftp [--out /srv/easyftp/backups] [--include-data | --no-data | --data-mode none|tar|rsync] [--keep 7]
```

The stack must be running: databases are dumped with `docker compose exec -T postgres pg_dump -Fc` as the in-container superuser over the local socket (no password handling). Each database is dumped in one snapshot-consistent transaction. The audit chain head is read **before** the dumps, so the dump holds at least that head.

Output is a directory `easyftp-backup-<UTC>/` built as `.partial` and renamed only when complete; all files are mode 0600 in a 0700 directory:

| File | Content |
|---|---|
| `easyftp.dump`, `sftpgo.dump` | `pg_dump -Fc` of the app and SFTPGo databases |
| `config.tar` | everything in `config/`: secrets, audit signing key, SFTP host keys, TLS, rendered SFTPGo config |
| `dotenv` | the host `.env` |
| `audit-archive.tar` | archived audit partitions and `anchors.jsonl` |
| `data.tar` or `data/` | only with `--include-data` / `--data-mode` (see below) |
| `manifest.json` | easyftp version and commit, Postgres version, schema (migration) version, audit chain head (seq and hash), TLS mode, time, and sha256 of every part |

**This backup contains secrets.** Store it encrypted (restic, borg, an encrypted volume) and keep the key separate from the host.

Data modes: `none` (default; the manifest carries a warning), `tar` (`--include-data`; `staging/tus`, `staging/sftpgo-tmp` and `previews/` are excluded as derived), `rsync` (hardlink snapshot with `--link-dest` against the previous rsync backup, so unchanged files cost no space; the manifest holds a tree digest over path, size and mtime rather than file hashes). For very large data sets prefer your own filesystem snapshot (ZFS, btrfs, LVM, XFS reflink copy) and use `--no-data`. Files written while the backup runs are not consistent with the dump; the restore drill below shows the reconcile approach in docker.md section 9.

Retention: `--keep N` (default 7) removes the oldest completed backups. `0` keeps all. `.partial` directories are never touched.

## Not included

Plain logs (`logs/`), Caddy state volumes (certificates are re-issued; self-signed CA is regenerated), the Postgres data directory (never copy it live), ClamAV signatures, container images. Files changed in `data/` after the backup are lost on restore.

## Off-host copy

A backup on the same disk protects against mistakes, not against disk loss or a compromised host. Copy `backups/` off the host after every run. Copy **`audit-archive/anchors.jsonl` separately and more often** (append-only storage, another machine, object lock): anchors are what let `audit verify` detect a rewritten history, including one by root, and the checkpoint public key plus recent checkpoints are only trustworthy if they live outside the host's failure and compromise domain. A restore from a tampered backup is detectable only against such an independent copy.

## Restore

```
easyftp restore --from /srv/easyftp/backups/easyftp-backup-<UTC> --dir /srv/easyftp [--yes]
```

Safety checks, in order, before anything is touched:

1. every part's sha256 is recomputed and compared with the manifest;
2. the manifest schema version must not be newer than the migrations this binary embeds (restore with a newer binary instead);
3. the backup's `.env` paths must match `--dir`;
4. confirmation, unless `--yes`.

Then: `docker compose down`; `config/`, `audit-archive/`, `.env` and (when the backup has it) `data/` are renamed to `<name>.pre-restore-<UTC>` (never deleted; remove them yourself when satisfied) and extracted from the backup; Postgres is started (an empty `postgres/` is initialised from the restored secrets); role passwords are synced to the restored secrets; each database is dropped and recreated (CONNECT grants re-applied) and loaded with `pg_restore --exit-on-error`; `migrate` runs; the whole stack starts and is waited on until healthy; `easyftp audit verify` runs in the worker container (failure stops with exit 1); finally the restored chain head must equal the manifest's, or extend it with the manifest's head hash present at that sequence. The report ends with `RESTORE OK`.

A restore to an older point yields a chain shorter than other copies of it (for example the off-host anchors); the audit verify of anchors will flag that, which is correct: the gap is the restore. A backup without data restores the database but not files; the report says so.

## Apply

```
easyftp apply --dir /srv/easyftp [--yes] [--allow-insecure-http]
```

The API stores desired transport and protocol settings and reports `pending_apply`. `apply` reads the `transport` and `protocols` sections of `app.settings`, re-renders `.env` and `config/sftpgo/sftpgo.json` with the same renderers `init` uses, prints a diff (secrets redacted), asks for confirmation, writes the files atomically, runs `docker compose up -d` (recreating services whose configuration changed, and toggling the HTTPS and FTP port overlays), restarts `sftpgo` when its config changed, and clears `pending_apply`. Mapped settings: `tls_mode`, `public_url`, `trusted_proxies`, `sftp.port`, `ftp`/`ftps` enabled and port, passive range and IP. Switching to `http` is refused unless `--allow-insecure-http` is given, which sets `EASYFTP_ALLOW_INSECURE_HTTP=true`. With nothing pending and no differences it exits with "nothing to apply".

## Restore drill

Run at least quarterly, and after any change to the backup tooling. The automated version builds a throwaway stack bound to 127.0.0.1 (compose project `efdrill`, HTTP port 18090, SFTP port 12290), creates an admin and a file, backs up, wipes `postgres/`, `data/`, `config/` and `audit-archive/`, restores, then checks admin login through the API, the file, and `audit verify`, and tears everything down:

```
EASYFTP_TEST_DOCKER=1 go test ./internal/ops -run TestRestoreDrill -v -timeout 15m
```

It needs the `easyftp:dev` and `easyftp-web:dev` images (`make images`). Manual drill on a spare host: copy the backup and the same `--dir` layout, run `easyftp restore`, log in as an admin, open a few files, run `easyftp audit verify`, and record the date and result.
