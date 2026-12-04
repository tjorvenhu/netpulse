#!/usr/bin/env bash
# Builds container images twice without layer cache and compares the bytes of
# the two OCI layouts.
#
# Time stamps come from SOURCE_DATE_EPOCH (the time of the last commit):
# BuildKit uses it for the image configuration and, with rewrite-timestamp,
# for the files in the layers. Attestations (SBOM, provenance) are left out:
# they record the build itself and differ by design. The release workflow
# sets the same time stamps, so a rebuild from the tag with the same build
# arguments and labels (VERSION, the labels of docker/metadata-action) gives
# the image manifests it pushed.
#
# The images of website and operations center are not reproducible: Next.js
# writes a random build ID and a random key for Server Actions into every
# build. A key derived from the public source would protect nothing, so they
# stay random and the supply-chain workflow checks agent and server only.
#
# Cache mounts (Go modules, Go build cache) survive --no-cache. That the Go
# binaries themselves are reproducible with empty caches is checked by
# reproducible-agent.sh.
#
#   .github/scripts/reproducible-images.sh
#   IMAGES="agent/Dockerfile" PLATFORM=linux/arm64 .github/scripts/reproducible-images.sh
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
images="${IMAGES:-agent/Dockerfile backend/Dockerfile}"
platform="${PLATFORM:-linux/amd64}"
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git -C "$root" log -1 --format=%ct 2>/dev/null || echo 0)}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failed=0
for dockerfile in $images; do
  for run in 1 2; do
    docker buildx build --quiet --no-cache --platform "$platform" \
      --provenance=false --sbom=false \
      --build-arg VERSION=0.0.0-repro --build-arg COMMIT=0000000 \
      --output "type=oci,dest=$work/$run.tar,rewrite-timestamp=true" \
      -f "$root/$dockerfile" "$root" >/dev/null
  done
  first="$(sha256sum <"$work/1.tar" | cut -d' ' -f1)"
  second="$(sha256sum <"$work/2.tar" | cut -d' ' -f1)"
  if [ "$first" = "$second" ]; then
    echo "reproducible: $dockerfile ($platform) $first"
  else
    echo "DIFFERENT: $dockerfile ($platform) $first $second"
    failed=1
  fi
done
exit "$failed"
