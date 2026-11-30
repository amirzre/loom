# Contributing to Loom

Thank you for your interest in contributing. This guide covers the basics for
getting up and running and the conventions the project expects you to follow.

## Prerequisites

- **Go 1.25+** — the version declared in `go.mod`. Install from https://go.dev/dl/.
- **Docker** (with Compose v2) — used to spin up the local PostgreSQL instance
  and, for later phases, additional services. Install from https://docs.docker.com/get-docker/.
- **golangci-lint** (optional, but required for `make lint`).

## Running locally

Start the dev database:

```bash
docker compose up -d postgres
```

Then run Loom:

```bash
make run
```

This executes `go run ./cmd/loom run -config config.example.yaml`. Copy
`config.example.yaml` to `config.yaml` and adjust as needed; supply secrets
via environment variables.

## Running tests

```bash
make test
```

This runs `go test -race ./...`. The `-race` flag is non-negotiable — every
test run must pass the race detector. Integration tests that need a live
database are gated behind a build tag or a `-short` skip; run them with the
`docker compose up -d postgres` service active.

## Running lint

```bash
make lint
```

This invokes `golangci-lint run ./...` with the settings in `.golangci.yml`.
Fix all reported issues before submitting a PR — CI enforces the same check.

## Commit message format

Every commit must be tagged with the roadmap task it belongs to:

```
type: short imperative summary (≤72 chars total)

Body explaining why, not just what (1–5 sentences).

Edge cases covered: <list from the task's roadmap entry, or "none — trivial">
Manual test: <one line confirming the task's documented manual test was run>
```

`type` is one of: `feat`, `fix`, `test`, `refactor`, `docs`, `chore`.
