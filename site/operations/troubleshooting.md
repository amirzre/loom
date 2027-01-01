---
title: Troubleshooting
description: Diagnose configuration, readiness, pooling, TLS, admin, and dashboard issues.
---

# Troubleshooting

## Configuration fails to load

Loom reports field names and safe parser line numbers without printing expanded
secret values:

```text
config: cannot read or validate configuration; check fields: log.level; line 4
```

Check:

- YAML syntax and indentation
- Unknown keys (strict decoding rejects typos)
- Required fields: `listen` and either `backend.dsn` or `backends`
- Every `${ENV_NAME}` placeholder is set, including placeholders in comments
- Quoted placeholders for strings and URLs
- `backend.dsn` vs `backends` exclusivity
- Pooling requires a password in `backend.dsn`; clients must use the same configured identity and password
- Cache requires pooling and a non-empty allowlist
- Admin requires TLS (or loopback plaintext opt-in) and exactly one credential
  source

Run `loom validate-config -config config.yaml` for validation without starting
listeners.

## Readiness probe fails

`loom readiness` exits `1` with static messages. It does not reveal DSNs or
driver details by design.

Check in order:

1. Config file is valid and readable.
2. Primary backend host and port are reachable from the Loom process.
3. Credentials in the backend DSN are valid.
4. TLS parameters match the server certificate and CA (`sslmode=verify-full`).
5. The probe timeout is large enough for your network (`-timeout 2s` default).

Use `loom run` logs (without exposing secrets) or a direct `psql` connection to
verify the same credentials and TLS settings.

## Pool exhaustion or timeouts

Messages such as `pool: all connections exhausted` or query observations with
high `queue_ms` indicate contention or slow statements holding leases.

Check:

- `pool.max_size` (effective default `10`)
- `pool.max_wait` (zero rejects immediately when exhausted)
- Long-running transactions and `pool.idle_in_transaction_timeout`
- Active clients and pool metrics:
  `loom_pool_connections`, `loom_pool_exhausted_total`,
  `loom_pool_wait_duration_seconds`
- Dashboard Backends view for connection states

## Backend unavailable

Possible causes:

- Primary/backend process down or restarting
- Wrong host/port or credentials in DSN
- TLS verification failure
- Network policy blocking the connection

If routing is enabled, a read may return `no healthy replica available` when
`routing.no_healthy_replicas: reject` and all replicas are unhealthy. Switch to
`primary` fallback or restore replica health.

## Admin login or API failures

| Symptom | Check |
| --- | --- |
| `401 unauthorized` | Missing/invalid Bearer token; token must match the hash from `hash-admin-token` |
| `429 too many requests` | Bounded bcrypt comparison capacity is saturated; retry or reduce request bursts |
| TLS handshake error | Admin `tls_cert_file`/`tls_key_file` and client trust configuration |
| Cannot enable plaintext | Plaintext opt-in requires `localhost`/loopback and cannot coexist with TLS files |
| Credential file rejected | Must be a regular file ≤4 KiB, mode `0600` on Unix; use `token_hash` on Windows |

The dashboard assets load without authentication, but all data endpoints require
the token. If the browser cannot connect to the live stream, verify same-origin
access and the `loom.queries.v1` WebSocket subprotocol.

## TLS failures

- `loom_tls_handshake_failures_total{leg="client"}` — client port requires TLS
  (`allow_plaintext` false) or certificate is invalid.
- `loom_tls_handshake_failures_total{leg="backend"}` — backend certificate
  verification failed. Check `sslmode`, `sslrootcert`, and server certificate
  names.
- A failed verification never downgrades to plaintext. Fix trust material
  instead of weakening `sslmode`.

Certificates are read at startup; restart after rotating files.

## Reload rejected

SIGHUP reload is atomic. If the log reports:

```text
reload: configuration changes require a restart: listen
```

one or more restart-only fields changed. Revert them or restart the process.
Only `log.level`, `pool.max_size`, and `routing.*` apply live.

On Windows use a restart; SIGHUP is not available.

## Cache returns stale data

This is expected when writes happen without invalidation. Reduce `cache.ttl`,
remove the table/pattern from the allowlist, deny it explicitly, or disable the
cache for write-heavy data.

## Webhooks are not delivered

- Verify endpoint URL is HTTPS without credentials/query/fragment (or explicit
  numeric loopback HTTP for tests).
- Confirm `secret_env` names a set variable with a 32+ byte key.
- Check timeout, attempt, and backoff bounds.
- Look for `loom_webhook_dropped_total{reason="overflow"}` if receivers are slow.
- Remember delivery is best-effort and does not block queries.

## Benchmark fails immediately

- `LOOM_BENCH_DSN` (or the variable named by `-dsn-env`) must be set.
- `-target` must be one literal `host:port`; use brackets for IPv6.
- Include TLS parameters in the DSN; bench defaults to `verify-full`.
- Credentials must not be passed as flags.

## Getting more detail

Temporarily set `log.level: debug` with SIGHUP or restart. Debug logs still
redact secrets structurally; avoid sharing logs containing sensitive query
metadata. Prefer metric counters and `loom validate-config` diagnostics when
opening an issue.
