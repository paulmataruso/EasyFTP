#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Generate CycloneDX JSON SBOMs for the three EasyFTP images with the anchore/syft container.
# Usage: scripts/sbom.sh [OUTDIR]   (default ./sbom). Images: $APP_IMAGE (easyftp:dev), $WEB_IMAGE (easyftp-web:dev),
# $CAD_IMAGE (easyftp-cadconvert:dev).
# Needs docker and access to /var/run/docker.sock; pulls anchore/syft on first use.
set -euo pipefail
out="${1:-sbom}"
app="${APP_IMAGE:-easyftp:dev}"
web="${WEB_IMAGE:-easyftp-web:dev}"
cad="${CAD_IMAGE:-easyftp-cadconvert:dev}"
syft="${SYFT_IMAGE:-anchore/syft:latest}"
mkdir -p "$out"; out="$(cd "$out" && pwd)"
for pair in "easyftp:$app" "easyftp-web:$web" "easyftp-cadconvert:$cad"; do
  name="${pair%%:*}"; img="${pair#*:}"
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "$out":/out "$syft" \
    "$img" -q -o "cyclonedx-json=/out/$name.cdx.json"
  echo "wrote $out/$name.cdx.json ($img)"
done
