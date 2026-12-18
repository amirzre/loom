---
title: Metrics
description: Prometheus metrics exposed on the authenticated admin listener.
---

# Metrics

Loom emits Prometheus metrics from a private registry with a fixed, bounded
label vocabulary. Metrics are served only at `/metrics` on the authenticated
admin listener — there is no separate unauthenticated metrics listener.

## Enable the endpoint

Enable the admin listener with TLS and credentials:

```yaml
admin:
  enabled: true
  listen: "127.0.0.1:8080"
  tls_cert_file: "/etc/loom/tls/admin.crt"
  tls_key_file: "/etc/loom/tls/admin.key"
  token_hash: "${LOOM_ADMIN_HASH}"
```

Scrape with the Bearer token:

```sh
curl -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" \
  https://127.0.0.1:8080/metrics
```

For Prometheus, configure `authorization.credentials` or a credentials file in
the scrape config. Do not expose the admin listener without TLS and
authentication.

## Metric families

### Queries and latency

| Metric | Type | Labels |
| --- | --- | --- |
| `loom_query_total` | counter | `type`, `outcome` |
| `loom_query_slow_total` | counter | — |
| `loom_query_anomalous_total` | counter | — |
| `loom_query_backend_duration_seconds` | histogram | `type` |
| `loom_query_queue_wait_seconds` | histogram | `pool` |
| `loom_query_client_duration_seconds` | histogram | `type` |
| `loom_errors_total` | counter | `category` |

### Connections and pools

| Metric | Type | Labels |
| --- | --- | --- |
| `loom_client_connections_total` | counter | `reason` |
| `loom_client_connections_active` | gauge | — |
| `loom_client_connection_duration_seconds` | histogram | — |
| `loom_pool_connections` | gauge | `pool`, `state` |
| `loom_pool_acquire_total` | counter | `pool`, `result` |
| `loom_pool_acquire_duration_seconds` | histogram | `pool` |
| `loom_pool_wait_duration_seconds` | histogram | `pool` |
| `loom_pool_exhausted_total` | counter | `pool` |

### Routing, health, TLS, cache

| Metric | Type | Labels |
| --- | --- | --- |
| `loom_router_decisions_total` | counter | `target` |
| `loom_backend_healthy` | gauge | `backend` |
| `loom_backend_health_check_duration_seconds` | histogram | `backend` |
| `loom_tls_handshake_failures_total` | counter | `leg` |
| `loom_cache_hits_total` | counter | — |
| `loom_cache_misses_total` | counter | — |
| `loom_cache_evictions_total` | counter | — |

### Admin, streams, webhooks, reload

| Metric | Type | Labels |
| --- | --- | --- |
| `loom_admin_requests_total` | counter | `route`, `method`, `status` |
| `loom_admin_request_duration_seconds` | histogram | `route` |
| `loom_auth_failures_total` | counter | `surface` |
| `loom_dashboard_stream_total` | counter | `result` |
| `loom_dashboard_stream_dropped_total` | counter | — |
| `loom_dashboard_stream_clients` | gauge | — |
| `loom_webhook_deliveries_total` | counter | `event`, `result` |
| `loom_webhook_dropped_total` | counter | `event`, `reason` |
| `loom_webhook_attempt_duration_seconds` | histogram | `event` |
| `loom_config_reload_total` | counter | `result` |
| `loom_instrumentation_errors_total` | counter | — |

Loom also registers standard Go runtime and process collectors.

## Label safety

Target names come from the validated `backends` configuration (bounded lowercase
identifiers). Client-supplied values are never admitted as metric labels. Route
labels are reduced to a fixed set of known paths; unknown paths become `other`.

## Suggested alerts

- `loom_pool_exhausted_total` increasing
- `loom_backend_healthy == 0` for a primary target
- `loom_query_slow_total` or `loom_query_anomalous_total` rate spikes
- `loom_tls_handshake_failures_total` increasing
- `loom_webhook_dropped_total` increasing
- `loom_errors_total{category="listen"}` greater than zero

## Dashboard note

The embedded dashboard shows in-process summaries from the same observations.
Metrics retention and cross-instance aggregation require an external Prometheus
scraper; Loom does not store time-series metrics.
