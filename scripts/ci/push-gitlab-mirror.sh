#!/usr/bin/env bash
# Push the checked-out commit to main, and every v* tag, on the read-only copy
# of this repository on GitLab. Never forces: a copy whose main has commits of
# its own, or whose tag names another commit, makes this fail, and a person
# decides.
#
#   GITLAB_MIRROR_KEY  private half of the copy's deploy key
#
# usage: push-gitlab-mirror.sh
set -euo pipefail

[ -n "${GITLAB_MIRROR_KEY:-}" ] || { echo "GITLAB_MIRROR_KEY is not set: the copy on GitLab was not updated" >&2; exit 1; }
[ -n "$(git tag --list 'v*')" ] || { echo "no release tags in this checkout: fetch them first" >&2; exit 1; }

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
(umask 077 && printf '%s\n' "$GITLAB_MIRROR_KEY" >"$dir/key")
# GitLab.com's published host key: docs.gitlab.com/user/gitlab_com/#ssh-known_hosts-entries
echo 'gitlab.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAfuCHKVTjquxvt6CM6tdG4SLp1Btn/nOeHHE5UOzRdf' >"$dir/known_hosts"
export GIT_SSH_COMMAND="ssh -i $dir/key -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$dir/known_hosts"

git push "${TOGO_MIRROR_URL:-git@gitlab.com:gettogo/togo.git}" HEAD:refs/heads/main 'refs/tags/v*:refs/tags/v*'
