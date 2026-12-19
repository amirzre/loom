---
title: Webhooks
description: Signed event notifications for slow queries, anomalies, backend outages, and config reloads.
---

# Webhooks

Loom can deliver best-effort signed event notifications to HTTPS endpoints when
operator-relevant events occur. Webhooks are disabled by default and all
webhook settings are restart-only.

## Events

| Event | Trigger |
| --- | --- |
| `slow_query` | Backend duration exceeded `queries.slow_threshold` |
| `anomalous_query` | Backend duration exceeded the shape baseline after enough samples |
| `backend_unhealthy` | A health probe marked a pooled backend unhealthy |
| `config_reloaded` | SIGHUP reload was validated and applied |

Event payloads contain event metadata, query shape context, and timing summaries
without raw SQL text or parameter values.

## Configuration

```yaml
webhooks:
  queue_size: 128
  timeout: "2s"
  max_attempts: 3
  backoff: "100ms"
  max_backoff: "2s"
  endpoints:
    - url: "https://events.example.com/loom"
      secret_env: LOOM_WEBHOOK_SECRET
      events: [slow_query, anomalous_query, backend_unhealthy, config_reloaded]
      allow_insecure_local_http: false
```

Environment:

```sh
export LOOM_WEBHOOK_SECRET='at-least-32-bytes-of-random-secret-material'
```

## Destination rules

- Endpoints must use HTTPS without credentials, query strings, or fragments.
- `allow_insecure_local_http: true` permits plain HTTP only to a numeric loopback
  IP for local testing.
- `secret_env` must name a set environment variable containing a 32–4096 byte
  HMAC key.
- `events` must be a non-empty list of supported event names.
- At most 16 endpoints are allowed.

## Delivery bounds

| Key | Default | Validation |
| --- | --- | --- |
| `webhooks.queue_size` | `128` | `1–4096` pending notifications per endpoint |
| `webhooks.timeout` | `2s` | `1ms–30s` per attempt |
| `webhooks.max_attempts` | `3` | `1–8` total attempts |
| `webhooks.backoff` | `100ms` | `1ms–1m` |
| `webhooks.max_backoff` | `2s` | `backoff–1m` |

Delivery uses bounded queues with capped retries and exponential backoff. It is
best-effort: if a destination is slow or full, events are dropped and
`loom_webhook_dropped_total` increments instead of blocking the proxy.

## Request format and signing

Each delivery is an HTTP `POST` with `Content-Type: application/json` and:

- `X-Loom-Event-ID` — event identifier
- `X-Loom-Timestamp` — Unix timestamp in seconds
- `X-Loom-Signature` — `sha256=<hex>` HMAC-SHA256 over
  `timestamp + "." + body` using the key from `secret_env`

Verify the signature and timestamp in your receiver before acting on the event.
Reject stale timestamps and use constant-time comparison.

## Observability

- `loom_webhook_deliveries_total{event,result}`
- `loom_webhook_dropped_total{event,reason}`
- `loom_webhook_attempt_duration_seconds{event}`

Delivery `result` labels include `success`, `retry`, and `failed`; dropped
reasons include `overflow` and `shutdown`.
