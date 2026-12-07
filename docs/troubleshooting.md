# Troubleshooting

Problems are listed as symptom, cause and fix, grouped by area. Commands assume the install directory is `/srv/easyftp` and that you run them from the repository directory on the host. To save typing, define:

```sh
alias dc='docker compose --env-file /srv/easyftp/.env -f deploy/docker-compose.yml'
```

Add `-f deploy/docker-compose.tls.yml` (modes `acme` and `selfsigned`), `-f deploy/docker-compose.ftp.yml` (FTPS) and `--profile av` (ClamAV) if your install uses them; `make ps`, `make logs` and `make up` do this for you. Details of installing and operating are in [install.md](install.md), [configuration.md](configuration.md) and [operations.md](operations.md).

Contents:

- [Installation and startup](#installation-and-startup)
- [Signing in and email](#signing-in-and-email)
- [Uploads and downloads](#uploads-and-downloads)
- [Network drive and FTP apps](#network-drive-and-ftp-apps)
- [Windows app](#windows-app)
- [Audit log](#audit-log)
- [Performance and disk space](#performance-and-disk-space)

A quick first check for almost any problem:

```sh
./bin/easyftp doctor --dir /srv/easyftp      # storage, secrets and TLS configuration
make ps DIR=/srv/easyftp                     # container health
dc logs --tail=100 app worker sftpgo web     # recent logs
```

When reporting a problem to an administrator, include the error's request ID: the web app shows it, and API errors carry `request_id`. It matches the audit log entry.

## Installation and startup

### A container is unhealthy or keeps restarting

**Cause.** The start order is `postgres`, then `migrate` (runs once and exits 0), then `app`, then `sftpgo` and `worker`, then `web`. A failure early in the chain keeps the rest waiting.

**Fix.** Find the first service that is not healthy and read its log:

```sh
make ps DIR=/srv/easyftp
dc logs --tail=100 postgres migrate app
```

Common causes:

| Service | Symptom in the log | Fix |
|---|---|---|
| `postgres` | `password authentication failed`, or the container loops after `init --force` | The database passwords are fixed when `postgres/` is first initialised. If `config/secrets/db_*` were regenerated (for example `init --force` on a live install), restore the old secrets from a backup, or reset the roles with `ALTER ROLE`. Never use `--force` on a live install ([configuration.md](configuration.md)) |
| `migrate` | Exits non-zero | Read its log; it connects as `easyftp_owner`. Run `dc run --rm migrate migrate status` to see the schema state |
| `app` | `permission denied` on `/data` or secrets | The files must be readable by the runtime UID and GID (default 1000). Re-run `sudo ./bin/easyftp doctor --dir /srv/easyftp`; fix ownership, or re-run `init` as root on an empty directory |
| `app` | Killed (exit 137) | Out of memory. Argon2id uses 64 MiB per hash, and the container is limited to 512 MB. Check `docker stats` and host memory |
| `sftpgo` | Waits, then unhealthy | It starts only after `app` is healthy (it calls the app's hooks). Fix `app` first |
| `web` | `address already in use` | Another service uses port 80 or 443 (Apache, nginx, another stack). Free the port, or set `--http-port` and `--https-port` and run `make up` |
| `web` | ACME errors | See [HTTPS certificate problems](#https-certificate-problems) |
| `worker` | Unhealthy | `dc exec worker easyftp worker --healthcheck`; usually a database or audit problem, see [Audit log](#audit-log) |
| `clamav` | Unhealthy for several minutes after start | Normal on first start while it downloads signatures (start period is 5 minutes). Persistent failure usually means no outbound internet or too little RAM (about 1 to 3 GB) |

The app answers `/healthz` (liveness) and `/readyz` (readiness, includes SFTPGo and the audit store). Caddy does not route them; check from the host with `dc exec web wget -qO- http://app:8080/readyz`.

### The portal does not open

**Cause.** A published port is blocked, the wrong address is used, or `external` mode is not set up.

**Fix.**

- Check the published ports with `make ps`. In `http` mode only `EASYFTP_BIND_ADDR:80` is published, so use that address, not `localhost` from another machine.
- Open the firewall for 80 and 443 (and the SFTP port, 2222 by default).
- Confirm the public URL in `.env` (`EASYFTP_PUBLIC_URL`) is what users type. API calls whose `Origin` differs from it are refused with `origin_invalid`.
- In `external` mode, check the proxy forwards `Host`, does not buffer or limit `/uploads` and `/dav`, and that `EASYFTP_TRUSTED_PROXIES` contains the proxy's address ([configuration.md](configuration.md#reverse-proxy-notes)).

### I changed a setting in the web app and nothing happened

**Cause.** Transport and protocol settings (TLS mode, public URL, ports, FTP, trusted proxies) are only applied on the host.

**Fix.** The web app shows a "pending apply" notice. Run:

```sh
sudo ./bin/easyftp apply --dir /srv/easyftp
```

### I cannot create the first administrator

**Cause.** `admin bootstrap` refuses when an admin already exists, or the password fails the policy.

**Fix.** Run it inside the `app` container; `sudo make admin DIR=/srv/easyftp` does that for the first administrator. Passwords need 12 to 128 characters, must not be common, and must not contain the username. See [install.md](install.md#first-sign-in). To set a new password for the existing admin, see [Forgot the administrator password](#forgot-the-administrator-password).

## Signing in and email

### Forgot the administrator password

**Cause.** The admin password is not stored anywhere recoverable, and an administrator cannot use the emailed reset if email is not configured.

**Fix.** Reset it from the host, inside the `app` container:

```sh
dc exec app easyftp admin bootstrap --username admin --generate --reset-password
```

This prints a new random password once. You must change it at your next sign-in. The new password must satisfy the policy (the weak-password exception applies only to creating a new admin on an `http`-mode test install). Pipe your own password instead with `--password-stdin`:

```sh
printf '%s' "$PW" | dc exec -T app easyftp admin bootstrap --username admin --password-stdin --reset-password
```

For another user, an administrator can use **Send password reset email**, **Set password** or **Unlock sign-in** in the user's row menu (**People**).

### "Too many attempts" or the account is locked

**Cause.** Ten failed logins for one username from one address lock that combination for 15 minutes (defaults; adjustable in **Settings**, **Security and sessions**). The same counter covers web, SFTP, FTPS and WebDAV, so a script or an old mapped drive with a stale password can lock a user out.

**Fix.** Wait for the time shown, or an administrator unlocks the user. Find and fix the client using the old password: the audit log shows `auth.login.failed` events with channel and IP. If every user appears to come from the same address, check `EASYFTP_TRUSTED_PROXIES` (lockout and audit see the proxy's address otherwise).

### Sign-in loops back to the login page, or "session expired"

**Cause.** Sessions end after an idle period (portal admin and company staff 30 minutes, client users 8 hours by default) or an absolute limit (12 hours and 14 days). Browsers may also drop the cookie in `http` mode when the address differs (`ef_session` is host-specific), or a proxy strips `Set-Cookie`.

**Fix.** Sign in again. If it happens immediately every time: use the exact public URL, check the system clock on the server, and in `external` mode check the proxy forwards `Host` and does not alter cookies.

### Email is not set up: an invitation cannot be sent

**Cause.** Invitations and password-reset links are sent by email. Until you configure an SMTP server (**Settings**, **Email**), the portal shows "Email isn't set up, so nothing can be sent" and the forgot-password page tells people to ask an administrator.

**Fix.** Either set up SMTP (**Settings**, **Email**, then send the test message) or create accounts with an initial password instead of an invitation: when you add a client, user or team member, choose to set an initial password. The account is created active, nothing is emailed, and by default the user must choose a new password at first web sign-in. Share the password through a different channel than the portal address. For a user who forgot their password, an administrator can set a new one the same way.

### Emails are not arriving

**Cause.** SMTP misconfiguration, or the mail is rejected or filtered.

**Fix.** In **Settings**, **Email**, send the test message and read the error. The email outbox (failed deliveries and retries) is available through the API only; see [api/openapi.yaml](../api/openapi.yaml). Check the host, port and security mode (`starttls` on 587, `tls` on 465), the from address, and the SPF and DKIM records for your sending domain. Messages can also be in spam. The app and worker containers need outbound access to the SMTP server.

### The invitation or reset link says it is invalid

**Cause.** Invitation links last 72 hours, reset links one hour, and each works once. A newer link replaces an older one.

**Fix.** An administrator or client master resends the invitation, or the user requests a new reset.

## Uploads and downloads

### Uploads are refused: "The server is out of storage space"

**Cause.** Uploads (web and protocols) are refused when free space on the data filesystem would fall below the floor after the upload. The floor is the larger of `disk_free_floor_percent` of the filesystem (default 5) and `disk_free_floor_bytes` if set, both in **Settings**, **Storage**. Downloads, deletes and emptying the trash still work. The error is 507 `insufficient_storage`. (`EASYFTP_MIN_FREE_BYTES` only affects the `easyftp doctor` report, not the upload check.)

**Fix.** Free space: empty the trash, purge archived or deleted projects, delete old versions, or move `EASYFTP_DATA_ROOT` to a bigger disk. Check with `df -h /srv/easyftp/data` and `./bin/easyftp doctor --dir /srv/easyftp`. You can lower the floor in **Settings**, **Storage**, but leave room for the operating system, the database and logs.

### "This project has run out of storage quota"

**Cause.** The project has a quota (409 `quota_exceeded`).

**Fix.** An administrator raises the quota on the project, or the team deletes files.

### A file is stuck "being checked for viruses"

**Cause.** With ClamAV enabled the default is hold-until-scanned: a new file cannot be downloaded or shared until the scan reports clean. The scan queue is processed by the worker; if `clamav` is down, still loading signatures, or the file is large, the file waits. After 5 failed attempts (retried with growing delays) the file shows "The virus check did not finish, so the file is held".

**Fix.**

```sh
make ps DIR=/srv/easyftp                  # is clamav healthy? (up to 5 minutes after start)
dc logs --tail=100 clamav worker
```

Make sure the `clamav` container is running and the worker can reach it (`EASYFTP_CLAMAV_ADDR`, default `clamav:3310`), that it has memory, and that it could download signatures. Once it is healthy, pending files are scanned automatically; files in the error state are retried when the file changes. Files over **Largest file to scan** (25 MB by default) are marked skipped, not held, and are not scanned. To release a held file you trust, an administrator can download it with the scan override or release it through the quarantine API (administrators with `files.access_all`; requires re-entering the password). If you do not want scanning, turn it off in **Settings**, **Virus scanning**.

### A file was quarantined and the user cannot see it

**Cause.** ClamAV found a threat. The file is moved out of the project into quarantine and hidden from clients.

**Fix.** An administrator with the `files.access_all` capability reviews it, then deletes it or releases it if it is a false positive (re-entering the password). 1.0.0 has no quarantine screen: use the quarantine operations in [api/openapi.yaml](../api/openapi.yaml) (`/admin/quarantine`). The Dashboard's **Needs attention** list shows that something is held. Ask the sender for a clean copy.

### An upload fails, stalls or restarts from zero

**Cause.** The connection dropped, or something in front of EasyFTP buffers or limits uploads.

**Fix.** The web app resumes automatically (tus). If a proxy sits in front (`external` mode), it must not buffer request bodies or cap their size for `/uploads` and `/dav`, and needs long timeouts (Caddy uses 30 minutes). Common limits: nginx `client_max_body_size` and `proxy_request_buffering`, Cloudflare's 100 MB request limit on free plans. Unfinished uploads are discarded after 24 hours by default.

### Upload rejected: file type, size or name

**Cause.** The project's upload rules, shown by the message: 400 `name_invalid` with `extension_not_allowed` (the administrator's allow or deny list), 413 `file_too_large` (maximum file size), `name_invalid` for names Windows cannot store (reserved names such as `CON`, trailing dots or spaces, forbidden characters).

**Fix.** Rename the file, or an administrator changes the upload rules in **Settings**, **Uploads**.

### Everything is read-only: "Changes are paused because the audit log is unavailable"

**Cause.** The audit kill switch has tripped. See [Changes are paused](#changes-are-paused-the-audit-log-is-unavailable).

### Download returns an error or an empty zip

**Cause.** Files still being scanned, errored or quarantined are excluded from zips and refused individually. Items you have no permission for are left out silently.

**Fix.** Wait for the scan, or ask an administrator to check your access ("effective access" in the project's access page).

## Network drive and FTP apps

### Windows network drive

**Symptom.** In Windows, **Map network drive** (or `net use`) to the portal's WebDAV address fails with "The network name cannot be found" or "network path not found" (error 0x80070043), or asks for a password again and again.

**Cause.** Windows' WebDAV client (the WebClient service) only sends a password over HTTPS. On a portal running in plain `http` mode, such as `http://192.168.1.50/dav`, it refuses to authenticate unless `BasicAuthLevel` is set to 2. WebClient also limits each file to 50 MB (`FileSizeLimitInBytes`), so larger files fail to copy even when the drive is mapped.

**Fix.** Preferably use HTTPS, which needs neither change (any TLS mode other than `http`; with `selfsigned`, install Caddy's CA on the PC first), or use WinSCP or another SFTP client (see the next entry). To keep plain HTTP on a trusted LAN, on each Windows PC, in a Command Prompt run as administrator:

```bat
reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v BasicAuthLevel /t REG_DWORD /d 2 /f
reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f
net stop webclient & net start webclient
```

Then map `http://192.168.1.50/dav` with **Connect using different credentials**, and sign in with your EasyFTP username and password. The second command raises Windows' 50 MB per-file limit to 4 GB (it applies over HTTPS too). `BasicAuthLevel` 2 lets Windows send the password in cleartext over HTTP, so use it for testing or on a network you trust. Caddy already answers Windows' WebDAV discovery requests (`OPTIONS /` and `PROPFIND /`); files are only ever served under `/dav`, after authentication.

Also check that:

- your user is allowed WebDAV (the Connect page under your account shows only the protocols you have; an administrator can enable it);
- the address is `/dav` on the portal host, with the scheme and port that match your install (not the SFTP port);
- the WebClient service is running (`sc query webclient`; start it if it is stopped).

### An FTP or SFTP app cannot connect

**Cause.** Wrong host or port, the protocol is off for the user or the server, or a firewall blocks it.

**Fix.** The account's **Connect** page lists the host, port and host-key fingerprint to use. SFTP listens on the published port (2222 by default). Use your username and password (public keys are not supported). Check:

- an administrator has enabled the protocol for the user and (in **Settings**, **Protocols and transport**) globally. Plain FTP is off by default;
- the firewall allows the port, and for FTPS also the passive range (`50000-50049` by default);
- you are not locked out ([Too many attempts](#too-many-attempts-or-the-account-is-locked)).

### The SFTP client warns the host key changed

**Cause.** The SFTP host keys in `config/sftpgo/keys` were regenerated (for example by `init --force`) or you are connecting to a different server.

**Fix.** Compare the fingerprint with the one on the Connect page or **Settings**, **Protocols and transport**. If it is correct, remove the old entry from your client's known hosts. If it is unexpected, stop and ask your administrator.

### FTPS clients show a certificate warning or cannot use passive mode

**Cause.** FTPS uses a self-signed certificate generated by `init` (`config/tls/cert.pem`). Behind NAT, the server must advertise its public address for passive connections.

**Fix.** Accept the certificate in the client after checking the fingerprint, or replace `config/tls/cert.pem` and `key.pem` with your own certificate and restart `sftpgo`. For NAT, set the passive IP in **Settings**, **Protocols and transport**, run `sudo ./bin/easyftp apply`, and forward the passive port range.

### "Permission denied" or empty folders over SFTP, FTPS or WebDAV

**Cause.** You see only the projects you are granted, with the same permissions as in the web app. An `upload_only` grant cannot list or download, and folder rules can remove permissions.

**Fix.** Ask an administrator to check your access to the project. Changes to grants apply immediately; reconnect if the old view persists. Folder names that Windows cannot store are rejected.

## Windows app

### SmartScreen: "Windows protected your PC"

**Cause.** The 1.0.0 installer is not code-signed, so SmartScreen does not recognise it. Some antivirus programs may also flag a new unsigned installer.

**Fix.** Make sure you downloaded the installer from your own portal. Choose **More info**, then **Run anyway**. If your antivirus quarantines it, ask your IT administrator to allow it. The installer is per-user and does not need administrator rights. See [windows-app.md](windows-app.md).

### The app cannot connect: portal not found or certificate error

**Cause.** The address is wrong, the portal is unreachable from this PC, or the portal uses a self-signed certificate that Windows does not trust (the app's web view refuses it).

**Fix.** The first-run page pre-fills the address from the installer's file name; check it and use the exact scheme and port. For `selfsigned` mode, install Caddy's root certificate as a trusted root on the PC (administrator): export it from the server with `dc cp web:/data/caddy/pki/authorities/local/root.crt .`, then import it into "Trusted Root Certification Authorities". For other modes confirm that the server's certificate is valid for the name used. **Change portal** in the app menu returns to the address page.

### "Open in desktop app" refuses a file or asks for confirmation

**Cause.** The app opens only documents, drawings, images and text files (PDF, DWG, DXF, Office files, images and similar). Executables, scripts, macro-enabled Office files, AutoLISP and files without an extension are refused. On a plain-HTTP portal the app also asks for confirmation each time.

**Fix.** Download the file and check it instead, or ask the sender to supply a normal document. See [security.md](security.md#the-windows-app).

### A saved edit did not reach the portal

**Cause.** Saves are uploaded as new versions. If you were signed out, the portal rejects the upload, the file was changed by someone else, or you no longer have permission, the save waits in the queue.

**Fix.** Sign in again and the app retries. If someone else changed the file, choose **Save as a copy** or **Replace their version**. The local copy is kept while a save is unsent.

## Audit log

### Changes are paused: the audit log is unavailable

**Symptom.** The web app says "Changes are paused because the audit log is unavailable"; file changes and downloads fail with 503 `audit_unavailable`, SFTP, FTPS and WebDAV logins are refused, and the admin dashboard shows the audit kill switch.

**Cause.** The audit store is treated as a precondition: the kill switch trips when the audit database cannot be written, when events are not being sealed (oldest unsealed event older than 60 seconds, normally because the `worker` is stopped or stuck), when the latest verification run found a mismatch, or when the health monitor stops reporting.

**Fix.** Read the reason on the dashboard (Audit status), then:

```sh
make ps DIR=/srv/easyftp
dc logs --tail=100 worker postgres
```

Start or restart the `worker` (`dc restart worker`), fix a full disk or a down database, then watch the status return to healthy. If the reason is a failed verification, see the next entry. Once healthy, an administrator with the audit-settings capability can clear the notice (re-enter the password). It cannot be deactivated while the cause remains (409 `audit_unhealthy`).

### Audit verification failed

**Symptom.** Every active administrator gets an in-app notification and an email (once per run, within 24 hours). The audit page shows a mismatch with a first bad sequence number and the kill switch is tripped.

**Cause.** Verification recomputes every event's hash, the hash chain, checkpoint signatures and the anchored checkpoints, and checks archive files. A mismatch means the stored audit data no longer matches what was signed. Possible causes include tampering with the database, a missing or replaced signing key, an anchor file or archive file that was edited, moved or corrupted, or restoring a database or archive that does not match the others. It is not caused by ordinary use.

**Fix.** Treat it as a possible security incident until explained.

1. Do not delete anything. Keep the logs.
2. Get the report: `dc exec worker easyftp audit verify --json` (it prints the failure kind and sequence number, for example `archive_file` or a chain break). `./bin/easyftp audit key show` prints the verification key; compare its fingerprint with the one you recorded when you installed.
3. If it names an archive or anchor file, check that `/srv/easyftp/audit-archive` is intact and matches your off-host copy of `anchors.jsonl`.
4. If the key is wrong, restore the correct `config/secrets/audit_signing_key` from a backup.
5. If the failure is a restore mismatch, restore the audit database and archives from the same backup ([operations.md](operations.md#backup-and-restore)).
6. After you have understood and recorded the cause, a later passing verification run clears the trip (`easyftp audit verify` records its result by default; an administrator can also start a run from the audit page). Keep the exported evidence: `easyftp audit export --from SEQ --to SEQ --out FILE` writes a bundle that can be verified offline.

### Verification keeps reporting "error"

**Cause.** The run could not finish: the database was unreachable, the worker was restarted during the run, or an archive file was unreadable.

**Fix.** Check the worker log, then run `dc exec worker easyftp audit verify` by hand and read the message.

### The audit page is empty or old events are missing

**Cause.** Events stay searchable for 12 months by default (**Settings**, **Audit settings**) and then archived to files under `audit-archive/` (retention 7 years), or your filter hides them.

**Fix.** Widen the date range. Archived events are bundles you can verify with `easyftp audit verify --bundle FILE`. Clients see only a client-safe activity feed, never the admin audit log.

## Performance and disk space

### The web app is slow or the server runs out of memory

**Cause.** The default memory limits are small (`app` and `worker` 512 MB, `postgres` 1 GB, `web` 512 MB, `sftpgo` 384 MB). Many simultaneous sign-ins (argon2id uses 64 MiB per hash) or many large concurrent transfers can exhaust them.

**Fix.** Check `docker stats` and `dmesg | grep -i oom`. Give the host more RAM, reduce the load, and raise `mem_limit` in `deploy/docker-compose.yml` for the service that is killed. ClamAV needs 1 to 3 GB of its own.

### The disk is filling up

**Cause.** Usual contributors: file versions and trash (kept 30 days by default), the upload staging area (abandoned uploads are cleaned after 24 hours by default), previews, audit archives, backups under `/srv/easyftp/backups` (7 kept by default), and logs.

**Fix.** Review sizes: `du -sh /srv/easyftp/*`. In **Settings**, **Retention**, shorten trash and version retention; empty the trash; purge deleted projects; reduce `easyftp backup --keep`; move backups off the host. Uploads stop at the free-space floor, see [Uploads are refused](#uploads-are-refused-the-server-is-out-of-storage-space).

### Large downloads or WebDAV transfers fail through a reverse proxy

**Cause.** The proxy buffers, caps body size or times out on long transfers.

**Fix.** See [configuration.md](configuration.md#reverse-proxy-notes): disable buffering for `/uploads` and `/dav`, remove body size limits and allow timeouts of 30 minutes or more.

### "Something went wrong" or "This page couldn't be shown"

**Cause.** The page failed while loading, or the server returned an error the page could not handle. Your files are safe; this does not change data. Causes include a restarting container (`app` just started), a stale browser tab from before an upgrade, or a network proxy interfering.

**Fix.** Choose **Try again** or **Go home**, then reload the page (Ctrl+F5) to get the current version of the app. If it persists, note what you were doing and the time, and ask an administrator to check `dc logs --tail=200 app web` and the request ID. A generic "Something went wrong. Check your connection and try again." in a form means the request did not reach the server or got a 5xx error. 503 means the server is starting or the audit kill switch is active.

### HTTPS certificate problems

**`acme` mode.** Caddy gets a Let's Encrypt certificate automatically. If the browser shows a certificate error:

- DNS for `EASYFTP_PUBLIC_HOSTNAME` must point at this server, and ports 80 and 443 must be reachable from the internet (Let's Encrypt validates on them). A firewall, NAT without forwarding, or another program on port 80 or 443 breaks issuance.
- `EASYFTP_ACME_EMAIL` must be set; Caddy fails to start without it.
- Check `dc logs web | grep -i -E "acme|certificate|tls"`. Let's Encrypt rate limits repeated failures; wait before retrying after fixing DNS. Certificates and the ACME account are kept in the `caddy_data` volume; do not delete it.
- A private name or bare IP cannot get a public certificate. Use `selfsigned` instead.

**`selfsigned` mode.** Caddy issues the certificate from its own internal CA, so browsers warn until the CA is trusted. Export the root (`dc cp web:/data/caddy/pki/authorities/local/root.crt .`) and install it as a trusted root on each computer (Windows: "Trusted Root Certification Authorities"; macOS: Keychain, set to Always Trust). The certificate names `EASYFTP_PUBLIC_HOSTNAME`; if you reach the portal by a different name or IP the browser still warns. If the CA changed (the `caddy_data` volume was recreated), the new root must be installed again, and so must the Windows app's trust.

**Both.** The FTPS and SFTP certificates and keys are separate from the web certificate: FTPS uses the self-signed `config/tls/cert.pem` ([FTPS clients show a certificate warning](#ftps-clients-show-a-certificate-warning-or-cannot-use-passive-mode)). Check the system clock on the server and the client; a wrong date makes every certificate look invalid.
