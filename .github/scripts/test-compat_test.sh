#!/bin/sh
# Invalid input must be rejected before a Docker client is even needed.
set -eu
repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
test_dir=$(mktemp -d)
trap 'rm -rf "$test_dir"' EXIT HUP INT TERM
for input in '' 13 20 '18;false' '18 19'; do
  status=0
  sh "$repo_root/.github/scripts/test-compat.sh" "$input" >"$test_dir/out" 2>&1 || status=$?
  test "$status" -eq 2
  case "$(cat "$test_dir/out")" in
    'Usage: test-compat.sh <14|15|16|17|18|19>') ;;
    *) cat "$test_dir/out" >&2; exit 1 ;;
  esac
done
printf 'PASS: unsupported and ambiguous versions rejected before fixture setup\n'
