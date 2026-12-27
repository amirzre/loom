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

## Published baseline

The numbers below are a small, repeatable reference point for the proxy hop.
They are not a general performance claim: the query is trivial, the database
and Loom share a machine, and no TLS or pooling is involved.

### Methodology

- PostgreSQL 18.6 started with `docker compose up -d --wait postgres`.
- Loom built from commit `e44bec8` on 2026-12-27, running in direct mode with
  `admin` disabled and logging at `warn`.
- Both targets tested with the same `loom bench` binary, same DSN credentials,
  the default query (`SELECT 1`), unprepared extended protocol, and loopback
  sockets with `sslmode=disable`.
- Three runs per target and concurrency; the table reports the median. Each run
  used a 1s warm-up and a 5s measured window, and completed with zero failures.
- Host: Linux x86_64, Intel Core i7-10610U (8 logical CPUs), 31 GiB RAM. The
  sandbox shares CPU time with other processes, so treat the absolute values
  as smoke-test evidence rather than capacity planning numbers.

### Reproduce the run

```sh
docker compose up -d --wait postgres
go build -trimpath -o bin/loom ./cmd/loom

export LOOM_BENCH_DSN='postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable'

# Direct database target
./bin/loom bench -target 127.0.0.1:5432 \
  -duration 5s -warmup 1s -concurrency 4

# Through-Loom target
cat > /tmp/loom-bench.yaml <<'YAML'
listen: "127.0.0.1:15432"
backend:
  dsn: "${LOOM_BENCH_DSN}"
log: {level: warn, format: text}
YAML
./bin/loom validate-config -config /tmp/loom-bench.yaml
./bin/loom run -config /tmp/loom-bench.yaml &

./bin/loom bench -target 127.0.0.1:15432 \
  -duration 5s -warmup 1s -concurrency 4

# Repeat with -concurrency 16 and -format json, then stop the proxy
```

### Sample results

| Target | Concurrency | Throughput | p50 | p95 | p99 | Failures |
| --- | --- | --- | --- | --- | --- | --- |
| PostgreSQL `127.0.0.1:5432` | 4 | 22,198 ops/s | 0.172 ms | 0.229 ms | 0.291 ms | 0 |
| Loom direct mode `127.0.0.1:15432` | 4 | 9,633 ops/s | 0.389 ms | 0.573 ms | 0.778 ms | 0 |
| PostgreSQL `127.0.0.1:5432` | 16 | 33,695 ops/s | 0.438 ms | 0.795 ms | 1.114 ms | 0 |
| Loom direct mode `127.0.0.1:15432` | 16 | 13,323 ops/s | 1.114 ms | 2.081 ms | 2.720 ms | 0 |

### Reading the numbers

`SELECT 1` is the smallest possible query, which makes the proxy hop and
wire-protocol observation relatively expensive compared with database work.
The table shows that cost explicitly: on this loopback setup, direct mode adds
roughly two tenths of a millisecond at p50 with four workers and reduces
throughput for this tiny query. Real workloads should use `-query-file` with representative SQL,
and should measure with TLS, network latency, and pooling enabled when those
are part of the deployment. Use the dashboard or query insights to inspect the
client, queue, and backend time split behind client-observed latency.
