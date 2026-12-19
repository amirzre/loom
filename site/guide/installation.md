---
title: Installation
description: Download a release archive, build from source, or run Loom from the container image.
---

# Installation

Loom runs as one executable between your application and your database. The
dashboard is embedded in that executable. Go, Node, Docker, and a collector are
not runtime requirements for a downloaded binary.

## Release archives

Published versions are attached to
[GitHub Releases](https://github.com/amirzre/loom/releases). Download the archive
matching your operating system and CPU, verify it against `checksums.txt`, and
extract the executable.

| Operating system | CPU | Archive | Executable |
| --- | --- | --- | --- |
| Linux | amd64, arm64 | `tar.gz` | `loom` |
| macOS | amd64, arm64 | `tar.gz` | `loom` |
| Windows | amd64, arm64 | `zip` | `loom.exe` |

Each archive contains:

- The `loom` executable
- `LICENSE`, `SECURITY.md`, `README.md`, and `CONTRIBUTING.md`
- `config.example.yml`

Verify a download on Linux or macOS:

```sh
sha256sum -c checksums.txt --ignore-missing
```

macOS also provides `shasum -a 256 -c checksums.txt --ignore-missing`.

Binaries are unsigned, and macOS builds are not notarized.

### Verify the build

```sh
./loom version
```

The output includes the version, source commit, build timestamp, Go toolchain,
and platform. Release builds derive their version from the Git tag. A local
`go build` includes Go's VCS metadata and appends a dirty marker when the working
tree is modified.

## Build from source

Use Go 1.25 or newer from the repository root:

```sh
go build -o bin/loom ./cmd/loom
./bin/loom version
```

On Windows:

```powershell
go build -o bin/loom.exe ./cmd/loom
.\bin\loom.exe version
```

Dashboard assets are tracked in `internal/dashboard/dist` and embedded in the
Go binary. Node is only required to rebuild them from `web/`.

### Custom build metadata

Linker flags stamp release metadata automatically during GoReleaser builds. To
stamp a custom local build:

```sh
go build -trimpath \
  -ldflags "-X main.version=v0.1.0-dev -X main.commit=$(git rev-parse HEAD) -X main.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o bin/loom ./cmd/loom
```

PowerShell equivalent:

```powershell
$revision = git rev-parse HEAD
$builtAt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
go build -trimpath -ldflags "-X main.version=v0.1.0-dev -X main.commit=$revision -X main.date=$builtAt" -o bin/loom.exe ./cmd/loom
```

## Container image

The root `Dockerfile` builds a static binary into a `scratch` runtime image that:

- Runs as non-root UID/GID `65532`
- Contains no shell, package manager, compiler, or source
- Exposes port `5433`
- Defines a healthcheck that runs `loom readiness -config /etc/loom/config.yaml`

Build and run with your configuration and secret environment variables:

```sh
docker build -t loom:local .

docker run --rm --read-only \
  -p 5433:5433 \
  -v "$PWD/config.yaml:/etc/loom/config.yaml:ro" \
  --env-file .env \
  loom:local
```

The image's default command is:

```text
loom run -config /etc/loom/config.yaml
```

Override the Go builder image for a registry mirror if needed:

```sh
docker build \
  --build-arg GO_IMAGE=public.ecr.aws/docker/library/golang:1.27-alpine \
  --build-arg VERSION=v0.1.0 \
  --build-arg COMMIT=$(git rev-parse HEAD) \
  --build-arg DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ) \
  -t loom:local .
```

See [Deployment](/operations/deployment) for production-oriented container and
readiness notes.

## Platform notes

- **Linux and macOS:** `SIGHUP` reloads reloadable configuration fields.
- **Windows:** configuration reload requires a process restart. Use an
  environment-sourced bcrypt hash for admin credentials; Unix credential-file
  permission checks do not map to Windows ACLs.

## Next steps

- [Getting started](/guide/getting-started)
- [Configuration](/guide/configuration)
- [Configuration reference](/reference/configuration)
