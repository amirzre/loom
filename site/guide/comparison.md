---
title: How Loom compares
description: A practical comparison of Loom with PgBouncer, PgCat and pgpool-II for PostgreSQL pooling, routing and observability.
---

# How Loom compares

Loom overlaps with PostgreSQL connection poolers, but it is built around a
different priority: seeing what real queries are doing in one binary. This page
is a practical map of the overlap, not a benchmark or a claim that one tool
fits every deployment.

## At a glance

| | Loom | PgBouncer | PgCat | pgpool-II |
| --- | --- | --- | --- | --- |
| Main focus | Transparent proxy with query insights, pooling, routing and cache | Lightweight connection pooling | Pooler with sharding, load balancing and failover | Pooling, load balancing and high availability |
| Pool modes | Opt-in transaction pooling for the configured DSN identity | Session, transaction, statement | Session, transaction | Connection pooling |
| Read/write routing | Primary and replica targets with read-after-write policy and health probes | No | Read-query load balancing and failover | Load balancing and high availability |
| Result cache | Opt-in TTL cache (not write-invalidated) | No | No | In-memory query cache |
| Embedded dashboard | Yes, on the authenticated admin listener | No; admin console and external dashboards | No; admin database, Prometheus and external dashboards | No; logs, statistics and external tooling |
| Query insights | Fingerprints, bounded history, slow/anomaly thresholds and latency phases | Pooler statistics through the admin console | Pooler statistics through the admin database and Prometheus | Logs and statistics |
| Metrics | Prometheus `/metrics` on the authenticated admin listener | External exporters | Prometheus `/metrics` | External exporters and statistics |
| TLS | Client and backend TLS, plus admin TLS | Client and backend TLS | Client and backend TLS | Client and backend TLS |
| Client authentication | Direct mode relays database authentication; pooled mode verifies SCRAM-SHA-256 for the configured identity | Auth passthrough and `auth_query` | Password authentication and auth passthrough | Multiple authentication methods |
| Maturity | Early (v0.1, PostgreSQL adapter) | Long production track record | Production-used; some features experimental | Long-lived, feature-rich |

## Where Loom is different

**Observability is part of the proxy, not an add-on.** Loom fingerprints query
shapes, keeps bounded history, separates client transfer time from queue wait
and backend time, and serves an embedded dashboard from the same binary. The
dashboard and metrics show what Loom observed; they do not replace long-term
metrics storage or tracing.

**Everything is explicit.** Direct mode requires almost no configuration, while
pooling, caching, routing, TLS, webhooks and the admin listener are opt-ins.
Loom also documents the tradeoffs of those features, including its current
pooling authentication limitation. Read [Consistency & limits](/operations/limits)
before enabling them.

**One binary, bounded resources.** The proxy, admin API, Prometheus registry and
dashboard are packaged together. Query history, caches, queues and waiting
callers have fixed bounds so a busy workload degrades predictably.

## Where the other tools are stronger

- **PgBouncer** is a small, focused, battle-tested pooler with session,
  transaction and statement pooling. If you only need pooling and already have
  observability, PgBouncer is the conservative default.
- **PgCat** is a Rust pooler with read load balancing, failover, Prometheus
  metrics and experimental sharding and mirroring. It fits teams that want
  sharding or are already using its feature set.
- **pgpool-II** covers a wider operations surface: pooling, load balancing,
  replication, failover, watchdog and query caching. It fits deployments that
  need high availability and failover orchestration as well as pooling.

Loom does not implement replication, failover promotion, sharding, or
statement pooling, and it has no dedicated session-pooling mode. It is not a
replacement for a high-availability setup. Its PostgreSQL pooling is also
limited to one configured database identity; per-user pools are not implemented
yet.

## Choosing a starting point

| If you need... | Start with... |
| --- | --- |
| A proven pooler with minimal overhead and a narrow scope | PgBouncer |
| Read load balancing, failover and a Rust-based pooler | PgCat |
| Replication, failover orchestration or high availability | pgpool-II |
| Query visibility, an embedded dashboard and optional pooling/routing in one binary | Loom, while accepting the limits of an early release |

You can evaluate Loom alongside your current pooler by sending a test client
connection through it first. See [Query insights](/guide/query-insights) for
what Loom records, and [Benchmarking](/guide/benchmarking) for measuring the
proxy overhead on your own workload.

## Official links

- [PgBouncer](https://www.pgbouncer.org/)
- [PgCat](https://github.com/postgresml/pgcat)
- [pgpool-II](https://www.pgpool.net/)
- [Loom introduction](/guide/introduction)
