# syntax=docker/dockerfile:1
# EasyFTP CAD converter sidecar (easyftp-cadconvert:dev): DWG and DGN to DXF.
# Build from the repository root: docker build -t easyftp-cadconvert:dev -f deploy/cadconvert/Dockerfile .
# It parses untrusted files with C libraries; how it is locked down is in
# deploy/docker-compose.yml (service cadconvert). Bases are pinned by digest.

FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS libredwg
# LibreDWG (GPL-3.0-or-later). Update the version and digest together, verify the
# GNU signature of the new tarball, and bump cadpreview.ConverterVersion.
ARG LIBREDWG_VERSION=0.15
# GNU signature of this tarball checked: key 38A4167B0DB69E49C5F7216CB8C28866AB27A7A2.
ARG LIBREDWG_SHA256=0be320387464f1ef272cd0fdfe89ef3cebe2f9e01de53371a98e4baf6e7784ac
RUN apk add --no-cache build-base pkgconf
ADD --checksum=sha256:${LIBREDWG_SHA256} https://ftp.gnu.org/gnu/libredwg/libredwg-${LIBREDWG_VERSION}.tar.xz /src/libredwg.tar.xz
RUN cd /src && tar -xf libredwg.tar.xz && cd libredwg-${LIBREDWG_VERSION} \
 && ./configure --disable-shared --disable-bindings --disable-docs --disable-python \
      CFLAGS="-O2 -fstack-protector-strong -D_FORTIFY_SOURCE=2 -fPIE" LDFLAGS="-pie -Wl,-z,relro,-z,now" \
 && make -j"$(nproc)" -C src && make -C programs dwg2dxf \
 && install -D -m 0755 programs/dwg2dxf /out/dwg2dxf && strip /out/dwg2dxf \
 && install -D -m 0644 COPYING /out/COPYING

FROM golang:1.27@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
# Standard library only: no module download.
COPY go.mod ./
COPY cmd/cadconvert ./cmd/cadconvert
COPY internal/cadconvert ./internal/cadconvert
RUN go build -ldflags "-s -w" -o /out/cadconvert ./cmd/cadconvert

FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
# gdal-tools brings ogr2ogr (MicroStation V7 DGN).
RUN apk upgrade --no-cache && apk add --no-cache gdal-tools \
 && addgroup -g 10001 -S cad && adduser -u 10001 -S -G cad -H -s /sbin/nologin cad \
 && install -d -o 10001 -g 10001 -m 0755 /run/cadconvert
COPY --from=libredwg /out/dwg2dxf /usr/local/bin/dwg2dxf
# GPL: the licence and the complete Corresponding Source travel with the binary.
COPY --from=libredwg /out/COPYING /usr/share/licenses/libredwg/COPYING
COPY --from=libredwg /src/libredwg.tar.xz /usr/src/libredwg/libredwg-source.tar.xz
COPY --from=build /out/cadconvert /usr/local/bin/cadconvert
COPY deploy/cadconvert/SOURCE.txt /usr/share/licenses/libredwg/SOURCE.txt
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md /usr/share/licenses/easyftp/
LABEL org.opencontainers.image.title="EasyFTP CAD converter" \
      org.opencontainers.image.licenses="AGPL-3.0-only AND GPL-3.0-or-later" \
      org.opencontainers.image.source="https://github.com/paulmataruso/EasyFTP"
USER 10001:10001
ENTRYPOINT ["cadconvert"]
