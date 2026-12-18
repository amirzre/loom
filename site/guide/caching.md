---
title: Result caching
description: Opt-in TTL result caching for explicitly allowlisted pooled reads, including stale-read semantics.
---

# Result caching

Loom can cache complete responses for explicitly allowlisted read queries when
pooling is enabled. Caching is disabled by default.

::: danger Cached reads are not invalidated by writes

The cache is TTL-based, **not write-invalidated**. If a client updates a row,
another client can still read the old cached value until the entry's insertion
TTL expires or capacity eviction removes it. Enable caching only where bounded
staleness is acceptable.

:::

## Enabling caching

Caching requires all three:

1. `pool.enabled: true`
2. A non-empty allowlist (`allow_tables` or `allow_patterns`)
3. `cache.enabled: true`

```yaml
pool:
  enabled: true
  allow_unauthenticated_clients: true

cache:
  enabled: true
  ttl: 1s
  max_entries: 1024
  max_bytes: 16777216
  max_entry_bytes: 1048576
  allow_tables:
    - public.products
  allow_patterns:
    - '^SELECT .* FROM public\.categories( .*)?$'
  deny_tables: []
  deny_patterns: []
```

## Policy fields

| Key | Behavior |
| --- | --- |
| `allow_tables` | Schema-qualified relation names eligible for caching |
| `deny_tables` | Exclusions that override allow tables or patterns |
| `allow_patterns` | Whole-query RE2 regular expressions eligible for caching |
| `deny_patterns` | Whole-query RE2 exclusions that override allowlists |

Patterns are compiled at configuration load time, so invalid expressions fail
validation before startup. Deny rules win over allow rules.

## Eligibility rules

A query is considered for caching only when:

- The client is not inside a transaction (autocommit read).
- The statement is classified as a read and targets allowed relations or
  matches an allow pattern.
- It is not excluded by a deny table or deny pattern.
- The request is executing through pooled mode.

Transactions always use their pinned backend and bypass cached results. Failed
queries are not stored.

## Capacity and TTL bounds

| Key | Loaded default | Supported range |
| --- | --- | --- |
| `cache.ttl` | `1s` | `(0, 24h]` |
| `cache.max_entries` | `1024` | `[1, 65536]` |
| `cache.max_bytes` | `16777216` (16 MiB) | `[1, 256 MiB]` |
| `cache.max_entry_bytes` | `1048576` (1 MiB) | `[1, 16 MiB]` and at most `max_bytes` |

TTL is measured from insertion time and is not refreshed by cache hits. Active
cache work has a separate bounded budget so cache traffic cannot allocate
unbounded memory.

## Observability

- `loom_cache_hits_total`
- `loom_cache_misses_total`
- `loom_cache_evictions_total`

Query observations include `cache_hit` and `cache_miss` markers. Cache hits
report zero backend and queue duration because no backend execution occurred.

## Limitations

- Cache entries are per-instance in-memory state and disappear on restart.
- There is no cross-instance invalidation.
- Caching requires transaction pooling and the current pooling authentication
  opt-out.
- Writes do not invalidate entries. Choose short TTLs or avoid caching tables
  that change frequently.
