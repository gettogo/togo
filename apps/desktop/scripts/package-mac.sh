#!/bin/sh
# Builds Togo Preview.app for this Mac's architecture and signs it ad hoc.
# No notarisation, no updater, nothing uploaded. Needs pnpm and a Rust
# toolchain on PATH. Prints the path of the finished app.
#
#   scripts/package-mac.sh [existing folder to copy the app into]
set -eu

[ "$(uname -s)" = Darwin ] || { echo "This script builds the Mac app." >&2; exit 1; }
case "$(uname -m)" in
  arm64) target=aarch64-apple-darwin ;;
  x86_64) target=x86_64-apple-darwin ;;
  *) echo "Unknown Mac architecture: $(uname -m)" >&2; exit 1 ;;
esac

here=$(cd "$(dirname "$0")/.." && pwd)
cd "$here"

pnpm install --frozen-lockfile
# The build runs the window's own build first (beforeBuildCommand).
pnpm exec tauri build --target "$target" --bundles app --ci

target_dir=${CARGO_TARGET_DIR:-$here/src-tauri/target}
app="$target_dir/$target/release/bundle/macos/Togo Preview.app"
[ -d "$app" ] || { echo "No app at $app" >&2; exit 1; }

# The bundler signs with the identity "-" from tauri.conf.json; check it.
codesign --verify --deep --strict "$app"
codesign -dv "$app" 2>&1 | grep -q 'Signature=adhoc' || {
  echo "The app is not signed ad hoc." >&2
  exit 1
}

# The window must carry only the native port, never the sample. The
# binary holds dist compressed, so look at dist itself.
if grep -rqF 'autoplay' "$here/dist"; then
  echo "The sample is inside the app." >&2
  exit 1
fi

if [ $# -gt 0 ]; then
  # Creating it could write into the signed app.
  [ -d "$1" ] || { echo "No such folder: $1" >&2; exit 1; }
  # Compare real paths before removing anything: the build's own folder,
  # reached by any route, already holds the signed app.
  out=$(cd "$1" && pwd -P)
  built=$(cd "$app" && pwd -P)
  case "$out/" in
    "$built"/*) echo "The output folder is inside the app." >&2; exit 1 ;;
  esac
  if [ "$out/Togo Preview.app" != "$built" ]; then
    rm -rf "$out/Togo Preview.app"
    ditto "$app" "$out/Togo Preview.app"
  fi
  app="$out/Togo Preview.app"
fi
echo "$app"
