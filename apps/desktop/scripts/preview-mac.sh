#!/bin/sh
# Opens Togo Preview on a private preview helper with stand-in jobs, and
# takes the helper, its tmux server and its folder down when the app quits.
# The installed helper and ~/.togo are never touched.
#
#   scripts/preview-mac.sh [--jobs N] [--app PATH] [--bin DIR]
#
# --jobs N   seat only the first N jobs (default: all of them)
# --app PATH the app to open (default: the one scripts/package-mac.sh built)
# --bin DIR  a folder with togo, togo-preview, pi and togo-standin already
#            built; without it they are built from this checkout with Go.
set -eu

say() { echo "preview: $*" >&2; }
die() { say "$*"; exit 1; }

jobs="" app="" bin=""
while [ $# -gt 0 ]; do
  case "$1" in
    --jobs) jobs=${2:?}; shift 2 ;;
    --app) app=${2:?}; shift 2 ;;
    --bin) bin=${2:?}; shift 2 ;;
    *) die "unknown argument: $1" ;;
  esac
done

[ "$(uname -s)" = Darwin ] || die "this script opens the Mac app"
here=$(cd "$(dirname "$0")/.." && pwd)
repo=$(cd "$here/../.." && pwd)

if [ -z "$app" ]; then
  case "$(uname -m)" in
    arm64) target=aarch64-apple-darwin ;;
    *) target=x86_64-apple-darwin ;;
  esac
  app="${CARGO_TARGET_DIR:-$here/src-tauri/target}/$target/release/bundle/macos/Togo Preview.app"
fi
[ -d "$app" ] || die "no app at $app; build it with scripts/package-mac.sh"
# A running preview would only come forward, still on its old helper.
if pgrep -f "Togo Preview.app/Contents/MacOS/" >/dev/null; then
  die "Togo Preview is already open. Quit it first."
fi

# Short, so the helper's socket path stays within the Mac limit.
work=$(mktemp -d /tmp/togo-preview-run.XXXXXX)
up=""
sandbox=""
finish() {
  trap - EXIT INT TERM HUP
  if [ -n "$up" ]; then
    kill -TERM "$up" 2>/dev/null || true
    wait "$up" 2>/dev/null || true
  fi
  if [ -n "$sandbox" ] && [ -d "$sandbox" ]; then
    "$bin/togo-preview" down --sandbox "$sandbox" >/dev/null 2>&1 || say "could not remove $sandbox"
  fi
  rm -rf "$work"
}
trap finish EXIT
trap 'exit 130' INT TERM HUP

if [ -z "$bin" ]; then
  command -v go >/dev/null || die "Go is needed to build the preview helper, or pass --bin"
  bin="$work/bin"
  say "building the preview helper"
  (cd "$repo/helper" &&
    go build -o "$bin/togo" ./cmd/togo &&
    go build -o "$bin/togo-preview" ./cmd/togo-preview &&
    go build -o "$bin/pi" ./cmd/togo/testdata/pi &&
    go build -o "$bin/togo-standin" ./cmd/togo-standin) || die "the helper did not build"
fi
[ -d "$bin" ] || die "no folder $bin"
# The helper hands these paths to its sessions, so they must be absolute.
bin=$(cd "$bin" && pwd)
for b in togo togo-preview pi togo-standin; do
  [ -x "$bin/$b" ] || die "no $b in $bin"
done

say "starting the preview helper"
set -- --togo "$bin/togo" --pi "$bin/pi" --standin "$bin/togo-standin" \
  --ready-file "$work/ready.json"
[ -n "$jobs" ] && set -- "$@" --jobs "$jobs"
"$bin/togo-preview" up "$@" >/dev/null 2>"$work/helper.log" &
up=$!

# The ready line comes once the waiting question is visible.
tries=0
until [ -s "$work/ready.json" ]; do
  if ! kill -0 "$up" 2>/dev/null; then
    cat "$work/helper.log" >&2
    die "the preview helper stopped before it was ready"
  fi
  tries=$((tries + 1))
  [ "$tries" -le 600 ] || die "the preview helper was not ready after two minutes"
  sleep 0.2
done
field() { plutil -extract "$1" raw -o - "$work/ready.json"; }
sandbox=$(field sandbox)
home=$(field togo_home)

say "opening Togo Preview; quit it to take everything down"
open -W "$app" --args --preview-home "$home"
say "the app has quit; taking the preview helper down"
