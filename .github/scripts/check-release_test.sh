#!/bin/sh
# Exercise the actual checker in disposable Git repositories; never tag this repo.
set -eu

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
checker="$repo_root/.github/scripts/check-release.sh"
fixture=$(mktemp -d "${TMPDIR:-/tmp}/loom-release-test.XXXXXXXX")
trap 'rm -rf "$fixture"' EXIT HUP INT TERM

git -C "$fixture" init -q -b main
git -C "$fixture" config user.name 'Loom release test'
git -C "$fixture" config user.email 'release-test@example.invalid'
git -C "$fixture" config commit.gpgsign false

printf 'initial\n' > "$fixture/source"
git -C "$fixture" add source
git -C "$fixture" commit -qm 'feat: initial version'
git -C "$fixture" update-ref refs/remotes/origin/main HEAD

run_guard() {
  (cd "$fixture" && GITHUB_EVENT_NAME=push GITHUB_REF_TYPE=tag GITHUB_REF_NAME="$1" sh "$checker")
}

reject() {
  if run_guard "$1" >"$fixture/result" 2>&1; then
    printf 'Unexpected acceptance: %s\n' "$1" >&2
    exit 1
  fi
  if ! grep -F "$2" "$fixture/result" >/dev/null; then
    cat "$fixture/result" >&2
    exit 1
  fi
}

for tag in v0.1.0 v1.2.3 v1.2.3-rc.1 v2.0.0-alpha.0+build.001 v2.0.0+001; do
  git -C "$fixture" tag "$tag"
  run_guard "$tag"
done

for tag in '' 1.2.3 V1.2.3 v1 v01.2.3 v1.02.3 v1.2.03 v1.2.3-01 v1.2.3-rc..1 v1.2.3- v1.2.3+ 'v1.2.3;false'; do
  reject "$tag" 'invalid semantic version tag'
done

git -C "$fixture" switch -q --detach HEAD
run_guard v1.2.3
git -C "$fixture" switch -q main
reject v99.0.0 'tag does not exist'

if (cd "$fixture" && GITHUB_EVENT_NAME=workflow_dispatch GITHUB_REF_TYPE=tag GITHUB_REF_NAME=v1.2.3 sh "$checker") >"$fixture/result" 2>&1; then
  printf 'Non-push event was accepted\n' >&2
  exit 1
fi
grep -F 'requires a version-tag push' "$fixture/result" >/dev/null

git -C "$fixture" switch -qc unmerged
printf 'outside main\n' >> "$fixture/source"
git -C "$fixture" commit -qam 'feat: unmerged work'
git -C "$fixture" tag v9.0.0
reject v9.0.0 'must belong to origin/main'
git -C "$fixture" switch -q main
reject v9.0.0 'checked-out commit'
git -C "$fixture" update-ref -d refs/remotes/origin/main
reject v1.2.3 'origin/main is unavailable'

printf 'PASS: first release, stable/prerelease/build tags, malformed versions, event, ancestry, checkout and missing-main guards\n'
