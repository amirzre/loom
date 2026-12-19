---
title: Query insights
description: Query fingerprints, latency decomposition, slow thresholds, anomaly baselines, and bounded history.
---

# Query insights

Loom observes query executions without modifying SQL or requiring application
changes. Observations feed the dashboard, admin API, Prometheus metrics, and
webhook events.

## Query fingerprints

Loom normalizes literal values into query shapes. For example:

```sql
SELECT * FROM orders WHERE id = 42
```

is observed as the fingerprint `SELECT ?`. Fingerprints identify recurring
shapes for latency baselining, slow classification, and history filtering without
storing raw literal values in metrics or logs.

For statements that cannot be parsed safely, Loom records a bounded
`<unparseable>` shape instead of guessing.

## Latency decomposition

Each query observation reports:

| Field | Meaning |
| --- | --- |
| `duration_ms` | Total observed query lifetime |
| `queue_ms` | Time waiting for a pooled backend lease |
| `backend_ms` | Backend database execution and response time |
| `client_ms` | Client request transfer and response write time |
| `baseline_samples` | Prior samples used for the current shape baseline |
| `baseline_p50_ms`, `baseline_p95_ms` | Per-shape backend duration percentiles |

Keeping phases separate matters when diagnosing latency:

- High `queue_ms` with low `backend_ms` points to pool contention.
- High `client_ms` points to client network or backpressure.
- High `backend_ms` points to database work.

Synchronous dashboard/observer work is excluded from backend duration so a slow
observer does not inflate database latency.

## Slow queries

`queries.slow_threshold` compares only **backend duration**:

```yaml
queries:
  slow_threshold: "1s"
```

A slow query is flagged when `backend_ms` exceeds this threshold. Queue time and
client transfer time do not trigger the slow flag.

Slow queries increment `loom_query_slow_total` and can emit a `slow_query`
webhook event.

## Anomaly detection

Per-shape latency baselines track recent backend durations for each
backend/fingerprint pair. A query is anomalous when its backend duration exceeds
`anomaly_multiplier` times the shape's prior p95 after enough samples exist.

| Key | Default | Description |
| --- | --- | --- |
| `queries.anomaly_multiplier` | `3` | Must be greater than 1 and at most 1000 |
| `queries.min_samples` | `20` | Prior successful samples required before anomaly detection activates |
| `queries.window` | `128` | Recent samples retained per backend/shape pair (max 1024) |
| `queries.max_keys` | `4096` | LRU bound on tracked backend/shape pairs |

Anomalies increment `loom_query_anomalous_total` and can emit an
`anomalous_query` webhook event.

## Query history

Loom retains a bounded in-memory ring of recent observations:

```yaml
queries:
  history_size: 1000
  capture_parameters: false
```

- `history_size` defaults to 1000 and is bounded to 1–10000.
- History resets on process restart and is not a durable audit log.
- The admin API exposes separate `recent`, `slow`, and `anomalous` views.

### Parameter capture

Parameter values are **not captured by default**. Enable only when you need
historical parameter inspection and accept the data-retention tradeoff:

```yaml
queries:
  capture_parameters: true
```

When enabled, Loom captures Bind parameter values up to 32 parameters and 4096
bytes per query. Live WebSocket stream frames always omit parameters even when
capture is enabled.

## Admin API views

The authenticated admin API exposes observations without raw SQL text:

- `GET /api/v1/overview` — aggregate counts, latency percentiles, and pool rows
- `GET /api/v1/queries/recent`
- `GET /api/v1/queries/slow`
- `GET /api/v1/queries/anomalous`
- `GET /api/v1/ws/queries` — live query stream

See [Dashboard and admin API](/guide/dashboard) for routes and authentication.
