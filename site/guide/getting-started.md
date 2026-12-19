---
title: Getting started
description: Run Loom against a disposable database and benchmark a real query through it.
---

# Getting started

This quickstart uses the current PostgreSQL adapter and runs Loom against the
repository's disposable PostgreSQL 18 Compose database. It validates the
configuration, checks readiness, sends real traffic through the proxy, and shuts
down cleanly.

## Prerequisites

- Go 1.25 or newer
- Docker with Compose v2
- The Loom repository checked out locally

Dashboard assets are already embedded in the checkout. Node 24 is needed only
when changing the `web/` dashboard source.

## Quickstart

From the repository root:

```sh
export LOOM_DEV_POSTGRES_PORT="${LOOM_DEV_POSTGRES_PORT:-5432}"
docker compose up -d --wait postgres
go build -o bin/loom ./cmd/loom

# Public credentials for this disposable local Compose database only.
export PGPASSWORD=loom
export LOOM_BACKEND_DSN="postgres://loom@127.0.0.1:${LOOM_DEV_POSTGRES_PORT}/loomdev?sslmode=disable"

cat > config.yaml <<'YAML'
listen: "127.0.0.1:15432"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
log: {level: info, format: text}
YAML

./bin/loom validate-config -config config.yaml
./bin/loom run -config config.yaml &
LOOM_DEMO_PID=$!
./bin/loom readiness -config config.yaml
LOOM_BENCH_DSN="$LOOM_BACKEND_DSN" ./bin/loom bench \
  -target 127.0.0.1:15432 -concurrency 1 -warmup 0 -duration 1s

kill -TERM "$LOOM_DEMO_PID"
wait "$LOOM_DEMO_PID"
```

A successful benchmark reports completed `SELECT 1` operations, throughput, and
p50/p95/p99 client latency.

## Connect an application or `psql`

For an application, use the same user, database, and password, but point the
host and port at Loom:

- Host: `127.0.0.1`
- Port: `15432`
- User: `loom`
- Database: `loomdev`

With `psql` installed:

```sh
psql -h 127.0.0.1 -p 15432 -U loom -d loomdev
```

PostgreSQL authentication is relayed in default direct mode. Loom does not
terminate or store database credentials.

## What each command does

| Command | Purpose |
| --- | --- |
| `loom validate-config` | Checks YAML syntax, field names, environment references, and validation rules |
| `loom run` | Starts the proxy listener and optional admin listener |
| `loom readiness` | Authenticates to the configured primary and runs `SELECT 1` |
| `loom bench` | Measures direct or proxied query latency with bounded workers |

## Local plaintext is deliberate

The quickstart uses explicit local plaintext for both the SQL listener and the
backend DSN. Remote deployments should configure:

- [Client and backend TLS](/guide/tls) for SQL traffic
- Authenticated TLS for the [dashboard and admin API](/guide/dashboard)

## Cleanup

Stop the database with:

```sh
docker compose stop postgres
```

Use `docker compose down -v` only if you want to delete the local data volume.

## Troubleshooting

If port 5432 is already occupied, export a different port before starting
Compose:

```sh
export LOOM_DEV_POSTGRES_PORT=15433
```

The quickstart uses port 15432 for Loom to avoid colliding with an optional
replica fixture on port 5433.

If `readiness` fails, verify that `LOOM_BACKEND_DSN` is set, the database is
healthy, and the config file is valid. Readiness logs deliberately omit
credentials and driver details.

## Next steps

- Add the [embedded dashboard](/guide/dashboard) to inspect queries live.
- Review the [configuration reference](/reference/configuration) for all keys
  and defaults.
- Learn about [query insights](/guide/query-insights) and
  [pooling](/guide/pooling).
