#!/usr/bin/env bash
# Check non-merge commits introduced between a base and a head.
# OWNER_EMAIL preserves the optional owner exemption used by the PR check.
set -euo pipefail

base=$(git rev-parse --verify "${1:?base ref is required}^{commit}")
head=$(git rev-parse --verify "${2:?head ref is required}^{commit}")
commits=$(git rev-list --no-merges "$base..$head")

missing=0
for sha in $commits; do
  author=$(git show -s --format=%ae "$sha")
  if [ -n "${OWNER_EMAIL:-}" ] && [ "$author" = "$OWNER_EMAIL" ]; then
    continue
  fi
  body=$(git show -s --format=%B "$sha")
  if ! grep -qE '^Signed-off-by: .+ <.+>$' <<<"$body"; then
    printf '%s by %s has no Signed-off-by line (use git commit -s)\n' "$sha" "$author" >&2
    missing=1
  fi
done
exit "$missing"
