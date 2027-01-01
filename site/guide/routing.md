---
title: Routing & health
description: Route reads and writes across named primary and replica targets with health probes and fallback policies.
---

# Routing & health

Multi-target routing requires pooling and a `backends` list. Each target has a
unique name, a role, and a database DSN (a PostgreSQL URL for the current
adapter) that shares the same database identity family.

```yaml
listen: "127.0.0.1:5433"

backends:
  - name: main
    role: primary
    dsn: "${LOOM_PRIMARY_DSN}"
  - name: read1
    role: replica
    dsn: "${LOOM_REPLICA_DSN}"

pool:
  enabled: true

routing:
  no_healthy_replicas: "primary"
  read_after_write: "primary_until_disconnect"

health:
  interval: "1s"
  timeout: "500ms"
  recovery_successes: 2
```

## Target constraints

`backends` is validated as one unit:

- Requires `pool.enabled: true` and excludes `backend.dsn`.
- At most 16 targets.
- Names must match lowercase identifier rules, be unique, and use bounded metric
  labels.
- Each role is `primary` or `replica`, with exactly one primary.
- All targets must use the same database and user identity.
- Addresses must be unique and every target must use the same database path.
- DSNs may not override identity or address through query parameters.

## Read/write classification

Loom classifies each statement conservatively:

- `SELECT`-style statements without writes are read candidates when a transaction
  is not pinned and routing policy allows replicas.
- Writes, transactions, and unknown statements stay on the primary.
- Once a transaction starts, the client remains pinned to its chosen backend
  until the transaction ends.

Query classification also feeds `loom_query_total{type,outcome}` and the bounded
query latency histograms when routing or caching is enabled.

## Routing policies

### `routing.no_healthy_replicas`

| Value | Behavior |
| --- | --- |
| `primary` (default) | If no replica is healthy, send eligible reads to the primary |
| `reject` | Return an error instead of falling back to the primary |

Rejecting rather than silently reading from the primary preserves an explicit
read-isolation expectation.

### `routing.read_after_write`

| Value | Behavior |
| --- | --- |
| `primary_until_disconnect` (default) | After a client writes, its later reads stay on the primary until it disconnects |
| `eventual` | Later reads can immediately route to replicas |

`eventual` has lower consistency: a client may observe a replica that has not
yet applied its own write.

## Health probes

Loom probes each pooled backend using real `SELECT 1` queries over existing
capacity.

| Key | Default | Validation |
| --- | --- | --- |
| `health.interval` | `1s` | `10ms` through `1m` |
| `health.timeout` | `500ms` | `1ms` through `interval` |
| `health.recovery_successes` | `2` | `1` through `10` |

Probes that cannot run because the pool is busy are skipped and do not count as
failures. A target becomes unhealthy after a failed probe and requires the
configured number of consecutive successful probes to re-enter rotation.
Health transitions publish `backend_unhealthy` webhook events.

## Replica caveat

Replica endpoints in Loom are independent database connections (PostgreSQL
instances for the current adapter) configured with the `replica` role. Loom does not manage replication, replication lag, or failover
promotion. Use real read replicas or load-balanced endpoints appropriate for
your deployment.

## Monitoring routing

- `loom_router_decisions_total{target}`
- `loom_backend_healthy`
- `loom_backend_health_check_duration_seconds`
- `/api/v1/pools` on the admin API (includes role and health snapshots)

## Next steps

- [Pooling](/guide/pooling)
- [Query insights](/guide/query-insights)
- [Dashboard](/guide/dashboard)
