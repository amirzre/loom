# loom

Loom – A lightweight, transparent database proxy that weaves together connection pooling, query observability, read/write splitting, and caching into a single secure binary.

## Optional result cache

Result caching is off by default and requires an explicit table or pattern allowlist. It is TTL-based, **not** write-invalidated: an `UPDATE`, `INSERT`, or `DELETE` leaves cached reads in place until their insertion TTL expires or a capacity eviction removes them. Reads inside an open or failed transaction always use their pinned backend. See `config.example.yml` for the available settings.
