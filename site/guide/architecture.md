---
title: Architecture
description: How Loom's core engine, PostgreSQL adapter, admin API, and dashboard fit together.
---

# Architecture

Loom separates engine-agnostic proxy logic from the PostgreSQL wire adapter and
concrete infrastructure. The core never imports pgx, YAML, Prometheus, or bcrypt.

<ArchitectureFlow />

## Request path

1. **Accept and handshake** — the client connection reaches Loom's server. In
   direct mode, Loom parses the PostgreSQL startup messages, negotiates client
   TLS if configured, and relays authentication to PostgreSQL.
2. **Session loop** — each client connection is owned by a session goroutine. It
   reads protocol frames through a boundary-aware reader that separates idle
   wait time from client transfer time.
3. **Routing and lease** — when pooling or routing is enabled, Loom classifies
   the statement, selects a target, and acquires a connection lease. The lease
   tracks transaction state so multi-statement transactions stay pinned to one
   backend.
4. **Relay** — bytes and protocol messages pass between client and backend while
   Loom observes query fingerprints, latency phases, errors, cache eligibility,
   and health signals.
5. **Cleanup** — when a pooled lease is returned dirty or damaged, the backend
   connection is reset or discarded instead of being reused with leaked state.

## Packages

| Package | Responsibility |
| --- | --- |
| `cmd/loom` | CLI entry point, flags, readiness, benchmark, config reload, version report |
| `internal/core` | Protocol and backend interfaces, pool, router, session state, health checks, query monitor, cache, event bus |
| `internal/postgres` | PostgreSQL wire adapter, message parsing, backend dialer, TLS, pooling session, cache policy, query timing |
| `internal/api` | Authenticated read-only admin API and live WebSocket stream |
| `internal/auth` | Bcrypt credential verification and offline token hashing |
| `internal/config` | Strict YAML loading, environment expansion, validation, reloadable subset |
| `internal/logging` | Structured `slog` construction, levels, JSON/text output, redaction |
| `internal/metrics` | Bounded Prometheus registry implementing the core metrics port |
| `internal/dashboard` | Embedded Svelte dashboard assets |
| `internal/webhook` | Bounded signed webhook dispatcher |
| `internal/bench` | Bounded direct-versus-proxy benchmark client |

## Query timing model

Loom reports query latency in three phases:

| Phase | What it measures |
| --- | --- |
| Client | Time spent reading the rest of a request frame from the client (after the first byte) and writing the response back |
| Queue | Time spent waiting to acquire a pooled backend lease, including dial and replay work |
| Backend | Time between sending a statement to PostgreSQL and receiving its complete response, excluding client transfer and synchronous observer time |

`Duration` is the total observed query lifetime. Keeping phases separate prevents
slow client networks, pool contention, or slow dashboards from being misreported
as database latency.

## Bounded observation

- Query history is a fixed-size ring (`queries.history_size`).
- Per-shape baselines use bounded windows and an LRU key limit (`queries.window`,
  `queries.max_keys`).
- Result cache entries, bytes, and single-entry size are capped.
- Webhook queues, attempts, and backoffs are capped per endpoint.
- Live dashboard streams are limited to 32 concurrent clients and bounded polling
  batches.
- Pool size, wait time, and waiters are explicitly configured.

## Security boundaries

- **SQL clients** authenticate to PostgreSQL in default direct mode. Pooling
  currently requires an explicit client-authentication opt-out.
- **Admin API and dashboard** use a separate listener with mandatory Bearer
  authentication and TLS (or an explicit loopback plaintext opt-out).
- **Metrics** are served at `/metrics` only on the authenticated admin listener.
- **Secrets** come from environment variables or private files and are redacted
  structurally by logging and configuration types.

## Next steps

- [Configuration](/guide/configuration)
- [Query insights](/guide/query-insights)
- [Security](/operations/security)
