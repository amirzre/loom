---
title: TLS
description: Configure client-facing database TLS, backend TLS through DSN parameters, and TLS for the admin listener.
---

# TLS

Loom has three independent transport security policies:

| Path | Configuration |
| --- | --- |
| Client → Loom (SQL) | `client_tls` |
| Loom → Database | DSN `sslmode` and CA/cert parameters on `backend.dsn` or each `backends[].dsn` |
| Browser/client → Admin API | `admin.tls_cert_file` and `admin.tls_key_file` |

Certificate and key files are read at startup and frozen until restart. A failed
verification never downgrades to plaintext.

## Client-facing TLS

Configure the SQL listener certificate and private key:

```yaml
client_tls:
  cert_file: "/etc/loom/tls/server.crt"
  key_file: "/etc/loom/tls/server.key"
  allow_plaintext: false
```

Behavior:

- When `cert_file` and `key_file` are configured, clients must negotiate TLS
  unless `allow_plaintext: true` is explicitly set.
- `allow_plaintext: true` requires configured certificate files.
- Only one of `cert_file` or `key_file` is a validation error.
- Certificate or key changes require a restart.
- Failed handshakes and refused plaintext connections increment
  `loom_tls_handshake_failures_total{leg="client"}`.

## Backend-facing TLS

For the current PostgreSQL adapter, backend TLS follows the PostgreSQL DSN.
Configure verification explicitly:

```yaml
backend:
  dsn: "postgres://loom:${LOOM_DB_PASSWORD}@db.example.com:5432/app?sslmode=verify-full&sslrootcert=/etc/loom/tls/db-ca.pem"
```

Supported `sslmode` values:

```text
disable, allow, prefer, require, verify-ca, verify-full
```

Guidance:

- Use `verify-full` with a trust root for remote production databases.
- `sslcert` and `sslkey` must be supplied as a pair.
- `sslnegotiation` may be `postgres` (default) or `direct`.
- URL parameters cannot override host, port, user, password, or database in pooled mode.
- Omitting `sslmode` keeps the legacy direct-relay behavior; pooled targets use
  libpq's `prefer` default.
- Certificate verification failures never fall back to plaintext.
- Failed backend handshakes increment
  `loom_tls_handshake_failures_total{leg="backend"}`.

For multiple targets, apply the same TLS parameters to each
`backends[].dsn`.

## Admin and dashboard TLS

The admin listener requires TLS whenever it is enabled, unless an explicit
loopback plaintext opt-out is set:

```yaml
admin:
  enabled: true
  listen: "127.0.0.1:8080"
  tls_cert_file: "/etc/loom/tls/admin.crt"
  tls_key_file: "/etc/loom/tls/admin.key"
  token_hash: "${LOOM_ADMIN_HASH}"
```

Local loopback plaintext is allowed only with an explicit opt-in:

```yaml
admin:
  enabled: true
  listen: "127.0.0.1:8080"
  allow_insecure_local_http: true
  token_hash: "${LOOM_ADMIN_HASH}"
```

Validation rules:

- Plaintext HTTP requires `localhost` or a numeric loopback listen address.
- Plaintext opt-in cannot be combined with TLS files.
- TLS certificate and key are both required otherwise.

## Benchmark TLS

`loom bench` defaults outgoing TLS to `verify-full`, stricter than legacy backend
DSN behavior. Use DSN TLS parameters explicitly when benchmarking a remote
endpoint.
