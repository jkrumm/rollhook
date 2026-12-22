#!/bin/sh
# Installs the rollhook command line: curl -fsSL https://rollhook.com/install.sh | sh
#
#   ROLLHOOK_VERSION        the release to install, such as 1.32.0 (default: the latest)
#   ROLLHOOK_INSTALL_DIR    where the binary goes (default: ~/.local/bin)
#
# It never asks and never uses sudo. The whole body is in main, called on the last line, so a cut download runs nothing.
set -eu

tmp=""
staged=""

cleanup() {
  if [ -n "$tmp" ]; then rm -rf "$tmp"; fi
  if [ -n "$staged" ]; then rm -f "$staged"; fi
}

die() {
  echo "rollhook install: $*" >&2
  exit 1
}

fetch() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$2" "$1" || die "cannot download $1"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$2" "$1" || die "cannot download $1"
  else
    die "neither curl nor wget is on PATH"
  fi
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    die "neither sha256sum nor shasum is on PATH: the download cannot be verified"
  fi
}

main() {
  kernel=$(uname -s)
  machine=$(uname -m)
  case "$kernel" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) die "no build for $kernel/$machine: macOS and Linux only (on Windows, use WSL)" ;;
  esac
  case "$machine" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) die "no build for $kernel/$machine: amd64 and arm64 only" ;;
  esac
  # A shell under Rosetta says x86_64 on Apple silicon.
  if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
    arch=arm64
  fi

  base=${ROLLHOOK_DOWNLOAD_BASE:-https://github.com/jkrumm/rollhook/releases}
  version=${ROLLHOOK_VERSION:-}
  if [ -n "$version" ]; then
    url="$base/download/v${version#v}"
  else
    url="$base/latest/download"
  fi
  dir=${ROLLHOOK_INSTALL_DIR:-${HOME:?set HOME or ROLLHOOK_INSTALL_DIR}/.local/bin}
  archive="rollhook_${os}_${arch}.tar.gz"

  trap cleanup EXIT
  trap 'exit 130' INT TERM
  tmp=$(mktemp -d)
  fetch "$url/$archive" "$tmp/$archive"
  fetch "$url/checksums.txt" "$tmp/checksums.txt"

  want=$(awk -v f="$archive" '$2 == f || $2 == "*" f {print $1}' "$tmp/checksums.txt")
  [ -n "$want" ] || die "checksums.txt has no line for $archive: nothing installed"
  got=$(sha256 "$tmp/$archive")
  [ "$got" = "$want" ] || die "checksum of $archive does not match: nothing installed"

  tar -xzf "$tmp/$archive" -C "$tmp" rollhook || die "$archive holds no rollhook"
  mkdir -p "$dir" || die "cannot create $dir: set ROLLHOOK_INSTALL_DIR"
  [ ! -d "$dir/rollhook" ] || die "$dir/rollhook is a directory"
  # Staged in the target directory, so the final mv replaces the old binary in one step.
  staged=$(mktemp "$dir/.rollhook.XXXXXX") || die "cannot write to $dir: set ROLLHOOK_INSTALL_DIR"
  cp "$tmp/rollhook" "$staged"
  chmod 755 "$staged"
  installed=$("$staged" version --format plain) || die "the downloaded binary does not run on this machine: nothing installed"
  mv -f "$staged" "$dir/rollhook"
  staged=""

  echo "installed $installed to $dir/rollhook"
  case ":${PATH:-}:" in
    *":$dir:"*) ;;
    *) echo "$dir is not on PATH: export PATH=\"$dir:\$PATH\"" ;;
  esac
  echo "next: set ROLLHOOK_URL and ROLLHOOK_TOKEN, then run: rollhook doctor"
}

main "$@"
