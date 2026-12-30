# Third-party notices

EasyFTP is licensed under AGPL-3.0-only (see `LICENSE`). It includes, or runs alongside, the components below. Regenerate the machine-readable inventory with `scripts/sbom.sh` (CycloneDX, both images). See also `NOTICE` for the SFTPGo additional terms.

## SFTPGo 2.7.6 (separate container, unmodified)

AGPL-3.0-only with additional terms under sections 7.3(b) and 13.1, by Nicola Murino and contributors. SFTPGo is a trademark of Nicola Murino; EasyFTP is not affiliated with, endorsed by or sponsored by the SFTPGo project. Corresponding Source: https://github.com/drakkan/sftpgo/tree/v2.7.6

## OnlyOffice Document Server 10.0.0.1 (separate container, unmodified)

GNU AGPL v3, by Ascensio System SIA. Runs as the `documentserver` service for in-browser Office editing and file conversion; EasyFTP talks to it only over its HTTP API and loads its editor script in the browser from that server. ONLYOFFICE is a trademark of Ascensio System SIA; EasyFTP is not affiliated with, endorsed by or sponsored by it. The image bundles further third-party components under their own licences (see the image). Corresponding Source: https://github.com/ONLYOFFICE/DocumentServer

## CAD converter sidecar (`easyftp-cadconvert` image, separate container)

EasyFTP's own `cadconvert` server (AGPL-3.0-only) runs these as separate programs on the drawings it is given; nothing is linked into the `easyftp` binary.

| Component | Licence | Notes |
|---|---|---|
| GNU LibreDWG 0.15 (`dwg2dxf`), Copyright Free Software Foundation, Inc. | GPL-3.0-or-later | built unmodified from the release tarball. The licence is in the image at `/usr/share/licenses/libredwg/` and the Corresponding Source at `/usr/src/libredwg/libredwg-source.tar.xz` (see `deploy/cadconvert/SOURCE.txt`). Upstream: https://www.gnu.org/software/libredwg/ |
| GDAL 3.10 (`ogr2ogr`, Alpine `gdal-tools`) | MIT, and others for bundled parts | unmodified Alpine package; its dependencies (PROJ, GEOS, SQLite, OpenBLAS and more) are permissively licensed or LGPL. Source from Alpine and https://github.com/OSGeo/gdal |
| Alpine Linux base packages | MIT, GPL-2.0-only (busybox, apk-tools), others | as above |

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
| Liberation Sans 2 (text in DXF previews) | SIL Open Font License 1.1 | `web/src/assets/fonts/OFL-LiberationSans.txt` (served at `/licenses/liberation-sans/`) |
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
| github.com/richardlehane/mscfb (Revit file information) | Apache-2.0 |
| github.com/richardlehane/msoleps | Apache-2.0 |
| github.com/signintech/gopdf | MIT |
| github.com/spf13/cobra | Apache-2.0 |
| github.com/spf13/pflag | BSD-3-Clause |
| go.uber.org/multierr | MIT |
| golang.org/x/crypto, image, sync, sys, text | BSD-3-Clause |
| Go standard library | BSD-3-Clause |

## CAD, 3D and BIM viewers (web build)

Licence texts are served with the app under `/licenses/`.

| Component | Licence | Notes |
|---|---|---|
| occt-import-js 0.0.23, with Open CASCADE Technology (STEP, IGES) | LGPL-2.1 (OCCT: with the Open CASCADE exception) | separate `.wasm` in `/assets/cad-wasm/`; the JavaScript loader is modified at build time to remove run-time code generation (`web/vite.cad.js`). Source: https://github.com/kovacsv/occt-import-js/tree/0.0.23 |
| web-ifc 0.0.81 (IFC) | MPL-2.0 | unmodified. Source: https://github.com/ThatOpen/engine_web-ifc |
| dxf-viewer 1.0.51 (DXF) | MPL-2.0 | unmodified. Source: https://github.com/vagran/dxf-viewer |
| dwf-viewer 0.6.9 (DWF, DWFx) | AGPL-3.0-only | unmodified. Source: https://github.com/flyfish-dev/dwf-viewer |
| three.js 0.186 (rendering, STL and OBJ loaders) | MIT | |
| earcut 3.3.0 (used by dxf-viewer) | ISC | |
| loglevel 1.9.2 (used by dxf-viewer) | MIT | |
| opentype.js 1.3.4 (used by dxf-viewer) | MIT | |
| tiny-inflate 1.0.3 (used by opentype.js) | MIT | |
| string.prototype.codepointat 0.2.1 (used by opentype.js) | MIT | |

## npm production dependencies (web bundle, from `license-checker --production`)

MIT: react, react-dom, scheduler, @tanstack/* (history, query-core, react-query, react-router, react-store, router-core, store), openapi-fetch, openapi-typescript-helpers, tus-js-client and its dependencies (buffer-from, combine-errors, is-stream, js-base64, lodash.* helpers, proper-lockfile, querystringify, requires-port, retry, url-parse), cookie-es, csstype, seroval, seroval-plugins, use-sync-external-store.
ISC: custom-error-instance, signal-exit. BlueOak-1.0.0: graceful-fs. Unlicense: isbot.
Apache-2.0: pdfjs-dist (pdf.js, Copyright Mozilla Foundation).

All are compatible with AGPL-3.0-only. Full licence texts are in each package under `node_modules` and in the Go module cache; the image SBOMs reference them.
