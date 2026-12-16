#!/bin/sh
# CI-owned single-major fixtures. Root developer Compose never pulls this matrix.
set -eu

usage() {
  printf 'Usage: test-compat.sh <14|15|16|17|18|19>\n' >&2
  exit 2
}

[ "$#" -eq 1 ] || usage
case "$1" in
  14|15|16|17|18|19) major=$1 ;;
  *) usage ;;
esac

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$repo_root"

fixture_dir=$(mktemp -d "${TMPDIR:-/tmp}/loom-compat.XXXXXXXX")
suffix=${fixture_dir##*.}
primary="loom-compat-${major}-${suffix}-primary"
replica="loom-compat-${major}-${suffix}-replica"

cleanup() {
  # -v removes only these test-owned containers' anonymous database volumes.
  docker rm -fv "$primary" "$replica" >/dev/null 2>&1 || true
  rm -rf "$fixture_dir"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' HUP TERM

export POSTGRES_PASSWORD="${LOOM_COMPAT_PASSWORD:-loom}"
export PGPASSWORD="$POSTGRES_PASSWORD"
image="postgres:${major}-alpine"

docker run -d --name "$primary" --label com.loom.fixture=compat \
  -e POSTGRES_PASSWORD -e POSTGRES_USER=loom -e POSTGRES_DB=loomdev \
  -p 127.0.0.1::5432 "$image" >"$fixture_dir/primary"
docker run -d --name "$replica" --label com.loom.fixture=compat \
  -e POSTGRES_PASSWORD -e POSTGRES_USER=loom -e POSTGRES_DB=loomdev \
  --mount "type=bind,src=$repo_root/deploy/replica-sim-init.sql,dst=/docker-entrypoint-initdb.d/99-read-only.sql,readonly" \
  -p 127.0.0.1::5432 "$image" >"$fixture_dir/replica"

for container in "$primary" "$replica"; do
  attempts=0
  until docker exec "$container" pg_isready -h 127.0.0.1 -U loom -d loomdev >/dev/null 2>&1; do
    attempts=$((attempts + 1))
    if [ "$attempts" -ge 60 ]; then
      printf 'PostgreSQL compatibility fixture did not become ready\n' >&2
      exit 1
    fi
    sleep 1
  done
done

primary_port=$(docker inspect --format '{{(index (index .NetworkSettings.Ports "5432/tcp") 0).HostPort}}' "$primary")
replica_port=$(docker inspect --format '{{(index (index .NetworkSettings.Ports "5432/tcp") 0).HostPort}}' "$replica")

export LOOM_COMPAT_MAJOR="$major"
export LOOM_TEST_POSTGRES_DSN="postgres://loom@127.0.0.1:${primary_port}/loomdev?sslmode=disable"
export LOOM_TEST_REPLICA_DSN="postgres://loom@127.0.0.1:${replica_port}/loomdev?sslmode=disable"

go test -race -count=1 -tags integration -run '^TestCompatibilityCoreScenarios$' -v ./test/integration
