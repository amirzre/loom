---
title: Releases
description: Versioning, GitHub Releases, cross-platform archives, checksums, and release notes.
---

# Releases

Loom uses semantic-version Git tags as the single source of truth for release
versions. There is no version constant to edit in source.

## How a release is published

1. Changes are reviewed and merged to `main`.
2. CI runs linting, tests, integration tests, dashboard checks, native macOS and
   Windows checks, and the PostgreSQL compatibility matrix.
3. A maintainer creates and pushes a tag:

```sh
git switch main
git pull --ff-only origin main
git tag -a v0.1.0 -m "Loom v0.1.0"
git push origin v0.1.0
```

4. The `Release` workflow runs GoReleaser with `GITHUB_TOKEN`.
5. GoReleaser builds archives, writes checksums, generates release notes, and
   creates the GitHub Release.

## Version and build identity

GoReleaser derives the version from the tag and stamps linker metadata:

- `main.version` — version without the leading `v`
- `main.commit` — full source commit
- `main.date` — UTC build timestamp

`loom version` reports these values plus Go toolchain and platform:

```text
loom 0.1.0
commit: <full-sha>
built: <timestamp>
go: <toolchain>
platform: <os/arch>
```

Local `go build` binaries use Go's embedded module and VCS metadata. Modified
source adds a dirty suffix; missing metadata stays `unknown`.

## Archives

| OS | CPU | Format | Executable |
| --- | --- | --- | --- |
| Linux | amd64, arm64 | `tar.gz` | `loom` |
| macOS | amd64, arm64 | `tar.gz` | `loom` |
| Windows | amd64, arm64 | `zip` | `loom.exe` |

Each archive includes:

- The executable
- `LICENSE`, `SECURITY.md`, `README.md`, `CONTRIBUTING.md`
- `config.example.yml`

`checksums.txt` contains SHA256 checksums for every archive.

Binaries are unsigned and macOS builds are not notarized.

## Release notes

GoReleaser generates release notes from Git commits since the previous version
tag, grouping entries into:

- Breaking changes
- Features
- Fixes
- Documentation
- Tests
- Maintenance
- Other changes

Prerelease tags such as `v0.2.0-rc.1` are published as prereleases.

## Container images

The root `Dockerfile` builds a non-root scratch image. Stamp build metadata at
image build time if desired:

```sh
docker build \
  --build-arg VERSION=v0.1.0 \
  --build-arg COMMIT=$(git rev-parse HEAD) \
  --build-arg DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ) \
  -t loom:local .
```

## Verifying release candidates locally

```sh
goreleaser check
goreleaser release --snapshot --clean --skip=publish --parallelism=1
./dist/loom_linux_amd64_v1/loom version
```

Snapshot output is written to ignored `dist/` and is not a published release.

## Before the first release

- Ensure the repository has public visibility or Pages/Actions permissions as
  required.
- Confirm `main` branch protection requires the aggregate **Required checks** CI
  job.
- Choose the initial version explicitly, usually `v0.1.0` for an early release.
- Create the tag only after CI is green on the target commit.
