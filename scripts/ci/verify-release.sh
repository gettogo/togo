#!/usr/bin/env bash
# Rebuild a published release from the checked-out tag and compare the result
# with what was released. Publishes nothing. Run it from inside a clean checkout
# of the tag: the release build refuses a dirty working tree. The script itself
# may live in another checkout, so a tag older than the script can be verified.
#
#   TOGO_RELEASE_HOSTS  space-separated hosts to download from, first that has
#                       the release wins (default: releases.togoapp.dev, then
#                       GitHub releases)
#
# usage: verify-release.sh <tag>
set -euo pipefail

tag="${1:?usage: verify-release.sh <tag>}"
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || { echo "tag must look like v1.2.3, got $tag" >&2; exit 2; }
version="${tag#v}"
hosts="${TOGO_RELEASE_HOSTS:-https://releases.togoapp.dev https://github.com/gettogo/togo/releases}"
repo="$(git rev-parse --show-toplevel)"
work="$(mktemp -d "${TMPDIR:-/tmp}/togo-verify.XXXXXX")"
trap 'rm -rf "$work"' EXIT

# Tool and output live outside the checkout, which must stay clean.
(cd "$repo/helper" && go build -o "$work/togo-release" ./cmd/togo-release)
(cd "$repo" && "$work/togo-release" build --version "$tag" --out "$work/rebuilt")

assets=(BUILDINFO.json "togo_${version}_linux_amd64.tar.gz" "togo_${version}_linux_arm64.tar.gz")
fetch() {
  local host="$1" name
  rm -rf "$work/released"
  mkdir "$work/released"
  # With a token, gh also reaches a release anonymous downloads cannot.
  if [[ "$host" == https://github.com/* ]] && [ -n "${GH_TOKEN:-}" ] && command -v gh >/dev/null; then
    local slug="${host#https://github.com/}" patterns=()
    for name in "${assets[@]}"; do patterns+=(--pattern "$name"); done
    gh release download "$tag" --repo "${slug%/releases}" --dir "$work/released" "${patterns[@]}"
    return
  fi
  for name in "${assets[@]}"; do
    curl --fail --silent --show-error --location --proto '=https' --retry 3 --max-time 300 \
      "$host/download/$tag/$name" --output "$work/released/$name" || return 1
  done
}
from=""
for host in $hosts; do
  if fetch "$host"; then from="$host"; break; fi
  echo "$host does not have $tag, trying the next host" >&2
done
[ -n "$from" ] || { echo "no host has $tag" >&2; exit 1; }
echo "comparing with $from"

status=0
for arch in amd64 arm64; do
  name="togo_${version}_linux_${arch}.tar.gz"
  if ! cmp "$work/rebuilt/$name" "$work/released/$name"; then
    echo "$name differs from the rebuild" >&2
    status=1
  fi
done
# Pre-sign hashes of every binary, darwin included.
if ! diff <(jq -S .binaries "$work/rebuilt/BUILDINFO.json") <(jq -S .binaries "$work/released/BUILDINFO.json"); then
  echo "BUILDINFO binary hashes differ from the rebuild" >&2
  status=1
fi
for key in version commit goVersion; do
  a="$(jq -r ".$key" "$work/rebuilt/BUILDINFO.json")"
  b="$(jq -r ".$key" "$work/released/BUILDINFO.json")"
  if [ "$a" != "$b" ]; then
    echo "BUILDINFO $key differs: rebuilt $a, released $b" >&2
    status=1
  fi
done
[ "$status" = 0 ] && echo "$tag matches the rebuild"
exit "$status"
