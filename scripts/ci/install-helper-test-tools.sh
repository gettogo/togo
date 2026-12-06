#!/usr/bin/env bash
set -euo pipefail

case "$(uname -s)" in
  Linux)
    sudo apt-get update
    sudo apt-get install -y tmux lsof sqlite3
    ;;
  Darwin) brew install tmux ;;
  *) printf 'Unsupported runner for helper tests\n' >&2; exit 1 ;;
esac
