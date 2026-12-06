#!/usr/bin/env bash
# Install the release matching helper/go.mod on the Apple silicon runner.
set -euo pipefail

version=go1.26.10
sha256=0b5183492292ada170f9b561a834863808dd02edba599e4ad0e89899330020b3
toolchain=$(awk '$1 == "toolchain" { print $2 }' helper/go.mod)
if [ "$version" != "$toolchain" ]; then
  printf 'Update the macOS archive pin for Go toolchain %s\n' "$toolchain" >&2
  exit 1
fi

install_dir=$(mktemp -d "${TMPDIR:-/tmp}/togo-ci-go.XXXXXX")
archive="$install_dir/go.tar.gz"
trap 'rm -f "$archive"' EXIT
curl --fail --silent --show-error --location --retry 3 \
  "https://go.dev/dl/$version.darwin-arm64.tar.gz" --output "$archive"
printf '%s  %s\n' "$sha256" "$archive" | shasum -a 256 --check
tar -xzf "$archive" -C "$install_dir"
printf 'export PATH="%s/go/bin:$PATH"\n' "$install_dir" >>"${BASH_ENV:?CircleCI must set BASH_ENV}"
"$install_dir/go/bin/go" version
