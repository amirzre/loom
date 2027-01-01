---
title: Security
description: Security model, secret handling, authentication boundaries, and hardening checklist for Loom deployments.
---

# Security

Loom sits in the database request path. Treat its configuration, listeners, and
credentials as production infrastructure.

## Security boundaries

| Surface | Default protection |
| --- | --- |
| SQL listener | Mirrors database authentication in direct mode (PostgreSQL for the current adapter); opt-in TLS via `client_tls` |
| Backend connection | Follows DSN TLS parameters; no plaintext downgrade after failed verification |
| Admin API / dashboard | Disabled by default; when enabled requires Bearer auth and TLS (or explicit loopback plaintext) |
| Metrics | Served only on the authenticated admin listener at `/metrics` |
| Webhooks | HTTPS destinations with HMAC-SHA256 signing keys from environment variables |
| Container | Non-root scratch image, read-only friendly, no shell or build tools |

## Admin credentials

- Generate a long random token (1–72 ASCII bytes from the Bearer wire grammar).
- Hash it offline with `loom hash-admin-token` (bcrypt cost 12).
- Supply the hash through an environment reference (`${LOOM_ADMIN_HASH}`) or a
  private `credentials_file` with mode `0600` on Unix.
- Inline literal hashes in YAML are rejected.
- Admin authentication is bounded to four concurrent bcrypt comparisons; excess
  attempts receive HTTP 429.
- The dashboard keeps the token in browser memory. Do not put it in URLs or
  browser storage.

Windows does not provide Unix file-permission enforcement through Go mode bits;
use an environment hash instead of `credentials_file` on Windows.

## SQL client authentication and pooling

Default direct mode relays database authentication between the client and the
backend. Loom does not verify SQL credentials itself in direct mode.

Pooled mode authenticates each SQL client with SCRAM-SHA-256 using the password
from the configured backend DSN. Clients must use the configured user, database,
and password, and currently share that single identity; per-user pools are not
implemented yet. Keep the DSN password in an environment variable and use direct
mode when clients need distinct database identities.

## TLS

- Configure `client_tls` for client SQL traffic whenever Loom is reachable over
  an untrusted network.
- Use `sslmode=verify-full` with a trust root for remote database backends (PostgreSQL today).
- Enable TLS on the admin listener with certificates, unless using the explicit
  loopback plaintext opt-out for local development.
- Certificate and key files are read at startup and require a restart after
  rotation.
- Verification failures never fall back to plaintext.

See [TLS](/guide/tls).

## Secret handling

- Configuration supports `${ENV_NAME}` expansion and rejects unset variables.
- Admin hashes, database DSNs, and webhook keys should come from environment
  variables or mounted secret files.
- Logging and configuration structs redact secrets structurally, including at
  debug level.
- Validation diagnostics list field names and safe parser lines, not expanded
  values.
- Do not commit `config.yaml` or `.env`; both are ignored by Git.

## Query data and parameter capture

- Query parameter capture is disabled by default.
- When enabled, history retains up to 32 parameters and 4096 bytes per query;
  live WebSocket frames never include parameters.
- Query text and parameters are never logged above `debug`.
- Dashboard and query history are in-memory diagnostic windows, not durable
  audit logs.
- Result caching can keep sensitive read responses in memory until TTL expiration
  or eviction; size TTL and allowlists accordingly.

## Webhooks

- Destinations must be HTTPS without embedded credentials, query, or fragment.
- Signing keys come from `secret_env` and must be 32–4096 bytes.
- Verify `X-Loom-Signature` and `X-Loom-Timestamp` on the receiver with
  constant-time comparison.
- `allow_insecure_local_http` is limited to numeric loopback addresses for local
  testing.

## Hardening checklist

- [ ] Set explicit TLS on client, backend, and admin paths for remote traffic.
- [ ] Use `verify-full` and a trusted CA for backend connections.
- [ ] Keep the admin listener private or behind a TLS-terminating proxy.
- [ ] Use pooled mode only when all clients legitimately share the configured database identity.
- [ ] Enable cache allowlists only for staleness-tolerant tables.
- [ ] Leave `capture_parameters` disabled unless required.
- [ ] Run the container read-only as UID/GID `65532`.
- [ ] Monitor authentication failures, TLS handshake failures, and dropped
      webhooks.
- [ ] Keep secrets in environment variables or private mounted files.
- [ ] Report vulnerabilities privately per [SECURITY.md](https://github.com/amirzre/loom/blob/main/SECURITY.md).

## Vulnerability reporting

Do not post exploit details or credentials in public issues. Follow the
repository's [security policy](https://github.com/amirzre/loom/blob/main/SECURITY.md).
