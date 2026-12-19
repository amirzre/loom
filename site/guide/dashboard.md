---
title: Dashboard & admin API
description: Enable the authenticated admin listener, provision a token, and use the embedded dashboard and read-only API.
---

# Dashboard & admin API

Loom embeds a Svelte dashboard in the binary and serves it from an optional,
authenticated admin HTTP listener. The dashboard uses only the admin API; it does
not execute SQL and does not require a separate frontend server.

## Enable the listener

```yaml
admin:
  enabled: true
  listen: "127.0.0.1:8080"
  tls_cert_file: "/etc/loom/tls/admin.crt"
  tls_key_file: "/etc/loom/tls/admin.key"
  token_hash: "${LOOM_ADMIN_HASH}"
```

The admin listener is disabled by default. When enabled it requires:

- TLS certificates, unless `allow_insecure_local_http: true` is set on loopback
- Exactly one credential source: `token_hash` or `credentials_file`
- All admin data endpoints authenticate every request with a Bearer token

## Provision an admin token

Tokens are hashed offline with bcrypt cost 12. The raw token is never stored or
logged. Generate a hash from stdin:

```sh
printf '%s' 'your-long-random-token' | loom hash-admin-token
```

Export the resulting hash through an environment variable:

```sh
export LOOM_ADMIN_HASH='$2b$12$...'
```

Then reference it in YAML:

```yaml
admin:
  token_hash: "${LOOM_ADMIN_HASH}"
```

Alternatively, store the hash in a private file and use `credentials_file`:

```yaml
admin:
  enabled: true
  listen: "127.0.0.1:8080"
  tls_cert_file: "/etc/loom/tls/admin.crt"
  tls_key_file: "/etc/loom/tls/admin.key"
  credentials_file: "/run/secrets/loom-admin-hash"
```

The file must be a regular file of at most 4 KiB with no group or other
permission bits (for example mode `0600`). Unix permission enforcement does not
apply on Windows; use `token_hash` there instead. `token_hash` and
`credentials_file` are mutually exclusive.

Token wire grammar is 1–72 ASCII bytes from letters, digits, or `-._~+/`,
optionally ending with `=` padding. Authentication is bounded to four concurrent
bcrypt comparisons; saturated authentication capacity returns HTTP `429`.

## Open the dashboard

After starting Loom, open the admin listener in a browser:

```text
https://127.0.0.1:8080/
```

The sign-in screen asks for the raw admin token. The token stays in browser
memory and is sent as a Bearer credential to API calls. Public assets (the HTML
shell, favicon, and bundled assets) load without authentication; every data
route requires the token.

Dashboard views include:

- **Overview** — observed throughput, backend latency percentiles, queue/client
  means, cache hits, failed queries, and pool capacity
- **Queries** — recent/slow/anomalous history and a live WebSocket feed with
  bounded rolling buffer, pause/resume, and virtualized rows
- **Backends** — per-target role, health, and pool snapshots

All dashboard data is a bounded in-memory diagnostic window and resets on
restart.

## Admin API routes

Except for `GET /healthz`, every route requires `Authorization: Bearer <token>`.

| Route | Description |
| --- | --- |
| `GET /healthz` | Liveness check returning `{"status":"ok"}`; no credentials required |
| `GET /api/v1/status` | Version, server lifecycle snapshot, and pooling state |
| `GET /api/v1/pools` | Per-target pool snapshots with role and health |
| `GET /api/v1/overview` | Aggregate dashboard overview without SQL text or parameters |
| `GET /api/v1/queries/recent` | Recent query observations |
| `GET /api/v1/queries/slow` | Slow query observations |
| `GET /api/v1/queries/anomalous` | Anomalous query observations |
| `GET /api/v1/ws/queries` | Authenticated WebSocket live query stream |
| `GET /metrics` | Prometheus registry scrape (authenticated) |

Responses set `Cache-Control: no-store`. Unauthenticated requests return `401`
with `WWW-Authenticate: Bearer`; saturated authentication capacity returns `429`.

### Live WebSocket stream

The browser WebSocket API cannot set an `Authorization` header, so the query
stream accepts the token in the `Sec-WebSocket-Protocol` header using a
subprotocol pair:

```text
loom.queries.v1, loom.bearer.<base64url-token>
```

Only same-origin browser handshakes are allowed. Clients are limited to 32
concurrent streams. Each frame is a JSON object with:

```json
{
  "type": "queries",
  "instance_id": "...",
  "cursor": "...",
  "reset": false,
  "dropped": 0,
  "queries": []
}
```

Live frames omit parameter values even when historical parameter capture is
enabled.

### Query response shape

Query observations returned by history endpoints include:

- `cache_hit`, `cache_miss`, `timestamp`
- `fingerprint` (`hash`, `text`, `valid`, `truncated`)
- `duration_ms`, `queue_ms`, `backend_ms`, `client_ms`
- `rows`, `session_id`, `backend`, `backend_id`
- `failed`, `slow`, `anomalous`
- `baseline_samples`, `baseline_p50_ms`, `baseline_p95_ms`
- `parameters` only when capture is enabled

Raw SQL text and error strings are not returned by the admin API.

## Metrics route

When the admin listener is enabled, Prometheus can scrape `/metrics` using the
same Bearer token. There is no unauthenticated standalone metrics listener. See
[Metrics](/guide/metrics).
