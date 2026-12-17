<p align="center">
  <img src="assets/loom-logo.svg" alt="Loom" width="280" />
</p>

# loom

Loom – A lightweight, transparent database proxy that weaves together connection pooling, query observability, read/write splitting, and caching into a single secure binary.

Applications keep their existing PostgreSQL driver and point their connection URL at Loom. The binary also embeds an operator dashboard, optional signed webhooks, and a latency benchmark.

## Five-minute local quickstart

Prerequisites: Go 1.25+ and Docker with Compose. Dashboard assets are already embedded in the checkout; Node 24 is only needed when changing `web/`.

From a clean checkout, in the repository root:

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

A successful benchmark reports completed `SELECT 1` operations, throughput, and p50/p95/p99 client latency. PostgreSQL authentication is relayed; pooling is off. For an application, use the same user/database/password with host `127.0.0.1` and port `15432`. With `psql` installed: `psql -h 127.0.0.1 -p 15432 -U loom -d loomdev`.

The quickstart uses local plaintext deliberately. Remote deployments should configure client and backend TLS. Override `LOOM_DEV_POSTGRES_PORT` before starting if port 5432 is occupied. Stop the database with `docker compose stop postgres` when finished; `docker compose down -v` deletes the local data volume.

## Configuration

Start from `config.example.yml`, copy it to `config.yaml`, and adjust as needed. Secret values belong in environment variables referenced as `${NAME}`, and the example file carries inline comments for every section.

Validation checks syntax, field names, and referenced files, not live connectivity. Use `loom readiness -config config.yaml -timeout 2s` for an authenticated primary `SELECT 1` check. SIGHUP re-reads the file; only `log.level`, `pool.max_size`, and `routing.*` apply live, while any other difference requires a restart.

## CLI commands

- `loom run -config <path>` starts the proxy; SIGINT/SIGTERM drain connections and SIGHUP reloads config.
- `loom validate-config -config <path>` validates configuration without opening a listener.
- `loom readiness -config <path> [-timeout 2s]` exits 0 only after primary authentication and `SELECT 1`, with a 1ms–30s budget.
- `loom bench -target <host:port>` runs a bounded direct-versus-proxy latency workload; credentials come from `LOOM_BENCH_DSN`.
- `loom hash-admin-token` reads one admin token from stdin and prints its bcrypt hash.
- `loom version` prints the build version.

## Embedded dashboard

With the admin listener enabled, Loom serves a bundled dashboard at `/` showing query throughput, backend latency and pool health, plus recent query inspection. The dashboard talks only to the authenticated admin API, and the access token stays in browser memory. The Queries view streams new executions over an authenticated WebSocket with a bounded rolling buffer, pause/resume, and virtualized rows.

The admin listener is disabled by default. Enabling it requires TLS certificates (or an explicit loopback plaintext opt-out for local development) plus a bcrypt token hash from `LOOM_ADMIN_HASH` or a mode-0600 credentials file. Prometheus metrics are served at `/metrics` on the same authenticated listener.

## Optional result cache

Result caching is off by default and requires an explicit table or pattern allowlist. It is TTL-based, **not** write-invalidated: an `UPDATE`, `INSERT`, or `DELETE` leaves cached reads in place until their insertion TTL expires or a capacity eviction removes them. Reads inside an open or failed transaction always use their pinned backend. Requires pooling. See `config.example.yml` for the available settings.

## Optional signed webhooks

Webhooks notify destinations about slow or anomalous queries, backend outages, and accepted configuration reloads. Delivery uses bounded queues, capped retries with exponential backoff, and HMAC-SHA256 signatures (`X-Loom-Timestamp` + `.` + body). It is best-effort, disabled by default, and signing keys are read from environment variables by name.

## Benchmarking

The native `loom bench` command compares direct PostgreSQL and through-Loom latency and throughput with bounded concurrent workers. Credentials are read from an environment variable such as `LOOM_BENCH_DSN`; run `loom bench -help` for all flags and defaults.

## Consistency and deployment limits

Optional cached reads can remain stale after successful writes until insertion TTL expires or capacity eviction occurs. Writes do not invalidate cached results. Open or failed transactions bypass cached results and retain their pinned backend.

Pooling currently requires an explicit SQL client-auth opt-out and one fixed DSN identity; use it only in isolated development. Admin API authentication protects admin data, not SQL clients. Default direct mode relays PostgreSQL authentication. Pooled CancelRequest is unsupported, and session settings or prepared SQL objects do not generally survive an autocommit lease. Read-only replica fixtures simulate routing; they are not streaming replication or a failover implementation.

## Releases

Tagged versions are published to GitHub Releases by GoReleaser. Pushing a
`vMAJOR.MINOR.PATCH` tag builds Linux, macOS and Windows archives for amd64 and
arm64, adds SHA256 checksums, generates release notes from commits since the
previous tag, and stamps the version, commit and build date into the binary.
The Git tag is the version source; there is no version constant to edit.

## Contributing

See `CONTRIBUTING.md` for local development, test, lint, dashboard, and packaging workflows.
