#!/usr/bin/env bash
set -euo pipefail

if [ "$(uname -s)" = Linux ] && command -v minisign >/dev/null; then
  echo "minisign is installed; the OpenSSL verification path would not run" >&2
  exit 1
fi
exec make install-test
