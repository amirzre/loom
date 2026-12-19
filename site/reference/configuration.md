---
title: Configuration reference
description: Complete list of Loom YAML fields, loaded defaults, validation ranges, and runtime behavior.
---

# Configuration reference

Validate your file with `loom validate-config -config config.yaml` and run with
`loom run -config config.yaml`. Use `loom readiness -config config.yaml -timeout 2s`
for an authenticated primary `SELECT 1` check.

Input must be a regular file of at most 1 MiB. Unknown keys and unset `${ENV}`
references are errors. Environment substitution happens before YAML decoding, so
quote string and URL placeholders. Admin hashes must reference an environment
variable or a private `credentials_file`. Diagnostics omit expanded values, and
query parameter capture defaults to `false`.

The **loaded value** column is the value after decoding defaults when the field
is omitted. Runtime consumers interpret some zero or empty values:
`log.level` → `info`, `log.format` → `json`, `proxy.dial_timeout` → `5s`,
`proxy.shutdown_timeout` → `30s`, `pool.max_size` → `10`,
`pool.max_waiters` → `128`.

## Fields

The fields below document the current PostgreSQL adapter. The engine-agnostic core
is designed for additional database adapters.

| YAML field | Loaded value | Meaning and validation |
| --- | --- | --- |
| `admin.allow_insecure_local_http` | `false` | Explicit loopback plaintext opt-out; only allowed for `localhost`/loopback with no TLS files. |
| `admin.credentials_file` | `""` | Private regular file (max 4 KiB, mode `0600` on Unix) containing a bcrypt hash; exclusive with `token_hash`. |
| `admin.enabled` | `false` | Enables the authenticated admin API and embedded dashboard listener. |
| `admin.listen` | `127.0.0.1:8080` | Listen address as `host:port`. |
| `admin.tls_cert_file` | `""` | Server certificate chain; required with `tls_key_file` unless insecure loopback HTTP is enabled. |
| `admin.tls_key_file` | `""` | Server private key path. |
| `admin.token_hash` | `""` | Bcrypt cost 10–12 hash supplied through an environment reference such as `${LOOM_ADMIN_HASH}`; never inline. Exactly one credential source is required when enabled. |
| `backend.dsn` | `required` | Required when `backends` is empty. For the current adapter, supports PostgreSQL URL TLS parameters (`sslmode`, CA/cert) and environment references. |
| `backends` | `[]` | Optional named target list (at most 16). Requires pooling, excludes `backend.dsn`, and needs unique names/addresses, one primary, and the same database. |
| `backends[].dsn` | `required` | Database URL (PostgreSQL URL for the current adapter) with host, user, and database; normally an environment reference. |
| `backends[].name` | `required` | Unique lowercase target name matching `[a-z][a-z0-9_]{0,31}`. Used in bounded metric and history labels. |
| `backends[].role` | `required` | `primary` or `replica`; exactly one primary is required. |
| `cache.allow_patterns` | `[]` | Whole-query RE2 allowlist patterns for eligible pooled reads. |
| `cache.allow_tables` | `[]` | Schema-qualified relation names eligible for caching. |
| `cache.deny_patterns` | `[]` | Whole-query RE2 exclusions that override allow rules. |
| `cache.deny_tables` | `[]` | Qualified relation exclusions that override allow rules. |
| `cache.enabled` | `false` | Requires pooling and a non-empty allowlist. Cached reads are TTL-based and **not** write-invalidated. |
| `cache.max_bytes` | `16777216` | Resident payload budget in bytes: `1` through `268435456` (256 MiB). |
| `cache.max_entries` | `1024` | Resident key count: `1` through `65536`. |
| `cache.max_entry_bytes` | `1048576` | Per-entry limit in bytes: `1` through `16777216`, at most `max_bytes`. |
| `cache.ttl` | `1s` | Insertion TTL in `(0, 24h]`; not refreshed by reads. |
| `client_tls.allow_plaintext` | `false` | Explicitly permits plaintext SQL clients alongside configured TLS; requires certificates. |
| `client_tls.cert_file` | `""` | PEM server certificate chain for the SQL listener; empty keeps legacy plaintext direct mode. Changes require restart. |
| `client_tls.key_file` | `""` | Matching PEM private key path; must be paired with `cert_file`. |
| `health.interval` | `1s` | Time between `SELECT 1` health probes: `10ms` through `1m`. |
| `health.recovery_successes` | `2` | Consecutive successes required before a target re-enters rotation: `1` through `10`. |
| `health.timeout` | `500ms` | Per-probe timeout: `1ms` through `interval`. |
| `listen` | `required` | Address Loom binds for database clients, for example `127.0.0.1:5433`. |
| `log.format` | `""` | Runtime default `json`; also supports `text`. Format changes require restart. |
| `log.level` | `""` | Runtime default `info`; one of `debug`, `info`, `warn`, `error`. Reloadable with SIGHUP. |
| `pool.allow_unauthenticated_clients` | `false` | Explicit SQL client-auth opt-out currently required for pooled mode. |
| `pool.enabled` | `false` | Enables transaction pooling; false preserves backend-authenticated direct relay. |
| `pool.idle_in_transaction_timeout` | `0s` | Bounds idle open transactions; zero disables the timeout. |
| `pool.max_size` | `0` | Established and dialing connection cap; zero selects `10`. Reloadable. |
| `pool.max_wait` | `0s` | Full acquisition budget including dial/check; zero rejects immediately when exhausted. |
| `pool.max_waiters` | `0` | Concurrent waiting caller cap; zero selects `128`. |
| `proxy.dial_timeout` | `0s` | Zero selects `5s`; bounds backend dialing and connection operations. |
| `proxy.shutdown_timeout` | `0s` | Zero selects `30s` of graceful session drain before force-close. |
| `queries.anomaly_multiplier` | `3` | Must be finite and in `(1, 1000]`; flags backend duration above this multiple of the prior p95. |
| `queries.capture_parameters` | `false` | Opt-in historical Bind parameter capture, capped at 32 parameters and 4096 bytes. Live stream frames always omit parameters. |
| `queries.history_size` | `1000` | Retained observations in the ring: `1` through `10000`. |
| `queries.max_keys` | `4096` | LRU bound on backend/fingerprint pairs: `1` through `65536` and `max_keys × window ≤ 1048576`. |
| `queries.min_samples` | `20` | Prior successful samples before anomaly detection: `1` through `window`. |
| `queries.slow_threshold` | `1s` | Positive duration compared only against backend duration. |
| `queries.window` | `128` | Recent samples per backend/shape pair: `1` through `1024`. |
| `routing.no_healthy_replicas` | `primary` | `primary` falls back to primary; `reject` refuses eligible reads. Reloadable. |
| `routing.read_after_write` | `primary_until_disconnect` | `primary_until_disconnect` keeps a writing client on primary until disconnect; `eventual` resumes replica reads. Reloadable. |
| `webhooks.backoff` | `100ms` | Initial retry backoff: `1ms` through `1m`. |
| `webhooks.endpoints` | `[]` | Optional destinations (at most 16). Empty disables delivery. Restart-only. |
| `webhooks.endpoints[].allow_insecure_local_http` | `false` | Explicitly permits HTTP to a numeric loopback IP for local testing. |
| `webhooks.endpoints[].events` | `required` | Non-empty list of `slow_query`, `anomalous_query`, `backend_unhealthy`, `config_reloaded`. |
| `webhooks.endpoints[].secret_env` | `required` | Name of an environment variable holding a 32–4096 byte HMAC signing key. |
| `webhooks.endpoints[].url` | `required` | HTTPS destination without credentials, query, or fragment. |
| `webhooks.max_attempts` | `3` | Total delivery attempts including the first: `1` through `8`. |
| `webhooks.max_backoff` | `2s` | Maximum retry backoff: `backoff` through `1m`. |
| `webhooks.queue_size` | `128` | Pending notifications per endpoint: `1` through `4096`. |
| `webhooks.timeout` | `2s` | Per-attempt HTTP timeout: `1ms` through `30s`. |

## Reload, TLS, and consistency

SIGHUP changes only `log.level`, `pool.max_size`, and `routing.*`. Any other
difference rejects the whole reload and requires a restart. Shrinking a pool
retires surplus leased sockets on release; it does not interrupt a pinned
transaction. Certificate and key material is frozen at startup.

Incoming SQL TLS, backend TLS, and admin TLS are separate policies. Backend URL
parameters govern Loom → database; `client_tls` governs the SQL listener;
`admin` has independent TLS and Bearer authentication when enabled.

Transactions pin a backend. Conservative post-write reads stay on the primary
until client disconnect; `eventual` routing may observe stale replicas. Cache
writes do not invalidate reads. Session state does not survive pooled autocommit
leases, and pooled PostgreSQL `CancelRequest` is unsupported.

## CLI commands

- `loom run -config <path>` — start the proxy; SIGINT/SIGTERM drain, SIGHUP reloads on Unix.
- `loom validate-config -config <path>` — validate configuration without opening listeners.
- `loom readiness -config <path> [-timeout 2s]` — exits 0 only after primary authentication, `SELECT 1`, and close; timeout `1ms–30s`.
- `loom hash-admin-token` — read one token from stdin and emit a bcrypt hash.
- `loom bench -target <host:port>` — run a bounded workload; see [Benchmarking](/guide/benchmarking).
- `loom version` — print version, commit, build date, Go version, and platform.
