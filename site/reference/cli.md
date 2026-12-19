---
title: CLI reference
description: Commands, flags, environment variables, signals, and exit codes for the loom binary.
---

# CLI reference

```text
loom <subcommand> [flags]
```

Run `loom` with no arguments or an unknown subcommand to print usage. Each
subcommand owns its flags; invalid flags print a fixed message without echoing
flag values that might contain secrets.

## `loom run`

Starts the database proxy listener and, when enabled, the admin listener.

```sh
loom run -config <path>
```

| Flag | Required | Description |
| --- | --- | --- |
| `-config` | yes | Path to the YAML configuration file |

Signals:

- `SIGINT`, `SIGTERM` — stop accepting connections, drain active sessions up to
  `proxy.shutdown_timeout`, then exit. A second signal forces shutdown.
- `SIGHUP` (Linux/macOS) — reload reloadable configuration fields.

## `loom validate-config`

Validates syntax, fields, environment references, file permissions, and policy
constraints without opening listeners or connecting to the database.

```sh
loom validate-config -config <path>
```

Prints `config OK` and exits `0` on success. Failures print a redacted diagnostic
and exit `1`.

## `loom readiness`

Exec-style readiness probe for containers and load balancers. It loads the
configuration, resolves the primary backend, dials it, authenticates, runs
`SELECT 1` (`Ping`), and closes the connection.

```sh
loom readiness -config <path> [-timeout 2s]
```

| Flag | Default | Description |
| --- | --- | --- |
| `-config` | required | Path to the YAML configuration file |
| `-timeout` | `2s` | Complete probe budget, `1ms–30s` |

Output is deliberately static and never includes config values, DSNs, or driver
errors. Exit code `0` means the probe succeeded; `1` means failure.

## `loom bench`

Runs the bounded direct-versus-proxy benchmark client.

```sh
loom bench -target <host:port> [flags]
```

| Flag | Default | Description |
| --- | --- | --- |
| `-target` | required | Single literal `host:port`, bracket IPv6 |
| `-dsn-env` | `LOOM_BENCH_DSN` | Environment variable holding the database URL (PostgreSQL URL) |
| `-concurrency` | `4` | Persistent workers, `1–256` |
| `-duration` | `10s` | Measurement admission window, `100ms–1h` |
| `-warmup` | `2s` | Excluded warmup window, `0–1m` |
| `-connect-timeout` | `5s` | Connection setup timeout, `1ms–1m` |
| `-query-timeout` | `5s` | Operation timeout, `1ms–1m` |
| `-query-file` | empty | Regular SQL file up to 1 MiB; default `SELECT 1` |
| `-format` | `text` | `text` or `json` |

Exit codes: `130` on SIGINT, `143` on SIGTERM, `1` on configuration/runtime
error, `0` on success.

See [Benchmarking](/guide/benchmarking) for details.

## `loom hash-admin-token`

Reads one admin token from stdin and writes a bcrypt cost 12 hash to stdout.

```sh
printf '%s' 'your-long-random-token' | loom hash-admin-token
```

The token must be 1–72 ASCII bytes matching the Bearer wire grammar
(letters, digits, `-._~+/`, optional trailing `=`). The raw token is never
written to disk or logged. Use the resulting hash via `${LOOM_ADMIN_HASH}` or a
private credentials file.

## `loom version`

Prints the build identity:

```text
loom 0.1.0
commit: <full-sha>
built: 2026-01-02T03:04:05Z
go: go1.27.4
platform: linux/amd64
```

Release builds derive the version from the Git tag and stamp commit/build date
via linker flags. Local builds derive metadata from Go's VCS information and
mark modified source with a dirty suffix. Missing values stay `unknown`.

## Environment variables

Variables are referenced in YAML as `${NAME}` and expanded before decoding.

| Variable | Used by |
| --- | --- |
| `LOOM_BACKEND_DSN` | Example configuration; any DSN variable name is accepted |
| `LOOM_ADMIN_HASH` | Example `admin.token_hash` environment reference |
| `LOOM_BENCH_DSN` | Default benchmark DSN variable (override with `-dsn-env`) |
| `<secret_env>` | Named per webhook endpoint for HMAC signing keys |

Every `${NAME}` placeholder anywhere in the configuration file — including
comments — must be set in the environment.
