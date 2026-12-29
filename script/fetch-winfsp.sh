#!/usr/bin/env bash
# Downloads the pinned official WinFsp installer that the Windows build bundles
# for remote workspace mounting, and checks its SHA-256 before anything uses it.
#
# Output: drivers/windows/winfsp/winfsp.msi (not committed; see .gitignore)
#
# WinFsp is GPLv3 with a FLOSS exception, and also sold under a commercial
# license. Shipping the installer inside a closed-source Kong release needs
# that commercial license; see docs/specs/remote-attached-workspaces.md.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

WINFSP_TAG="v2.2"
WINFSP_FILE="winfsp-2.2.26323.msi"
WINFSP_SHA256="36ce01f9eedbbe6842b7fb4bedc79d7d4f71983e8aceb6877b46a07b331c7e19"
WINFSP_URL="https://github.com/winfsp/winfsp/releases/download/${WINFSP_TAG}/${WINFSP_FILE}"

DEST_DIR="$REPO_ROOT/drivers/windows/winfsp"
DEST="$DEST_DIR/winfsp.msi"

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

if [ -f "$DEST" ] && [ "$(sha256_of "$DEST")" = "$WINFSP_SHA256" ]; then
  echo "==> WinFsp ${WINFSP_FILE} already present"
  exit 0
fi

mkdir -p "$DEST_DIR"
tmp="$(mktemp "$DEST_DIR/.download.XXXXXX")"
trap 'rm -f "$tmp"' EXIT

echo "==> Downloading ${WINFSP_FILE}"
fetch() { "$@" --fail --silent --show-error --location --max-time 300 --output "$tmp" "$WINFSP_URL"; }
# macOS's curl refuses an SSL_CERT_FILE that holds one certificate twice. The
# checksum below decides either way.
if ! fetch curl && ! { [ -n "${SSL_CERT_FILE:-}" ] && fetch env -u SSL_CERT_FILE curl; }; then
  echo "error: could not download ${WINFSP_FILE}" >&2
  exit 1
fi

got="$(sha256_of "$tmp")"
if [ "$got" != "$WINFSP_SHA256" ]; then
  echo "error: ${WINFSP_FILE} checksum mismatch: got $got, want $WINFSP_SHA256" >&2
  exit 1
fi

chmod 644 "$tmp"
mv "$tmp" "$DEST"
trap - EXIT
echo "==> WinFsp ${WINFSP_FILE} verified and saved to drivers/windows/winfsp/winfsp.msi"
