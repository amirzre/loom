---
title: Installation
description: Install Loom with the install script, download a release archive, build from source, or run the container image.
---

# Installation

Loom runs as one executable between your application and your database. The
dashboard is embedded in that executable. Go, Node, Docker, and a collector are
not runtime requirements for a downloaded binary.

## Quick install

### Download an archive

<ReleaseDownload />

### Linux and macOS installer

The installer script detects Linux or macOS and amd64 or arm64, downloads the
matching release archive, verifies it against `checksums.txt`, and installs the
`loom` binary.

```sh
curl -fsSL https://raw.githubusercontent.com/amirzre/loom/main/scripts/install.sh | sh
```

By default, `loom` is installed to `$HOME/.local/bin`. If that directory is not
on your `PATH`, the script adds it to your shell startup file; open a new
terminal (or reload that file) and run `loom version`. Pin a release or choose a
different destination with:

```sh
curl -fsSL https://raw.githubusercontent.com/amirzre/loom/main/scripts/install.sh \
  | sh -s -- --version v0.1.0 --dir /usr/local/bin
```

The script requires `curl` and `tar`, plus `sha256sum`, `shasum`, or `openssl`
for checksum verification.

### Windows

Use the download selector above to get the Windows ZIP for x64 or ARM64.
Extract `loom.exe`, add its folder to your `PATH`, and run `loom version` from
PowerShell or Command Prompt.

Re-run the installer or download a newer ZIP to update. To uninstall, remove the
installed binary and, if the Linux or macOS installer added it, the matching
`PATH` line in your shell startup file.

## Release archives

Published versions are also attached to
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
loom version
```

If you are running the binary directly from an extracted archive, use
`./loom version` (or `.\loom.exe version` on Windows) until its folder is on
your `PATH`.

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
