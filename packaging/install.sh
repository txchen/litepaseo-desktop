#!/usr/bin/env bash
# Zero-sudo user-space installer & upgrader for LitePaseo Desktop (Linux & macOS).
# Re-run this script anytime to upgrade the desktop shell without touching ~/.paseo or ~/.litepaseo.
set -euo pipefail

if [ "$(id -u)" -eq 0 ]; then
  echo "Error: do not run with sudo or as root. LitePaseo Desktop installs strictly in user space." >&2
  exit 1
fi

REPO="${LITEPASEO_DESKTOP_REPO:-txchen/litepaseo-desktop}"
VERSION="${LITEPASEO_DESKTOP_VERSION:-latest}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$OS" in
  linux)  PLATFORM_OS="linux" ;;
  darwin) PLATFORM_OS="darwin" ;;
  *) echo "Unsupported OS: $OS" >&2; exit 1 ;;
esac
case "$ARCH" in
  x86_64|amd64)  PLATFORM_ARCH="amd64" ;;
  arm64|aarch64) PLATFORM_ARCH="arm64" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

ASSET="litepaseo-desktop-${PLATFORM_OS}-${PLATFORM_ARCH}"
if [ "$VERSION" = "latest" ]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT

echo "Downloading ${ASSET} (${VERSION})..."
curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMPDIR}/${ASSET}"
curl -fsSL "${BASE_URL}/SHA256SUMS" -o "${TMPDIR}/SHA256SUMS"

EXPECTED="$(grep "  ${ASSET}\$" "${TMPDIR}/SHA256SUMS" | awk '{print $1}')"
if [ -z "$EXPECTED" ]; then
  echo "Error: checksum entry for ${ASSET} not found in SHA256SUMS" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "${TMPDIR}/${ASSET}" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "${TMPDIR}/${ASSET}" | awk '{print $1}')"
else
  echo "Error: neither sha256sum nor shasum found" >&2
  exit 1
fi

if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "Error: SHA-256 mismatch for ${ASSET} (got ${ACTUAL}, expected ${EXPECTED})" >&2
  exit 1
fi

chmod 0755 "${TMPDIR}/${ASSET}"
"${TMPDIR}/${ASSET}" --install

if [ "$PLATFORM_OS" = "linux" ]; then
  echo "Done! Launch 'LitePaseo Desktop' from your application menu (or run ~/.local/bin/litepaseo-desktop)."
else
  echo "Done! Launch 'LitePaseo Desktop' from ~/Applications/LitePaseo Desktop.app."
fi
