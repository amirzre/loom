---
title: Benchmarking
description: Compare direct database and through-Loom latency with the native loom bench command.
---

# Benchmarking

`loom bench` is a bounded, closed-loop database benchmark client built into
the Loom binary. It helps compare direct database latency with latency through
Loom using the same query and concurrency settings.

## Basic usage

Store the database URL (a PostgreSQL URL for the current adapter) in an
environment variable instead of passing credentials as command arguments:

```sh
export LOOM_BENCH_DSN='postgres://user:pass@127.0.0.1:5432/app?sslmode=disable'

./loom bench -target 127.0.0.1:5432 -duration 5s
./loom bench -target 127.0.0.1:15432 -duration 5s
```

`-target` selects the literal `host:port` to connect to. The host portion of the
DSN is ignored; TLS and credential settings come from the DSN.

## Flags

| Flag | Default | Validation |
| --- | --- | --- |
| `-target` | required | Single literal `host:port`; bracket IPv6 addresses |
| `-dsn-env` | `LOOM_BENCH_DSN` | Environment variable containing the database URL (PostgreSQL URL) |
| `-concurrency` | `4` | `1–256` persistent workers |
| `-duration` | `10s` | `100ms–1h` measurement admission window |
| `-warmup` | `2s` | `0–1m` excluded warmup window |
| `-connect-timeout` | `5s` | `1ms–1m` per-connection setup timeout |
| `-query-timeout` | `5s` | `1ms–1m` per-operation timeout |
| `-query-file` | empty (`SELECT 1`) | Regular SQL file up to 1 MiB |
| `-format` | `text` | `text` or `json` |

## TLS defaults

`loom bench` defaults outgoing TLS to `verify-full`, stricter than legacy Loom
backend DSN behavior. Add explicit TLS parameters to `LOOM_BENCH_DSN` when
connecting to local or test databases:

```sh
export LOOM_BENCH_DSN='postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable'
```

## Reports

A successful run reports:

- Completed operations and throughput
- Client latency p50, p95, and p99
- Failure counts by SQL, timeout, and connection errors, plus failed-request latency when samples exist

Use `-format json` for machine-readable output. Structured diagnostic logs go to
stderr and never contaminate the report on stdout.

## Signals and exit codes

- `SIGINT` exits with `130`
- `SIGTERM` exits with `143`
- Configuration or runtime errors exit with `1`
- Success exits with `0`

## Safety notes

- Credentials are read only from the named environment variable and never
  accepted as command-line values.
- The `-query-file` SQL is frozen at startup and never logged.
- `-query-file` can execute writes if you supply a write statement; benchmark
  against disposable data.
- Do not treat benchmark numbers as universal performance promises. Proxy
  overhead depends on workload, query size, TLS, pooling, and network conditions.
