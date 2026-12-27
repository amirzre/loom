# Contributing to Loom

Thanks for helping improve Loom. This guide covers local setup, the checks CI
expects, and the conventions used in this repository.

Report suspected vulnerabilities through [SECURITY.md](SECURITY.md), not a public
reproduction with credentials or exploit details. Issue forms and the pull request
template ask for concrete behavior and the validation you actually performed.

## Tools and local development

Use Go 1.25+ (see `go.mod`), Docker with Compose, and golangci-lint 2.15.0 for
CI parity. Dashboard work also needs Node 24 (see `web/.nvmrc`) and npm. Go-only
builds reuse the tracked embedded assets; changing `web/` requires rebuilding
and committing `internal/dashboard/dist`.

Start the disposable PostgreSQL instance, then build and test:

```sh
docker compose up -d --wait postgres
make build
make test
make vet
make lint
```

`make test` runs `go test -race ./...`. Protocol, pooling, and routing changes
always run under race detection. Network and protocol tests use real PostgreSQL
when appropriate rather than mocking pgx internals. Production logging goes
through `internal/logging`, and secret-bearing types redact themselves
structurally.

The README quickstart shows a full proxy run with explicit environment
credentials and a real query.

## Integration tests

Build a race-instrumented binary for the process tests and point the suite at
the dev database:

```sh
go build -race -o /tmp/loom-chaos ./cmd/loom

LOOM_TEST_POSTGRES_DSN='postgres://loom:loom@127.0.0.1:5432/loomdev?sslmode=disable' \
LOOM_TEST_BINARY=/tmp/loom-chaos \
go test -race -count=1 -tags integration -timeout 2m ./test/integration/
```

Optional scenarios use extra fixtures:

- `LOOM_TEST_REPLICA_DSN` for routing across an independent read-only endpoint.
- `LOOM_TEST_TLS_POSTGRES_DSN` for backend TLS tests.

Missing fixture variables produce explicit skips; a skipped run is not full
acceptance. CI supplies the PostgreSQL fixture through `.github/workflows/ci.yml`;
branch protection should require the aggregate **Required checks** job.

Optional local compatibility checks for supported PostgreSQL majors are available
through `.github/scripts/test-compat.sh <15|16|17|18|19>`.

Also lint the integration-tagged files:

```sh
golangci-lint run --build-tags=integration ./...
```

## Documentation

Read the published [documentation](https://amirzre.github.io/loom/), which is
built from the VitePress project in `site/`:

```sh
make docs
make docs-build
```

Use `npm --prefix site run docs:preview` to preview a production build locally.
The site is served under the `/loom/` base path to match GitHub Pages.

## Dashboard verification

```sh
npm --prefix web ci
make dashboard-check
npm --prefix web run build
git diff --exit-code -- internal/dashboard/dist
```

For browser acceptance, set `LOOM_TEST_POSTGRES_DSN`, install the Playwright
Chromium runtime, and run `npm --prefix web run test:e2e`.

## Packaging and releases

The root `Dockerfile` builds a static binary and packages it into a scratch,
non-root image with a healthcheck that runs `loom readiness`. GoReleaser builds
Linux, macOS and Windows archives for amd64 and arm64; see `.goreleaser.yaml`.

```sh
docker build -t loom:local .
goreleaser check
goreleaser release --snapshot --clean --skip=publish --parallelism=1
```

Releases are tag-driven. After changes are merged to `main` and CI is green, a
maintainer tags the release and pushes the tag:

```sh
git switch main
git pull --ff-only origin main
git tag -a v0.1.0 -m "Loom v0.1.0"
git push origin v0.1.0
```

GoReleaser derives the version from the tag, stamps it into the binaries,
generates release notes from commits since the previous version tag, and
publishes the archives and checksums to GitHub Releases. Do not publish a release
or push a tag without maintainer intent.

## Commit conventions

Keep the subject under roughly 72 characters using a Conventional Commit type:

```text
type: short imperative summary

Explain why the change exists (1-5 sentences).

Manual test: what you actually exercised and observed
```

Use `feat`, `fix`, `test`, `refactor`, `docs`, or `chore`. Keep each commit
focused on one change, run `gofmt`, `go vet`, `golangci-lint`, and the relevant
tests before committing, and describe only manual checks that were really run.
