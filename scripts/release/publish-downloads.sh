#!/usr/bin/env bash
# Upload a signed release in <dist> to the releases.togoapp.dev bucket (see
# downloads/), then make it the latest there. The release is verified against
# the pinned key first, so only a signed release can be uploaded. Prints the
# commands unless --run is given. --keep-latest uploads the files and leaves
# the latest version as it is, for an older release.
#
#   TOGO_OWNER_SIGNOFF  must be set and non-empty with --run
#   TOGO_DOWNLOADS_BUCKET  bucket to write to (default togo-releases)
#
# usage: publish-downloads.sh <dist> <version> [--keep-latest] [--run]
set -euo pipefail

die() { printf 'publish-downloads: %s\n' "$*" >&2; exit 1; }
usage() { printf 'usage: publish-downloads.sh <dist> <version> [--keep-latest] [--run]\n' >&2; exit 2; }

mode="dry"
set_latest=1
args=()
for arg in "$@"; do
  case "$arg" in
    --run) mode="run" ;;
    --keep-latest) set_latest=0 ;;
    -*) usage ;;
    *) args+=("$arg") ;;
  esac
done
[ "${#args[@]}" -eq 2 ] || usage
dist="${args[0]}"
version="${args[1]}"
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "version must look like v1.2.3, got $version"
[ -d "$dist" ] || die "$dist is not a directory"
dist="$(cd "$dist" && pwd)"

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
bucket="${TOGO_DOWNLOADS_BUCKET:-togo-releases}"
plain="${version#v}"

files=(SHA256SUMS SHA256SUMS.minisig BUILDINFO.json install.sh)
for target in darwin_arm64 darwin_amd64 linux_amd64 linux_arm64; do
  files+=("togo_${plain}_${target}.tar.gz")
done
for name in "${files[@]}"; do
  [ -f "$dist/$name" ] || die "$dist has no $name"
done

if [ "$mode" = "run" ]; then
  [ -n "${TOGO_OWNER_SIGNOFF:-}" ] || die "refusing to publish: TOGO_OWNER_SIGNOFF is not set"
fi

# Signature, trusted comment and every checksum, against the pinned key.
(cd "$repo/helper" && go run ./cmd/togo-release verify --version "$version" "$dist")

run() {
  if [ "$mode" = "run" ]; then
    "$@"
  else
    printf '%q ' "$@"; printf '\n'
  fi
}

cd "$repo/downloads"
# The checksum list goes last: /tag/<version> answers once it exists, so a
# release is never offered before all of its files are there.
ordered=()
for name in "${files[@]}"; do [ "$name" = SHA256SUMS ] || ordered+=("$name"); done
ordered+=(SHA256SUMS)
for name in "${ordered[@]}"; do
  run npx wrangler r2 object put "$bucket/download/$version/$name" --remote --file "$dist/$name" \
    --content-type application/octet-stream
done
if [ "$set_latest" = 1 ]; then
  latest="$(mktemp)"
  trap 'rm -f "$latest"' EXIT
  printf '%s\n' "$version" >"$latest"
  run npx wrangler r2 object put "$bucket/latest" --remote --file "$latest" --content-type text/plain
fi
