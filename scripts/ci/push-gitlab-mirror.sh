#!/usr/bin/env bash
# Push the checked-out commit to main, or a release tag, on the read-only copy
# of this repository on GitLab. Never forces: a copy that has commits of its
# own makes this fail, and a person decides.
#
#   GITLAB_MIRROR_KEY  private half of the copy's deploy key
#
# usage: push-gitlab-mirror.sh <refs/heads/main | refs/tags/vX.Y.Z>
set -euo pipefail

ref="${1:?usage: push-gitlab-mirror.sh <ref>}"
case "$ref" in
  refs/heads/main | refs/tags/v[0-9]*) ;;
  *) echo "only main and release tags are copied, got $ref" >&2; exit 2 ;;
esac
[ -n "${GITLAB_MIRROR_KEY:-}" ] || { echo "GITLAB_MIRROR_KEY is not set: the copy on GitLab was not updated" >&2; exit 1; }

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
(umask 077 && printf '%s\n' "$GITLAB_MIRROR_KEY" >"$dir/key")
# GitLab.com's published host key: docs.gitlab.com/user/gitlab_com/#ssh-known_hosts-entries
echo 'gitlab.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAfuCHKVTjquxvt6CM6tdG4SLp1Btn/nOeHHE5UOzRdf' >"$dir/known_hosts"
export GIT_SSH_COMMAND="ssh -i $dir/key -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$dir/known_hosts"

target="${TOGO_MIRROR_URL:-git@gitlab.com:gettogo/togo.git}"
if [ "$ref" = refs/heads/main ]; then
  git push "$target" "HEAD:$ref"
else
  git push "$target" "$ref:$ref"
fi
