---
title: Contributing
description: Develop, test, lint, and document Loom.
---

# Contributing

Thank you for helping improve Loom. The repository uses Go for the proxy and
admin API, Svelte for the dashboard, and VitePress for these documentation
pages.

For usage questions, deployment stories, and early ideas, use
[GitHub Discussions](https://github.com/amirzre/loom/discussions). Report bugs
and propose concrete features through the issue forms.

## Prerequisites

- Go 1.25 or newer (see `go.mod`)
- Docker with Compose for disposable PostgreSQL fixtures
- `golangci-lint` v2.15.0 for CI parity
- Node 24 and npm for the dashboard and documentation site

## Proxy development

```sh
docker compose up -d --wait postgres
make build
make test
make vet
make lint
```

`make test` runs `go test -race ./...`. Protocol, pooling, and routing changes
must pass under the race detector. Use real PostgreSQL for network and protocol
behavior instead of mocking pgx internals.

## Integration tests

Build a race-instrumented binary for process tests and point the suite at the
local database:

```sh
go build -race -o /tmp/loom-chaos ./cmd/loom

LOOM_TEST_POSTGRES_DSN='postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable' \
LOOM_TEST_BINARY=/tmp/loom-chaos \
go test -race -count=1 -tags integration -timeout 2m ./test/integration/
```

Optional fixtures:

- `LOOM_TEST_REPLICA_DSN` — independent read-only endpoint for routing tests
- `LOOM_TEST_TLS_POSTGRES_DSN` — TLS backend fixture

Missing fixture variables cause explicit skips. Lint integration-tagged files
with:

```sh
golangci-lint run --build-tags=integration ./...
```

## Dashboard development

```sh
npm --prefix web ci
make dashboard-check
npm --prefix web run build
git diff --exit-code -- internal/dashboard/dist
```

For browser acceptance tests, set `LOOM_TEST_POSTGRES_DSN`, install Playwright
Chromium, and run `npm --prefix web run test:e2e`. Commit rebuilt
`internal/dashboard/dist` assets when `web/` changes.

## Documentation development

These docs live in `site/` as a self-contained VitePress project.

```sh
npm --prefix site ci
npm --prefix site run docs:dev
npm --prefix site run docs:build
npm --prefix site run docs:preview
```

The site is served under the `/loom/` base path to match GitHub Pages. Local dev
opens at `http://localhost:5173/loom/`.

Write clear, direct pages with:

- Accurate field names and defaults from the code
- Runnable examples that avoid inline secrets
- Accessible headings, descriptive link text, and alt text for meaningful images
- No claims about optional features beyond their documented limits

## Design and architecture rules

- `internal/core` must remain engine-agnostic: no driver, YAML, Prometheus, or
  bcrypt imports.
- Every goroutine needs an owner, cancellation path, and shutdown join.
- Configuration changes require validation tests and documentation updates.
- New exported code and configuration fields need doc comments.
- Secrets must be redacted structurally, never only by convention.
- Defaults must be safe: TLS, auth, and feature opt-ins are explicit.

## Commit conventions

Use a short Conventional Commit style subject with a plain explanation:

```text
type: short imperative summary

Why the change exists and what behavior changed.

Manual test: what you actually ran and observed
```

Types: `feat`, `fix`, `test`, `refactor`, `docs`, `chore`. Keep commits focused
and only claim validation that actually ran.

## Security

Report suspected vulnerabilities privately according to
[SECURITY.md](https://github.com/amirzre/loom/blob/main/SECURITY.md). Do not post
credentials or exploit details in public issues.
