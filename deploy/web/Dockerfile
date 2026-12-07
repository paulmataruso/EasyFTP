# syntax=docker/dockerfile:1
# EasyFTP web image (easyftp-web:dev): SPA + Caddy. Build context is the repo root:
#   docker build -f deploy/web/Dockerfile -t easyftp-web:dev .

FROM node:24@sha256:9a870218441ce75f25e49dff2ab2a8eefd47004b77da810b4b51986adf4cffcc AS spa
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
RUN npm run build

FROM caddy:2.11-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0
# Non-root caddy user; state dirs are pre-owned so named volumes inherit the ownership.
RUN addgroup -g 10001 -S caddy && adduser -u 10001 -S -G caddy -H -s /sbin/nologin caddy \
 && mkdir -p /data /config /srv/www && chown -R caddy:caddy /data /config
COPY --from=spa /web/dist/ /srv/www/
# Windows app installer and desktop.json, when built (make desktop); only .gitkeep otherwise.
COPY desktop/dist/ /srv/www/downloads/
COPY deploy/caddy/Caddyfile /etc/caddy/Caddyfile
COPY deploy/caddy/common.caddy /etc/caddy/common.caddy
COPY deploy/caddy/modes/ /etc/caddy/modes/
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md /usr/share/licenses/easyftp/
LABEL org.opencontainers.image.title="EasyFTP web" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.source="https://github.com/paulmataruso/EasyFTP"
USER 10001:10001
EXPOSE 80 443
CMD ["caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"]
