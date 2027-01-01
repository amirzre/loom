---
title: Configuration
description: How Loom loads, validates, and reloads YAML configuration.
---

# Configuration

Loom reads one YAML configuration file. The canonical starting point is
`config.example.yml` in the repository root. Copy it to `config.yaml`, adjust
the values, and validate before starting:

```sh
loom validate-config -config config.yaml
```

## Loading behavior

Loom applies these rules when loading a configuration file:

1. **Bounded file read** — the file must be a regular file of at most 1 MiB.
2. **Environment expansion** — every `${NAME}` placeholder is replaced from the
   process environment before YAML decoding. Every referenced variable must be
   set; missing variables are reported by name.
3. **Strict decoding** — unknown YAML keys are rejected instead of ignored.
4. **Validation** — required fields, numeric bounds, TLS file pairing, admin
   credentials, routing constraints, and webhook destinations are validated
   before any listener starts.
5. **Redacted diagnostics** — validation errors list field names and safe parser
   line numbers without printing expanded secret values.

Because expansion happens before YAML decoding, quote string and URL
placeholders:

```yaml
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

## Minimal configuration

A direct-mode proxy needs only `listen` and a backend DSN:

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

Environment variables:

```sh
export LOOM_BACKEND_DSN="postgres://user:pass@127.0.0.1:5432/app?sslmode=disable"
```

## Configuration sections

| Section | Purpose |
| --- | --- |
| `listen` | Client-facing database listen address (`host:port`) |
| `backend.dsn` | Single upstream database DSN for direct or single-pool mode (PostgreSQL URL for the current adapter) |
| `backends[]` | Named primary/replica target list; requires pooling and replaces `backend.dsn` |
| `pool` | Opt-in transaction pooling limits and shared-identity client authentication |
| `routing` | Replica availability fallback and read-after-write policy |
| `health` | Periodic `SELECT 1` probes for pooled backends |
| `cache` | Opt-in TTL result cache policy and capacity bounds |
| `client_tls` | SQL listener TLS certificate/key and plaintext policy |
| `admin` | Optional authenticated HTTP API and embedded dashboard listener |
| `queries` | Query history, slow threshold, anomaly baseline, and parameter capture |
| `webhooks` | Signed event delivery destinations, queues, retries, and backoff |
| `proxy` | Backend dial timeout and graceful shutdown timeout |
| `log` | Level (`debug`/`info`/`warn`/`error`) and format (`json`/`text`) |

The complete field list, loaded defaults, and validation ranges live in the
[configuration reference](/reference/configuration).

## Secrets

Keep credentials out of YAML files:

- Database passwords live inside `LOOM_BACKEND_DSN` or similar environment
  variables.
- Admin token hashes must come from an environment reference
  (`admin.token_hash: "${LOOM_ADMIN_HASH}"`) or a private credentials file.
  Inline literal hashes are rejected.
- Webhook signing keys are read from the environment variable named by
  `secret_env`.

Logging and configuration types redact secret fields structurally, but
configuration files and environment variables should still be protected by
normal host or orchestrator permissions.

## Validation behavior

`loom validate-config` checks syntax, fields, file references, and policy
constraints without opening listeners or connecting to the database. Use
`loom readiness` to verify backend authentication and connectivity.

Common validation rules:

- `listen` is required.
- Either `backend.dsn` or `backends[]` is required, not both.
- `pool.enabled: true` requires a PostgreSQL `backend.dsn` URL with host, user,
  password, and database; clients authenticate as that configured identity.
- `cache.enabled: true` requires pooling and a non-empty allowlist.
- `admin.enabled: true` requires exactly one credential source and TLS files
  unless loopback plaintext is explicitly allowed.
- `client_tls` requires `cert_file` and `key_file` together.

## Hot reload summary

SIGHUP re-reads the configuration file on Linux and macOS. Only `log.level`,
`pool.max_size`, and `routing.*` apply live. Any other change rejects the whole
reload and requires a restart. See [Hot reload](/guide/hot-reload).

## Next steps

- [Configuration reference](/reference/configuration)
- [TLS](/guide/tls)
- [Dashboard and admin API](/guide/dashboard)
