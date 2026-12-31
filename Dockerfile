# syntax=docker/dockerfile:1
# EasyFTP application image (easyftp:dev): single binary, non-root, no CGO.
# Base images are pinned by tag and digest; update them deliberately.

FROM golang:1.27@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
ARG COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath \
      -ldflags "-s -w -X github.com/paulmataruso/easyftp/internal/version.Version=${VERSION} -X github.com/paulmataruso/easyftp/internal/version.Commit=${COMMIT}" \
      -o /out/easyftp ./cmd/easyftp

# Alpine runtime (not distroless): compose healthchecks use the busybox wget.
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -g 1000 -S easyftp && adduser -u 1000 -S -G easyftp -H -s /sbin/nologin easyftp
COPY --from=build /out/easyftp /usr/local/bin/easyftp
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md /usr/share/licenses/easyftp/
# Sample files for the admin "Demo data" seeder (EASYFTP_DEMO_DIR, default
# /usr/share/easyftp/demo). Read-only for the runtime user.
COPY web/e2e/fixtures/cad/ /usr/share/easyftp/demo/
LABEL org.opencontainers.image.title="EasyFTP" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.source="https://github.com/paulmataruso/EasyFTP"
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["easyftp"]
CMD ["serve"]
