<p align="center">
  <img src="assets/loom-logo.svg" alt="Loom" width="280" />
</p>

# loom

Loom is a lightweight, transparent PostgreSQL proxy that weaves connection pooling,
query observability, read/write splitting, caching, and an embedded dashboard into a
single secure binary.

Applications keep their existing PostgreSQL driver and point their connection URL
at Loom. No application code changes are required.

**Documentation:** https://amirzre.github.io/loom/

## What you can do

| Capability | What it provides |
| --- | --- |
| Query insights | Normalized query fingerprints, bounded history, slow thresholds, and per-shape latency baselines |
| Live dashboard | Overview, query inspection, and backend views; authenticated live streaming with bounded memory |
| Connection visibility | Active clients, pool capacity, backend health, opt-in transaction pooling, and conservative read routing |
| Secure transport | Client and backend TLS policies plus a separate authenticated TLS admin listener |
| Optional integrations | Prometheus metrics behind the admin listener and signed event webhooks |
| Measurable behavior | Built-in benchmark client, readiness probe, race/integration tests, and PostgreSQL 14–19 compatibility checks |

```mermaid
flowchart LR
  App[Your application / existing driver] -->|PostgreSQL protocol| Loom[Loom binary]
  Loom -->|PostgreSQL protocol| DB[(PostgreSQL)]
  Browser[Operator browser] -->|Optional authenticated dashboard| Loom
  Loom -. Optional metrics .-> Prometheus[Prometheus scraper]
```

## Install

Download a published archive from [GitHub Releases](https://github.com/amirzre/loom/releases),
verify it against `checksums.txt`, and extract the executable. Go, Node, and Docker
are unnecessary for downloaded binaries. You need access to a PostgreSQL database;
Loom does not replace the database server.

| Operating system | CPU architectures | Archive |
| --- | --- | --- |
| Linux | amd64, arm64 | tar.gz |
| macOS | amd64, arm64 | tar.gz |
| Windows | amd64, arm64 | zip, containing `loom.exe` |

Run `loom version` (or `loom.exe version`) to see version, source commit, build time,
and platform. Binaries are unsigned and macOS builds are not notarized.

To build from source, use Go 1.25 or newer from the repository root:

```sh
go build -o bin/loom ./cmd/loom
./bin/loom version
```

Tracked dashboard assets are already embedded. Node 24 is only needed when changing
`web/`. A container image can also be built from the root `Dockerfile`:

```sh
docker build -t loom:local .
```

## Five-minute local quickstart

Prerequisites: Go 1.25+ and Docker with Compose. From a clean checkout, in the
repository root:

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
p50/p95/p99 client latency. PostgreSQL authentication is relayed; pooling is off.
For an application, use the same user/database/password with host `127.0.0.1` and
port `15432`. With `psql` installed:
`psql -h 127.0.0.1 -p 15432 -U loom -d loomdev`.

The quickstart uses local plaintext deliberately. Remote deployments should
configure client and backend TLS. Override `LOOM_DEV_POSTGRES_PORT` before starting
if port 5432 is occupied. Stop the database with `docker compose stop postgres` when
finished; `docker compose down -v` deletes the local data volume.

## Configuration

Start from `config.example.yml`, copy it to `config.yaml`, and adjust as needed.
Secret values belong in environment variables referenced as `${NAME}`, and the
example file carries inline comments for every section.

Validation checks syntax, field names, and referenced files, not live connectivity.
Use `loom readiness -config config.yaml -timeout 2s` for an authenticated primary
`SELECT 1` check. SIGHUP re-reads the file; only `log.level`, `pool.max_size`, and
`routing.*` apply live, while any other difference requires a restart.

## CLI commands

- `loom run -config <path>` starts the proxy; SIGINT/SIGTERM drain connections and SIGHUP reloads config.
- `loom validate-config -config <path>` validates configuration without opening a listener.
- `loom readiness -config <path> [-timeout 2s]` exits 0 only after primary authentication and `SELECT 1`, with a 1ms–30s budget.
- `loom bench -target <host:port>` runs a bounded direct-versus-proxy latency workload; credentials come from `LOOM_BENCH_DSN`.
- `loom hash-admin-token` reads one admin token from stdin and prints its bcrypt hash.
- `loom version` prints the build version, commit, build date, Go version, and platform.

## Embedded dashboard

With the admin listener enabled, Loom serves a bundled dashboard at `/` showing
query throughput, backend latency, and pool health, plus recent query inspection.
The dashboard talks only to the authenticated admin API, and the access token stays
in browser memory. The Queries view streams new executions over an authenticated
WebSocket with a bounded rolling buffer, pause/resume, and virtualized rows.

The admin listener is disabled by default. Enabling it requires TLS certificates
(or an explicit loopback plaintext opt-out for local development) plus a bcrypt
token hash from `LOOM_ADMIN_HASH` or a mode-0600 credentials file. Prometheus
metrics are served at `/metrics` on the same authenticated listener.

The dashboard shows a bounded local diagnostic window and resets on restart; it is
not a durable audit log.

## Optional result cache

Result caching is off by default and requires an explicit table or pattern allowlist.
It is TTL-based, **not** write-invalidated: an `UPDATE`, `INSERT`, or `DELETE`
leaves cached reads in place until their insertion TTL expires or a capacity
eviction removes them. Reads inside an open or failed transaction always use their
pinned backend. Requires pooling. See `config.example.yml` for the available
settings.

## Optional signed webhooks

Webhooks notify destinations about slow or anomalous queries, backend outages, and
accepted configuration reloads. Delivery uses bounded queues, capped retries with
exponential backoff, and HMAC-SHA256 signatures (`X-Loom-Timestamp` + `.` + body).
It is best-effort, disabled by default, and signing keys are read from environment
variables by name.

## Benchmarking

The native `loom bench` command compares direct PostgreSQL and through-Loom latency
and throughput with bounded concurrent workers. Credentials are read from an
environment variable such as `LOOM_BENCH_DSN`; run `loom bench -help` for all flags
and defaults.

## Built with

| Layer | Technology |
| --- | --- |
| Proxy and CLI | Go 1.25+, standard-library networking and concurrency |
| PostgreSQL codec/client | pgx / pgproto3 |
| Admin API and live stream | Echo v5, coder/websocket, bcrypt |
| Embedded interface | Svelte 5, TypeScript, Tailwind CSS 4, Vite |
| Metrics | Prometheus client |
| Verification | Go race/integration tests, Vitest, Playwright and axe |
| Distribution | GitHub Actions, GoReleaser, static non-root Docker image |

## Consistency and deployment limits

- **SQL authentication:** default direct mode relays PostgreSQL authentication.
  Pooling currently requires an explicit SQL client-auth opt-out and one fixed DSN
  identity; use it only in isolated development. Admin authentication protects admin
  data, not SQL clients.
- **Cache consistency:** eligible cached reads can remain stale after successful
  writes until insertion TTL expires or capacity eviction occurs. Writes do not
  invalidate results. Open or failed transactions bypass cached results and stay pinned.
- **Protocol and session scope:** pooled CancelRequest is unsupported. Session
  settings and prepared SQL objects do not generally survive an autocommit lease.
  Read-only replica fixtures simulate routing; they are not streaming replication or
  a failover implementation.
- **Performance:** the extra proxy hop and safe pool reset cost work. Measure your
  workload with `loom bench`; results are workload-specific, not a universal speedup
  or latency promise.
- **Exposure and history:** dashboard and admin are disabled until configured; use
  TLS and credentials. Local query history is bounded and nonpersistent. Review
  `SECURITY.md` before choosing weaker transport or consistency settings.

Supported PostgreSQL majors 15–19 are tested by the compatibility matrix; 14 is
included as legacy/EOL evidence.

## Releases

Tagged versions are published to GitHub Releases by GoReleaser. Pushing a
`vMAJOR.MINOR.PATCH` tag builds Linux, macOS and Windows archives for amd64 and
arm64, adds SHA256 checksums, generates release notes from commits since the
previous tag, and stamps the version, commit and build date into the binary.
The Git tag is the version source; there is no version constant to edit.

## Contributing

See `CONTRIBUTING.md` for local development, test, lint, dashboard, and packaging
workflows. Report suspected vulnerabilities through `SECURITY.md`, not a public
issue with credentials or exploit details.

## License

[MIT](LICENSE) — Loom contributors.
