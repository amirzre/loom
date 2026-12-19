---
title: Connection pooling
description: Opt-in transaction pooling, bounded waiters, and the current client-authentication tradeoff.
---

# Connection pooling

By default Loom operates in **direct mode**: each client connection has one
backend connection, and the database performs client authentication. Direct mode
relays the database handshake and has no shared session state between clients.

Transaction pooling is opt-in through the `pool` section.

::: warning Pooling requires an explicit client-auth opt-out

Pooled mode currently requires `pool.allow_unauthenticated_clients: true`. Loom
does not authenticate SQL clients in pooled mode yet, and all pooled clients use
the single identity from the configured DSN. Use pooling only in isolated
development environments until client authentication is implemented.

:::

## Enabling pooling

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"

pool:
  enabled: true
  allow_unauthenticated_clients: true
  max_size: 10
  max_wait: "5s"
  max_waiters: 128
  idle_in_transaction_timeout: "30s"
```

For the current PostgreSQL adapter, the pooled DSN must be a PostgreSQL URL
with host, user, and database. Query
parameters such as `user`, `dbname`, `host`, or `port` cannot override the
pooled identity or address.

## Pool limits

| Key | Loaded default | Effective behavior |
| --- | --- | --- |
| `pool.enabled` | `false` | Enables pooled mode |
| `pool.allow_unauthenticated_clients` | `false` | Explicit opt-out required for pooling |
| `pool.max_size` | `0` | Bounded established and dialing connections; zero means `10` |
| `pool.max_wait` | `0s` | Complete acquisition budget including dial/check; zero rejects immediately when exhausted |
| `pool.max_waiters` | `0` | Waiting callers bound; zero means `128` |
| `pool.idle_in_transaction_timeout` | `0s` | Bounds idle open transactions; zero disables it |

`max_wait` is not a SQL statement timeout. It bounds acquiring a lease. A query
that times out waiting for a connection still produces an observation with
`queue_duration` populated and `backend_duration` at zero.

## Transaction pinning

When a client starts a transaction (`BEGIN`), Loom pins its lease to one
backend until the transaction ends or the client disconnects. Autocommit
statements release their lease after each complete response.

If a lease is returned dirty (for example after an incomplete protocol cycle or
broken transaction), Loom resets or discards the backend connection instead of
reusing contaminated state.

Idle transactions can be terminated using `idle_in_transaction_timeout`. When
that timeout fires, the client receives a database error and the connection
closes.

## Session-scope limits

Pooled leases are not persistent sessions. Expect these limitations:

- Session settings (`SET`, temporary objects, advisory session state) do not
  survive an autocommit lease return.
- Prepared statements and portals are managed for the lease lifetime and can be
  replayed on a new backend, but not all server-side objects carry across.
- Pooled `CancelRequest` is unsupported.
- Database authentication is not performed per SQL client in pooled mode with the current adapter.

For applications that depend on session state, use direct mode with one backend
connection per client.

## Monitoring pool behavior

The admin API exposes per-target pool snapshots at `/api/v1/pools`. Prometheus
metrics include:

- `loom_pool_connections`
- `loom_pool_acquire_total{pool,result}`
- `loom_pool_wait_duration_seconds`
- `loom_pool_acquire_duration_seconds`
- `loom_pool_exhausted_total`

The dashboard's Backends view shows capacity and health alongside query totals.
