#!/bin/sh
# Install the latest mote CLI binary for the current OS/architecture.
# Usage: curl -fsSL https://mote.now/install.sh | sh
# Set MOTE_VERSION=v0.1.0 to pin a release, or MOTE_INSTALL_DIR to change the prefix.

set -eu

fail() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}

fetch() {
  url="$1"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- "$url"
  else
    fail "curl or wget is required to download mote."
  fi
}

download() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$dest" "$url"
  else
    fail "curl or wget is required to download mote."
  fi
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  else
    return 1
  fi
}

case "$(uname -s)" in
  Darwin) os="darwin" ;;
  Linux) os="linux" ;;
  *) fail "unsupported operating system: $(uname -s). Supported: macOS (darwin), Linux." ;;
esac

case "$(uname -m)" in
  arm64|aarch64) arch="arm64" ;;
  x86_64|amd64) arch="amd64" ;;
  *) fail "unsupported architecture: $(uname -m). Supported: arm64, amd64." ;;
esac

if [ -n "${MOTE_INSTALL_DIR:-}" ]; then
  install_dir="$MOTE_INSTALL_DIR"
elif [ -n "${HOME:-}" ]; then
  install_dir="$HOME/.local/bin"
else
  fail "HOME is not set. Set MOTE_INSTALL_DIR to choose an install directory."
fi

tmp_dir="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp_dir"
}
trap cleanup EXIT HUP INT TERM

if [ -n "${MOTE_VERSION:-}" ]; then
  release_tag="$MOTE_VERSION"
else
  release_json="$(fetch "https://api.github.com/repos/butttons/mote/releases/latest")" ||
    fail "could not fetch the latest release metadata"
  release_tag="$(printf '%s\n' "$release_json" |
    sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' |
    head -n 1)"
  [ -n "$release_tag" ] || fail "could not determine the latest release tag"
fi
case "$release_tag" in
  v*) ;;
  *) release_tag="v$release_tag" ;;
esac

if [ ! -d "$install_dir" ]; then
  mkdir -p "$install_dir" 2>/dev/null || {
    if command -v sudo >/dev/null 2>&1; then
      sudo mkdir -p "$install_dir"
    else
      fail "cannot create install directory: $install_dir"
    fi
  }
fi

release_base="https://github.com/butttons/mote/releases/download/${release_tag}"
archive_name="mote-${os}-${arch}.tar.gz"
archive="$tmp_dir/$archive_name"
checksums="$tmp_dir/checksums.txt"

printf 'Downloading mote %s for %s/%s...\n' "$release_tag" "$os" "$arch"
download "${release_base}/${archive_name}" "$archive"
download "${release_base}/checksums.txt" "$checksums"

expected="$(awk -v f="$archive_name" '{ name = $2; sub(/^\*/, "", name); if (name == f) { print $1; exit } }' "$checksums")"
[ -n "$expected" ] || fail "no checksum found for ${archive_name} in checksums.txt"
if actual="$(sha256 "$archive" 2>/dev/null)"; then
  if [ "$actual" != "$expected" ]; then
    fail "checksum mismatch for ${archive_name}: expected ${expected}, got ${actual}"
  fi
  printf 'Verified sha256 checksum for %s\n' "$archive_name"
else
  printf 'Warning: no shasum, sha256sum, or openssl found; skipping checksum verification.\n' >&2
fi

tar -xzf "$archive" -C "$tmp_dir"
[ -f "$tmp_dir/mote" ] || fail "archive did not contain a mote binary"

if [ -w "$install_dir" ] || [ "$(id -u)" -eq 0 ]; then
  cp "$tmp_dir/mote" "$install_dir/mote"
  chmod 755 "$install_dir/mote"
elif command -v sudo >/dev/null 2>&1; then
  sudo cp "$tmp_dir/mote" "$install_dir/mote"
  sudo chmod 755 "$install_dir/mote"
else
  fail "no write access to $install_dir. Set MOTE_INSTALL_DIR to a writable directory."
fi

printf 'Installed mote to %s/mote\n' "$install_dir"
"$install_dir/mote" --version

case ":${PATH:-}:" in
  *":$install_dir:"*) ;;
  *) printf 'Add %s to your PATH to run mote from anywhere:\n  export PATH="%s:$PATH"\n' "$install_dir" "$install_dir" ;;
esac
