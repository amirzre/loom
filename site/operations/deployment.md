---
title: Deployment
description: Run Loom in containers or directly, wire readiness and shutdown, and manage configuration changes.
---

# Deployment

Loom is a single static binary with embedded dashboard assets. It can run
directly on a host, under a process supervisor, or in a minimal container image.

## Container image

The root `Dockerfile` builds a non-root `scratch` image:

```sh
docker build -t loom:local .
```

Runtime properties:

- Static binary, `CGO_ENABLED=0`
- Runs as UID/GID `65532`
- No shell, package manager, compiler, source, config, or credentials included
- Exposes SQL port `5433`
- Default command: `loom run -config /etc/loom/config.yaml`
- Healthcheck: `loom readiness -config /etc/loom/config.yaml -timeout 2s`

Mount configuration read-only and provide secrets via environment:

```sh
docker run --rm --read-only \
  -p 5433:5433 \
  -p 8080:8080 \
  -v "$PWD/config.yaml:/etc/loom/config.yaml:ro" \
  -v "$PWD/tls:/etc/loom/tls:ro" \
  --env-file .env \
  loom:local
```

### Read-only filesystem

Loom writes no runtime files. The container can run with `--read-only` and a
read-only bind mount for configuration and TLS material. Ensure the mounted
config path matches the path in `docker run` and the readiness command.

## Readiness

Use `loom readiness` as an exec probe in orchestrators:

```sh
loom readiness -config /etc/loom/config.yaml -timeout 2s
```

Why an exec probe instead of a TCP check:

- Dialing the SQL listener only proves the process is accepting connections.
- `readiness` performs real database authentication (PostgreSQL for the current
  adapter) and `SELECT 1` against the configured primary, including the
  configured TLS policy.
- Failures do not leak configuration values or driver errors.

The probe budget is bounded to `1ms–30s`; the default is `2s`.

## Liveness and signals

- `SIGTERM`/`SIGINT` trigger graceful server shutdown with a
  `proxy.shutdown_timeout` drain window (effective default `30s`). A second
  signal forces immediate shutdown.
- `SIGHUP` reloads reloadable configuration fields on Linux/macOS. Windows
  requires a restart for configuration changes.
- The admin `/healthz` endpoint is a lightweight liveness response and does not
  check backend database connectivity.

Use `readiness` for traffic admission and `/healthz` only as a process liveness
signal if needed.

## Configuration updates

- **Reloadable:** `log.level`, `pool.max_size`, `routing.no_healthy_replicas`,
  `routing.read_after_write` via SIGHUP.
- **Restart required:** listener addresses, backends, TLS material, admin,
  webhooks, cache, queries, proxy timeouts, and `log.format`.

ConfigMap or bind-mounted file updates do not signal the process. Send `SIGHUP`
explicitly or roll out a new process.

## Logging

Configure structured output:

```yaml
log:
  level: info
  format: json
```

- Use `json` in production for log aggregators and `text` for local development.
- Query text and parameters are never logged above `debug`; even at `debug`,
  secrets are redacted structurally.
- Never rely on logs for durable query audit history; use the bounded dashboard
  or external query tooling.

## Resource sizing

Size the pool and waiters deliberately:

```yaml
pool:
  max_size: 20
  max_wait: "2s"
  max_waiters: 64
```

Remember:

- `max_size` bounds established plus dialing connections.
- `max_waiters` bounds queued callers.
- `queries.history_size`, `cache.max_entries`, `cache.max_bytes`, and webhook
  queues cap memory use.

## Health and monitoring

- Scrape `/metrics` on the authenticated admin listener.
- Alert on pool exhaustion, backend unhealthy, TLS handshake failures, slow or
  anomalous query spikes, and dropped webhook deliveries.
- Use the [Dashboard](/guide/dashboard) for interactive inspection.

## Local development reference

`docker compose up -d --wait postgres` starts the disposable PostgreSQL 18
database. `deploy/replica-sim-init.sql` is available for routing fixture setup.
Production deployments should use real database instances with explicit TLS
and monitoring.
