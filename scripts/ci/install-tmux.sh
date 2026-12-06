#!/usr/bin/env bash
set -euo pipefail

case "$(uname -s)" in
  Linux)
    sudo apt-get update
    sudo apt-get install -y tmux
    ;;
  Darwin) brew install tmux ;;
  *) printf 'Unsupported runner for tmux\n' >&2; exit 1 ;;
esac
