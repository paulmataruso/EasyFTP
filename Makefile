# EasyFTP developer and operator shortcuts.
DIR      ?= /srv/easyftp
VERSION  ?= $(shell cat VERSION 2>/dev/null || echo dev)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
ENVFILE  := $(DIR)/.env
# Read a KEY from $(DIR)/.env (empty if the file or key is missing).
envval    = $(shell sed -n 's/^$(1)=//p' $(ENVFILE) 2>/dev/null | tail -n1 | tr -d "\"'")
TLS_MODE := $(call envval,EASYFTP_TLS_MODE)
FTP_ON   := $(call envval,EASYFTP_FTP_ENABLED)
# HTTPS is published for acme and selfsigned only; FTP ports only when FTP is enabled.
COMPOSE_FILES := -f deploy/docker-compose.yml
ifneq ($(filter acme selfsigned,$(or $(TLS_MODE),acme)),)
COMPOSE_FILES += -f deploy/docker-compose.tls.yml
endif
ifeq ($(FTP_ON),true)
COMPOSE_FILES += -f deploy/docker-compose.ftp.yml
endif
COMPOSE := docker compose --env-file $(ENVFILE) $(COMPOSE_FILES)

PG_IMAGE := postgres:18-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71
MIGRATE_PORT ?= 55433

.PHONY: build cli test web images init up admin down logs ps migrate-check gen gen-check

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/paulmataruso/easyftp/internal/version.Version=$(VERSION) -X github.com/paulmataruso/easyftp/internal/version.Commit=$(COMMIT)" -o bin/easyftp ./cmd/easyftp

test:
	go test -race ./...

web:
	cd web && npm ci && npm run build

images:
	docker build -t easyftp:dev --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) .
	docker build -t easyftp-web:dev -f deploy/web/Dockerfile .
	docker build -t easyftp-cadconvert:dev -f deploy/cadconvert/Dockerfile .

# The easyftp command for the host (init, apply, backup, restore, admin). Copied out of the
# easyftp:dev image that `make images` built, so a server needs only Docker; without that
# image it is built with Go.
cli:
	@if docker image inspect easyftp:dev >/dev/null 2>&1; then \
		mkdir -p bin && id=$$(docker create easyftp:dev) && docker cp -q $$id:/usr/local/bin/easyftp bin/easyftp && docker rm $$id >/dev/null && echo "bin/easyftp copied from the easyftp:dev image"; \
	else $(MAKE) --no-print-directory build; fi

init: cli
	./bin/easyftp init --dir $(DIR) $(INIT_ARGS)

up:
	$(COMPOSE) up -d

# Create the first administrator (ADMIN=name, default admin). Prints a one-time password;
# the portal asks for a new one at first sign-in.
admin:
	$(COMPOSE) exec app easyftp admin bootstrap --username $(or $(ADMIN),admin) --generate

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f --tail=200

ps:
	$(COMPOSE) ps

# Apply migrations up, down, up against a throwaway postgres:18 (needs bin/easyftp: make build).
migrate-check: build
	@set -e; \
	name=easyftp-migrate-check; \
	docker rm -f $$name >/dev/null 2>&1 || true; \
	trap 'docker rm -f $$name >/dev/null 2>&1' EXIT; \
	docker run -d --name $$name -e POSTGRES_PASSWORD=check -p 127.0.0.1:$(MIGRATE_PORT):5432 $(PG_IMAGE) >/dev/null; \
	until docker exec $$name pg_isready -h 127.0.0.1 -q; do sleep 1; done; \
	docker exec -e PGPASSWORD=check $$name psql -h 127.0.0.1 -U postgres -v ON_ERROR_STOP=1 -q \
	  -c "CREATE ROLE easyftp_owner LOGIN PASSWORD 'check'" -c "CREATE ROLE easyftp_app LOGIN" \
	  -c "CREATE ROLE easyftp_worker LOGIN" -c "CREATE ROLE easyftp_readonly LOGIN" -c "CREATE ROLE sftpgo LOGIN" \
	  -c "CREATE DATABASE easyftp OWNER easyftp_owner"; \
	docker exec -e PGPASSWORD=check $$name psql -h 127.0.0.1 -U postgres -d easyftp -v ON_ERROR_STOP=1 -q \
	  -c "CREATE EXTENSION citext" -c "CREATE EXTENSION pg_trgm" -c "CREATE EXTENSION btree_gist"; \
	mkdir -p bin/.migrate-check && printf check > bin/.migrate-check/db_owner_password; \
	export EASYFTP_DB_HOST=127.0.0.1 EASYFTP_DB_PORT=$(MIGRATE_PORT) EASYFTP_DB_SSLMODE=disable EASYFTP_SECRETS_DIR=$$PWD/bin/.migrate-check; \
	./bin/easyftp migrate up && ./bin/easyftp migrate down --all && ./bin/easyftp migrate up && ./bin/easyftp migrate status; \
	rm -rf bin/.migrate-check

GEN_PATHS := internal/httpapi/gen web/src/api/schema.d.ts

# Regenerate the Go server, operation metadata and TypeScript types from api/openapi.yaml.
gen:
	scripts/gen.sh

# Fail if regenerating changes anything (generated files out of date with the spec).
gen-check: gen
	@git diff --exit-code --stat -- $(GEN_PATHS) || { echo "generated files are stale: run 'make gen' and commit"; exit 1; }
	@test -z "$$(git ls-files --others --exclude-standard -- $(GEN_PATHS))" || { echo "untracked generated files: run 'make gen' and commit"; exit 1; }

# ---- EasyFTP for Windows (desktop/): built in a pinned Docker builder image; caches in a named volume ----
DESKTOP_IMAGE  := easyftp-desktop-builder:1
DESKTOP_VOLUME := easyftp_desktop_cache
DESKTOP_RUN    := docker run --rm -v $(DESKTOP_VOLUME):/cache -v $(CURDIR)/desktop:/src/desktop -e HOST_UID=$$(id -u) -e HOST_GID=$$(id -g)

.PHONY: desktop-image desktop desktop-linux desktop-test desktop-clean
desktop-image:
	docker build -f desktop/builder.Dockerfile -t $(DESKTOP_IMAGE) desktop

# Windows x64 NSIS installer -> desktop/dist/EasyFTP-Setup-<version>-x64.exe + desktop.json
desktop: desktop-image
	$(DESKTOP_RUN) $(DESKTOP_IMAGE) /src/desktop/build.sh windows

# Linux binary for smoke tests (E2E=1 includes the e2e self-test hook)
desktop-linux: desktop-image
	$(DESKTOP_RUN) -e E2E=$(E2E) $(DESKTOP_IMAGE) /src/desktop/build.sh linux

desktop-test: desktop-image
	$(DESKTOP_RUN) $(DESKTOP_IMAGE) /src/desktop/build.sh test

# Drop every desktop build cache (cargo registry, Windows SDK, target dir) in one command
desktop-clean:
	docker volume rm $(DESKTOP_VOLUME)
