#!/bin/sh
# Install the latest Loom release on Linux or macOS.
#
# The script detects the operating system and CPU architecture, downloads the
# matching release archive and checksums.txt, verifies the SHA-256 checksum,
# and installs the `loom` binary.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/amirzre/loom/main/scripts/install.sh | sh
#   curl -fsSL ... | sh -s -- --version v0.1.0 --dir /usr/local/bin
#
# Environment:
#   LOOM_VERSION      Release tag to install (for example, v0.1.0)
#   LOOM_INSTALL_DIR  Directory for the loom binary (default: $HOME/.local/bin)
#   LOOM_REPO         GitHub repository in owner/name form (default: amirzre/loom)

set -eu

default_repo="amirzre/loom"
repo="${LOOM_REPO:-$default_repo}"
version_tag="${LOOM_VERSION:-}"
install_dir="${LOOM_INSTALL_DIR:-}"
show_help=false

# Print usage information.
usage() {
  cat <<'EOF'
Install the latest Loom release on Linux or macOS.

Usage:
  curl -fsSL https://raw.githubusercontent.com/amirzre/loom/main/scripts/install.sh | sh
  curl -fsSL ... | sh -s -- --version v0.1.0 --dir /usr/local/bin

Options:
  --version TAG   Release tag to install (default: latest stable release)
  --dir PATH      Directory for the loom binary (default: $HOME/.local/bin)
  -h, --help      Show this help message

Environment variables:
  LOOM_VERSION      Same as --version
  LOOM_INSTALL_DIR  Same as --dir
  LOOM_REPO         GitHub repository in owner/name form (default: amirzre/loom)

Supported platforms:
  Linux and macOS on amd64 and arm64.

On Windows, download the ZIP for your architecture from the documentation
installation page instead.
EOF
}

# Print an error message and exit with a non-zero status.
die() {
  printf 'loom-install: %s\n' "$*" >&2
  exit 1
}

# Print a status message.
info() {
  printf '%s\n' "$*"
}

# Pick a shell startup file for the current user's login shell.
shell_profile() {
  shell_path="${SHELL:-}"
  shell_name="${shell_path##*/}"
  case "$shell_name" in
    zsh)
      printf '%s\n' "${HOME}/.zshrc"
      ;;
    bash)
      if [ "$(uname -s)" = "Darwin" ]; then
        printf '%s\n' "${HOME}/.bash_profile"
      else
        printf '%s\n' "${HOME}/.bashrc"
      fi
      ;;
    sh|dash|ksh|ash|mksh)
      printf '%s\n' "${HOME}/.profile"
      ;;
    *)
      printf ''
      ;;
  esac
}

# Ensure a directory is exported on PATH by the user's shell startup file.
# Prints the startup file path when it was updated or already contains the entry.
ensure_path_in_profile() {
  path_dir="$1"
  profile="$(shell_profile)"
  if [ -z "$profile" ]; then
    return 1
  fi

  if [ -f "$profile" ] && grep -Fq -- "$path_dir" "$profile" 2>/dev/null; then
    printf '%s\n' "$profile"
    return 0
  fi

  mkdir -p "$(dirname "$profile")" || return 1
  {
    printf '\n# Added by the Loom installer\n'
    printf 'export PATH="%s:$PATH"\n' "$path_dir"
  } >> "$profile" || return 1
  printf '%s\n' "$profile"
}

# Parse command-line options.
while [ "$#" -gt 0 ]; do
  case "$1" in
    -h|--help)
      show_help=true
      shift
      ;;
    --version)
      [ "$#" -ge 2 ] || die "--version requires a value"
      version_tag="$2"
      shift 2
      ;;
    --dir)
      [ "$#" -ge 2 ] || die "--dir requires a value"
      install_dir="$2"
      shift 2
      ;;
    *)
      die "unknown option: $1 (use --help for usage)"
      ;;
  esac
done

if [ "$show_help" = true ]; then
  usage
  exit 0
fi

command -v curl >/dev/null 2>&1 || die "curl is required"
command -v tar >/dev/null 2>&1 || die "tar is required"

# Detect the operating system.
os="$(uname -s)"
case "$os" in
  Linux)
    os_name="linux"
    ;;
  Darwin)
    os_name="darwin"
    ;;
  MINGW*|MSYS*|CYGWIN*)
    die "Windows is not supported by this script; download the Windows ZIP from https://amirzre.github.io/loom/guide/installation instead"
    ;;
  *)
    die "unsupported operating system: ${os}"
    ;;
esac

# Detect the CPU architecture.
machine="$(uname -m)"
case "$machine" in
  x86_64|amd64)
    arch_name="amd64"
    ;;
  arm64|aarch64)
    arch_name="arm64"
    ;;
  *)
    die "unsupported architecture: ${machine} (supported: amd64, arm64)"
    ;;
esac

# Resolve the release tag if the caller did not pin one.
if [ -z "$version_tag" ]; then
  latest_url="$(curl --fail --silent --show-error --location --head \
    --output /dev/null --write-out '%{url_effective}' \
    "https://github.com/${repo}/releases/latest")" \
    || die "could not determine the latest release for ${repo}"
  version_tag="${latest_url##*/}"
fi

case "$version_tag" in
  v*)
    ;;
  *)
    version_tag="v${version_tag}"
    ;;
esac

case "$version_tag" in
  v[0-9]*)
    ;;
  *)
    die "invalid release tag: ${version_tag}"
    ;;
esac

version="${version_tag#v}"
asset="loom_${version}_${os_name}_${arch_name}.tar.gz"
download_base="https://github.com/${repo}/releases/download/${version_tag}"

tmpdir=""
cleanup() {
  if [ -n "$tmpdir" ] && [ -d "$tmpdir" ]; then
    rm -rf "$tmpdir"
  fi
}
trap cleanup 0 HUP INT TERM

tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/loom-install.XXXXXX")" \
  || die "could not create a temporary directory"

archive_path="${tmpdir}/${asset}"
checksums_path="${tmpdir}/checksums.txt"

info "Downloading Loom ${version_tag} (${os_name}/${arch_name})..."
curl --fail --silent --show-error --location \
  "${download_base}/${asset}" --output "$archive_path" \
  || die "could not download ${asset} from ${download_base}"
curl --fail --silent --show-error --location \
  "${download_base}/checksums.txt" --output "$checksums_path" \
  || die "could not download checksums.txt from ${download_base}"

expected="$(awk -v want="$asset" '
  {
    name = $2
    sub(/^\*/, "", name)
    if (name == want) {
      print tolower($1)
      exit
    }
  }
' "$checksums_path")"
[ -n "$expected" ] || die "checksums.txt has no entry for ${asset}"

if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$archive_path" | awk '{ print tolower($1) }')"
elif command -v shasum >/dev/null 2>&1; then
  actual="$(shasum -a 256 "$archive_path" | awk '{ print tolower($1) }')"
elif command -v openssl >/dev/null 2>&1; then
  actual="$(openssl dgst -sha256 "$archive_path" | awk '{ print tolower($NF) }')"
else
  die "no SHA-256 tool found (need sha256sum, shasum, or openssl)"
fi

[ "$actual" = "$expected" ] || die "checksum mismatch for ${asset}"
info "Checksum verified."

tar -xzf "$archive_path" -C "$tmpdir" || die "could not extract ${asset}"
[ -f "${tmpdir}/loom" ] || die "archive does not contain the loom executable"

using_default_dir=false
if [ -z "$install_dir" ]; then
  [ -n "${HOME:-}" ] || die "HOME is not set; pass --dir or set LOOM_INSTALL_DIR"
  install_dir="${HOME}/.local/bin"
  using_default_dir=true
fi

mkdir -p "$install_dir" || die "could not create install directory: ${install_dir}"
install -m 0755 "${tmpdir}/loom" "${install_dir}/loom" \
  || die "could not install loom to ${install_dir}"

info "Installed Loom ${version_tag} to ${install_dir}/loom"

case ":${PATH:-}:" in
  *":${install_dir}:"*)
    info "Run 'loom version' to verify."
    ;;
  *)
    if [ "$using_default_dir" = true ]; then
      profile="$(ensure_path_in_profile "$install_dir")" || profile=""
      if [ -n "$profile" ]; then
        info "PATH entry for ${install_dir} is in ${profile}."
        info "Open a new terminal (or run 'source \"${profile}\"') and run 'loom version'."
      else
        printf '\n%s\n' "Note: ${install_dir} is not on your PATH."
        printf '%s\n' "Add it with: export PATH=\"${install_dir}:\$PATH\""
      fi
    else
      printf '\n%s\n' "Note: ${install_dir} is not on your PATH."
      printf '%s\n' "Add it with: export PATH=\"${install_dir}:\$PATH\""
    fi
    ;;
esac
