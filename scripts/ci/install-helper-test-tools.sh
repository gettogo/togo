#!/usr/bin/env bash
set -euo pipefail

case "$(uname -s)" in
  Linux)
    sudo apt-get update
    sudo apt-get install -y tmux lsof sqlite3
    ;;
  Darwin)
    # brew can exit non-zero when a dependency's post-install step fails on
    # the runner image although tmux itself installed. What matters is that
    # tmux runs.
    brew install tmux || true
    tmux -V
    ;;
  *) printf 'Unsupported runner for helper tests\n' >&2; exit 1 ;;
esac
