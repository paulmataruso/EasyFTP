# Third-party notices

EasyFTP is licensed under AGPL-3.0-only (see `LICENSE`). It includes, or runs alongside, the components below. Regenerate the machine-readable inventory with `scripts/sbom.sh` (CycloneDX, both images). See also `NOTICE` for the SFTPGo additional terms.

## SFTPGo 2.7.6 (separate container, unmodified)

AGPL-3.0-only with additional terms under sections 7.3(b) and 13.1, by Nicola Murino and contributors. SFTPGo is a trademark of Nicola Murino; EasyFTP is not affiliated with, endorsed by or sponsored by the SFTPGo project. Corresponding Source: https://github.com/drakkan/sftpgo/tree/v2.7.6

## OnlyOffice Document Server 10.0.0.1 (separate container, unmodified)

GNU AGPL v3, by Ascensio System SIA. Runs as the `documentserver` service for in-browser Office editing and file conversion; EasyFTP talks to it only over its HTTP API and loads its editor script in the browser from that server. ONLYOFFICE is a trademark of Ascensio System SIA; EasyFTP is not affiliated with, endorsed by or sponsored by it. The image bundles further third-party components under their own licences (see the image). Corresponding Source: https://github.com/ONLYOFFICE/DocumentServer

## Container images

| Component | Licence | Notes |
|---|---|---|
| Caddy 2.x | Apache-2.0 | `easyftp-web` image |
| PostgreSQL 18 | PostgreSQL License | `postgres` service |
| ClamAV (optional, profile `av`) | GPL-2.0 | separate daemon, clamd socket protocol only |
| Alpine Linux base packages (busybox, musl, apk-tools ...) | MIT, GPL-2.0-only (busybox, apk-tools), others | base layers of the images; source from Alpine (https://git.alpinelinux.org) |

## Fonts and icons (shipped in `web/public`)

| Component | Licence | Text |
|---|---|---|
| Inter | SIL Open Font License 1.1 | `web/public/OFL-Inter.txt` |
| Lucide icons | ISC | `web/public/icons-LICENSE-lucide.txt` |
| Great Vibes (typed-signature preview on the signing page) | SIL Open Font License 1.1 | `web/src/assets/fonts/OFL-GreatVibes.txt` |
| pdf.js character maps, standard fonts, ICC profiles and image decoders (copied to `/pdfjs/` in the web build) | BSD-3-Clause, Apache-2.0, MIT, SIL OFL 1.1, others | the `LICENSE*` files beside them |

## Fonts embedded in the `easyftp` binary (PDF signing)

| Component | Licence | Text |
|---|---|---|
| Great Vibes (typed signatures), Copyright 2015 The Great Vibes Pro Project Authors | SIL Open Font License 1.1 | `internal/esign/fonts/OFL-GreatVibes.txt` |
| Go fonts (Go Regular, Go Italic, from golang.org/x/image) | BSD-3-Clause (Bigelow & Holmes) | in the module |

## Go modules (binary `easyftp`, from `go-licenses report ./cmd/...`)

| Module | Licence |
|---|---|
| github.com/apapsch/go-jsonmerge/v2 | MIT |
| github.com/google/uuid | BSD-3-Clause |
| github.com/jackc/pgpassfile, pgservicefile, pgx/v5, puddle/v2 | MIT |
| github.com/mfridman/interpolate | MIT |
| github.com/oapi-codegen/runtime | Apache-2.0 |
| github.com/pdfcpu/pdfcpu | Apache-2.0 |
| github.com/clipperhouse/uax29/v2, mattn/go-runewidth | MIT |
| github.com/hhrutter/tiff | BSD-3-Clause |
| github.com/xdg-go/stringprep | Apache-2.0 |
| go.yaml.in/yaml/v3 | MIT, Apache-2.0 |
| github.com/phpdave11/gofpdi | MIT |
| github.com/pkg/errors | BSD-2-Clause |
| github.com/pressly/goose/v3 | MIT |
| github.com/signintech/gopdf | MIT |
| github.com/spf13/cobra | Apache-2.0 |
| github.com/spf13/pflag | BSD-3-Clause |
| go.uber.org/multierr | MIT |
| golang.org/x/crypto, image, sync, sys, text | BSD-3-Clause |
| Go standard library | BSD-3-Clause |

## npm production dependencies (web bundle, from `license-checker --production`)

MIT: react, react-dom, scheduler, @tanstack/* (history, query-core, react-query, react-router, react-store, router-core, store), openapi-fetch, openapi-typescript-helpers, tus-js-client and its dependencies (buffer-from, combine-errors, is-stream, js-base64, lodash.* helpers, proper-lockfile, querystringify, requires-port, retry, url-parse), cookie-es, csstype, seroval, seroval-plugins, use-sync-external-store.
ISC: custom-error-instance, signal-exit. BlueOak-1.0.0: graceful-fs. Unlicense: isbot.
Apache-2.0: pdfjs-dist (pdf.js, Copyright Mozilla Foundation).

All are compatible with AGPL-3.0-only. Full licence texts are in each package under `node_modules` and in the Go module cache; the image SBOMs reference them.
