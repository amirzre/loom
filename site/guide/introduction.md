---
title: Introduction
description: What Loom is, how it fits between your application and your database, and what it deliberately does not do.
---

# Introduction

Loom is a lightweight, transparent database proxy. It sits between your
application and your database, speaks the database wire protocol, and adds query
visibility, optional transaction pooling, read routing, explicit TLS, signed
webhooks, TTL caching, and an embedded operator dashboard.

Your application keeps its existing driver, SQL, and authentication flow. Point
the connection host and port at Loom instead of the database.

<ArchitectureFlow />

## Design principles

**One binary, zero code changes.** The proxy, metrics registry, admin API, and
dashboard assets ship in a single static executable. There is no separate
frontend server or runtime agent.

**Explicit opt-ins.** Pooling, caching, routing, TLS, webhooks, and the admin
listener are disabled or conservative by default. Features that trade
consistency or authentication for convenience require an explicit setting.

**Bounded resources.** Query history, latency samples, cache entries, webhook
queues, live stream clients, and pool waiters all have fixed limits. A busy or
misbehaving workload degrades predictably instead of growing without bound.

**Observable by default.** Loom decomposes query latency into client transfer,
queue wait, and backend time. Slow queries and statistical anomalies are
classified using only backend duration.

## What Loom gives you

| Area | Capability |
| --- | --- |
| Query insights | Fingerprinted query shapes, bounded history, slow thresholds, anomaly baselines, optional parameter capture |
| Dashboard | Embedded Svelte interface served by the authenticated admin listener with a live query stream |
| Connection management | Direct authentication relay by default; opt-in transaction pooling with bounded waiters |
| Routing | Named primary and replica targets, read/write classification, read-after-write policy, and real-query health probes |
| Transport security | Client-facing database TLS, backend TLS following the DSN, and a separate TLS admin listener |
| Integrations | Prometheus metrics at `/metrics` on the admin listener and signed HMAC-SHA256 webhooks |
| Operations | Hot reload for safe fields, readiness probe, structured logs, and a native benchmark command |

## Optional features and their limits

Loom is deliberately conservative about features that can change application
behavior:

- **Transaction pooling** currently requires an explicit SQL client-auth opt-out
  (`pool.allow_unauthenticated_clients: true`) and one fixed database identity.
  It is intended for isolated development until client authentication is
  implemented.
- **Result caching** is TTL-based and **not write-invalidated**. An update can be
  followed by a stale cached read until the entry expires or is evicted. Caching
  requires pooling and an explicit allowlist.
- **Read routing** uses configured replica endpoints. Replica fixtures simulate
  routing; Loom does not implement streaming replication or failover.
- **Query history and dashboard data** are bounded in-memory diagnostic windows.
  They reset on restart and are not a durable audit log.

Read [Consistency & limits](/operations/limits) before enabling optional
features in a shared environment.

## Database support

Loom currently ships with a PostgreSQL adapter that speaks protocol 3.0 and works
across supported PostgreSQL majors. CI runs the core proxy, pooling, routing,
and transaction scenarios against:

- PostgreSQL 15, 16, 17, 18, and 19
- PostgreSQL 14 as legacy/end-of-line evidence

Server capabilities are detected rather than assumed from version numbers where
behavior differs. The core proxy remains engine-agnostic, so additional database
adapters such as MySQL and Redis can be added without changing the core.

## Where to go next

- [How Loom compares](/guide/comparison) — see how it differs from PgBouncer,
  PgCat, and pgpool-II.
- [Getting started](/guide/getting-started) — run Loom against a disposable
  database in about five minutes.
- [Integrations](/guide/integrations/) — connect Go, Django, Rails, or Prisma.
- [Configuration](/guide/configuration) — understand config loading, validation,
  and defaults.
- [Architecture](/guide/architecture) — see how the packages and request path
  fit together.
