# deploy

This folder holds everything Docker Compose needs to run EasyFTP: `docker-compose.yml` (postgres, one-shot migrate, app, worker, sftpgo, web and the optional ClamAV service), the override files `docker-compose.tls.yml` (publishes HTTPS) and `docker-compose.ftp.yml` (publishes FTPS ports), the Caddy configuration in `caddy/` (one file per TLS mode under `caddy/modes/`), the web image build in `web/`, and the PostgreSQL first-boot script in `postgres/initdb/`. You normally do not run Compose by hand: `make init` and `make up` from the repository root generate the configuration and pick the right override files.

- [Install](../docs/install.md): requirements, quick start, first sign-in, TLS modes.
- [Configuration](../docs/configuration.md): `easyftp init` flags, `.env` variables, secrets, ports, reverse proxy notes.
- [Operations](../docs/operations.md): upgrades, backup and restore, monitoring, the `easyftp` command.

Design background for contributors: [dev/architecture/docker-deployment.md](../dev/architecture/docker-deployment.md).
