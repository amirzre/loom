#!/bin/sh
# Fail closed before publication. No network calls, tag mutation or shell eval.
set -eu

if [ "${GITHUB_EVENT_NAME:-}" != push ] || [ "${GITHUB_REF_TYPE:-}" != tag ]; then
  printf 'Release requires a version-tag push\n' >&2
  exit 1
fi

tag=${GITHUB_REF_NAME:-}
python3 "$(dirname -- "$0")/release-tags.py" validate "$tag"

if ! tag_commit=$(git rev-parse --verify --end-of-options "refs/tags/${tag}^{commit}" 2>/dev/null); then
  printf 'Release tag does not exist in the checkout\n' >&2
  exit 1
fi

if [ "$tag_commit" != "$(git rev-parse HEAD)" ]; then
  printf 'Release tag does not match the checked-out commit\n' >&2
  exit 1
fi

if ! git show-ref --verify --quiet refs/remotes/origin/main; then
  printf 'Release origin/main is unavailable; fetch full branch history\n' >&2
  exit 1
fi

if ! git merge-base --is-ancestor "$tag_commit" refs/remotes/origin/main; then
  printf 'Release tag commit must belong to origin/main\n' >&2
  exit 1
fi

printf 'Release guard passed for %s\n' "$tag"
