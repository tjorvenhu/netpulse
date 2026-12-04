#!/usr/bin/env bash
# Builds the agent twice and compares the SHA-256 of every build.
#
# The two builds use copies of the source at two different paths and two
# empty build caches, so a path, a cache entry or the time of the build that
# ends up in the binary makes the check fail. The flags are those of the
# release workflow: CGO_ENABLED=0, -trimpath, -buildvcs=false, the same
# -ldflags with fixed values.
#
#   .github/scripts/reproducible-agent.sh                 linux/amd64 linux/arm64 linux/arm windows/amd64 windows/arm64
#   TARGETS="linux/amd64" .github/scripts/reproducible-agent.sh
#
# Go writes no timestamps into a binary, so SOURCE_DATE_EPOCH does not change
# the result. It is set anyway, for tools that read it.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
targets="${TARGETS:-linux/amd64 linux/arm64 linux/arm windows/amd64 windows/arm64}"
ldflags="-s -w -X main.version=0.0.0-repro -X main.commit=0000000 -X main.releaseKeys=${REPRO_RELEASE_KEYS:-} -X main.updateHosts=github.com"

export CGO_ENABLED=0 GOWORK=off GOFLAGS=-mod=readonly GOTOOLCHAIN=local
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git -C "$root" log -1 --format=%ct 2>/dev/null || echo 0)}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

build() {
  local dir="$1"
  mkdir -p "$dir/out"
  cp -R "$root/protocol" "$root/agent" "$dir/"
  for target in $targets; do
    local os="${target%/*}" arch="${target#*/}"
    (cd "$dir/agent" && GOOS="$os" GOARCH="$arch" GOCACHE="$dir/cache" \
      go build -trimpath -buildvcs=false -ldflags "$ldflags" \
      -o "$dir/out/netpulse-agent-$os-$arch" ./cmd/netpulse-agent)
  done
  (cd "$dir/out" && sha256sum netpulse-agent-* | sort -k 2)
}

go version
first="$(build "$work/first-build")"
second="$(build "$work/a/second/build/at/another/path")"
echo "$first"
if [ "$first" != "$second" ]; then
  echo "The agent builds differ:" >&2
  diff <(echo "$first") <(echo "$second") >&2 || true
  exit 1
fi
echo "Reproducible: both builds have the same SHA-256 for $targets."
