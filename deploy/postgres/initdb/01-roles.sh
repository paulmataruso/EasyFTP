#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-only
# First-boot initialisation, run once by the postgres image entrypoint as the database
# superuser (only when the data directory is empty). Passwords are read from files copied to
# /run/pgsecrets by the compose entrypoint wrapper (source: config/secrets, db_* files only).
# Passwords reach SQL only as psql variables quoted with :'var'; nothing is concatenated.
# Safe to re-run: roles are created or have their password reset, databases are created if absent.
set -eu

SECRETS_DIR=/run/pgsecrets
for f in db_owner_password db_app_password db_worker_password db_readonly_password db_sftpgo_password; do
  [ -s "$SECRETS_DIR/$f" ] || { echo "01-roles.sh: missing or empty secret $f" >&2; exit 1; }
done

# \set ... `cmd` reads the file (trailing newline stripped by psql; CR/LF removed here too).
cat > /tmp/01-roles.psql <<'EOSQL'
\set ON_ERROR_STOP on
\set owner_pw    `tr -d '\r\n' < /run/pgsecrets/db_owner_password`
\set app_pw      `tr -d '\r\n' < /run/pgsecrets/db_app_password`
\set worker_pw   `tr -d '\r\n' < /run/pgsecrets/db_worker_password`
\set readonly_pw `tr -d '\r\n' < /run/pgsecrets/db_readonly_password`
\set sftpgo_pw   `tr -d '\r\n' < /run/pgsecrets/db_sftpgo_password`

-- Roles: LOGIN only, no superuser/createdb/createrole.
SELECT NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'easyftp_owner') AS m \gset
\if :m
  CREATE ROLE easyftp_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'owner_pw';
\else
  ALTER ROLE easyftp_owner LOGIN PASSWORD :'owner_pw';
\endif
SELECT NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'easyftp_app') AS m \gset
\if :m
  CREATE ROLE easyftp_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'app_pw';
\else
  ALTER ROLE easyftp_app LOGIN PASSWORD :'app_pw';
\endif
SELECT NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'easyftp_worker') AS m \gset
\if :m
  CREATE ROLE easyftp_worker LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'worker_pw';
\else
  ALTER ROLE easyftp_worker LOGIN PASSWORD :'worker_pw';
\endif
SELECT NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'easyftp_readonly') AS m \gset
\if :m
  CREATE ROLE easyftp_readonly LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'readonly_pw';
\else
  ALTER ROLE easyftp_readonly LOGIN PASSWORD :'readonly_pw';
\endif
SELECT NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sftpgo') AS m \gset
\if :m
  CREATE ROLE sftpgo LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'sftpgo_pw';
\else
  ALTER ROLE sftpgo LOGIN PASSWORD :'sftpgo_pw';
\endif

-- Databases (CREATE DATABASE cannot run inside a transaction or DO block).
SELECT NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'easyftp') AS m \gset
\if :m
  CREATE DATABASE easyftp OWNER easyftp_owner;
\endif
SELECT NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'sftpgo') AS m \gset
\if :m
  CREATE DATABASE sftpgo OWNER sftpgo;
\endif

-- Each role reaches only its own database(s).
REVOKE CONNECT ON DATABASE easyftp FROM PUBLIC;
REVOKE CONNECT ON DATABASE sftpgo FROM PUBLIC;
REVOKE CONNECT ON DATABASE postgres FROM PUBLIC;
GRANT CONNECT ON DATABASE easyftp TO easyftp_owner, easyftp_app, easyftp_worker, easyftp_readonly;
GRANT CONNECT ON DATABASE sftpgo TO sftpgo;

-- Extensions need superuser; migrations (running as easyftp_owner) rely on them.
\connect easyftp
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS btree_gist;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO easyftp_owner, easyftp_app, easyftp_worker, easyftp_readonly;
GRANT CREATE ON SCHEMA public TO easyftp_owner;

\connect sftpgo
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO sftpgo;
EOSQL

# The init entrypoint exports POSTGRES_USER/PGHOST/etc.; connect over the temp socket.
trap 'rm -f /tmp/01-roles.psql' EXIT
psql -X -v ON_ERROR_STOP=1 --username "${POSTGRES_USER:-postgres}" --dbname postgres -f /tmp/01-roles.psql
