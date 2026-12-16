<p align="center">
  <img src="assets/loom-logo.svg" alt="Loom" width="280" />
</p>

# loom

Loom – A lightweight, transparent database proxy that weaves together connection pooling, query observability, read/write splitting, and caching into a single secure binary.

## Optional result cache

Result caching is off by default and requires an explicit table or pattern allowlist. It is TTL-based, **not** write-invalidated: an `UPDATE`, `INSERT`, or `DELETE` leaves cached reads in place until their insertion TTL expires or a capacity eviction removes them. Reads inside an open or failed transaction always use their pinned backend. See `config.example.yml` for the available settings.

## Optional signed webhooks

Webhooks notify destinations about slow or anomalous queries, backend outages, and accepted configuration reloads. Delivery uses bounded queues, capped retries with exponential backoff, and HMAC-SHA256 signatures (`X-Loom-Timestamp` + `.` + body). It is best-effort, disabled by default, and signing keys are read from environment variables by name.

## Embedded dashboard

With the admin listener enabled, Loom serves a bundled dashboard at `/` showing query throughput, backend latency and pool health, plus recent query inspection. The dashboard talks only to the authenticated admin API, and the access token stays in browser memory. The Queries view streams new executions over an authenticated WebSocket with a bounded rolling buffer, pause/resume, and virtualized rows.

## Benchmarking

The native `loom bench` command compares direct PostgreSQL and through-Loom latency and throughput with bounded concurrent workers. Credentials are read from an environment variable such as `LOOM_BENCH_DSN`; run `loom bench -help` for all flags and defaults.
