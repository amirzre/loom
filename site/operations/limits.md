---
title: Consistency & limits
description: Known boundaries, consistency tradeoffs, and non-goals for Loom.
---

# Consistency & limits

Loom is explicit about what it does and what it does not guarantee. Review
these limits before enabling optional features.

## SQL authentication and pooling

- Default **direct mode** relays database authentication to the backend
  (PostgreSQL authentication for the current adapter).
- **Pooled mode** currently requires `pool.allow_unauthenticated_clients: true`
  and one fixed database identity from the DSN. Loom does not authenticate
  individual SQL clients in pooled mode.
- Pooled **`CancelRequest`** is unsupported.
- Session state (`SET`, temporary objects, prepared statements) does not
  generally survive an autocommit lease return in pooled mode.
- Idle transactions can be bounded with `pool.idle_in_transaction_timeout`.

## Cache consistency

Result caching is opt-in and **TTL-based**, not write-invalidated:

- An `UPDATE`, `INSERT`, or `DELETE` does not invalidate cached reads.
- Other clients can observe stale values until insertion TTL expiry or capacity
  eviction.
- Open or failed transactions bypass cached results and stay on their pinned
  backend.
- Cache entries are per-process and disappear on restart.
- Caching requires pooling and an explicit allowlist.

Use short TTLs and allowlists for data where bounded staleness is acceptable.

## Routing consistency

- Read-after-write policy defaults to `primary_until_disconnect`: after a client
  writes, its later reads remain on the primary until it disconnects.
- `eventual` allows subsequent reads to return to replicas immediately, which can
  observe replication lag.
- `no_healthy_replicas: primary` falls back to the primary; `reject` preserves
  read isolation by failing eligible reads.
- Replica endpoints are configured independent databases. Loom does not implement
  replication, lag tracking, or failover promotion.
- Fixtures with a replica role simulate routing topology, not production
  replication.

## Query observations and timing

- Latency phases are measured with the local monotonic clock. On platforms with
  coarse clock resolution, sub-tick operations can report zero duration.
- Slow classification compares only backend duration against
  `queries.slow_threshold`.
- Anomaly detection needs `queries.min_samples` prior successful samples and
  uses the configured window and LRU key bound.
- History is bounded in memory and resets on restart.
- Parameter capture is opt-in; live stream frames never include parameters.
- Query fingerprints normalize literals and cannot preserve dynamic SQL text.

## Performance

- Direct mode adds a proxy hop and wire-protocol parsing.
- Pooled mode adds lease acquisition and reset work, but can reduce connection
  churn.
- TLS adds handshake and encryption overhead on each leg.
- Always measure your workload with `loom bench` before making performance
  claims.

## Feature boundaries

- No standalone unauthenticated metrics listener; `/metrics` lives on the
  authenticated admin listener.
- No long-term trace exporter or profiling listener in this build.
- No built-in durable query audit log.
- No Kubernetes manifests or orchestration controllers are part of the binary.
- Windows configuration reload requires a restart.

## Database compatibility

Loom currently ships with a PostgreSQL adapter. CI verifies core proxy, pooling,
transaction pinning, bounded pool load, and routing scenarios across PostgreSQL
15–19, with PostgreSQL 14 included as legacy evidence. Unsupported newer protocol capabilities are detected rather than
assumed from version numbers where applicable.

The core proxy remains engine-agnostic, so additional database adapters such as
MySQL and Redis can be added later without changing the core interfaces.

## Security limits

Loom protects its own admin surfaces and redacts secrets, but cannot protect a
misconfigured deployment. See [Security](/operations/security) for the
deployment checklist.
