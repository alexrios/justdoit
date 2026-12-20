#!/usr/bin/env sh
set -eu

REPO="${JDI_REPO:-alexrios/justdoit}"
INSTALL_DIR="${JDI_INSTALL_DIR:-$HOME/.local/bin}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

case "$OS" in
  linux|darwin) ;;
  *)
    echo "Unsupported OS: $OS" >&2
    exit 1
    ;;
esac

ASSET="jdi-${OS}-${ARCH}"
BASE_URL="https://github.com/${REPO}/releases/latest/download"
URL="${BASE_URL}/${ASSET}"
CHECKSUMS_URL="${BASE_URL}/checksums.txt"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
TMP_BIN="${TMP_DIR}/${ASSET}"
TMP_SUMS="${TMP_DIR}/checksums.txt"

echo "Downloading ${URL}..."
curl -fsSL "$URL" -o "$TMP_BIN"

echo "Downloading ${CHECKSUMS_URL}..."
curl -fsSL "$CHECKSUMS_URL" -o "$TMP_SUMS"

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL_SUM="$(sha256sum "$TMP_BIN" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL_SUM="$(shasum -a 256 "$TMP_BIN" | awk '{print $1}')"
else
  echo "Error: neither sha256sum nor shasum found; refusing to install unverified binary." >&2
  exit 1
fi

EXPECTED_SUM="$(awk -v asset="$ASSET" '
  {
    sub(/\r$/, "")
    if (NF == 2) {
      name = $2
      sub(/^\*/, "", name)
      if (name == asset) {
        count++
        sum = $1
      }
    }
  }
  END {
    if (count == 1) print sum
  }
' "$TMP_SUMS")"

if [ -z "$EXPECTED_SUM" ]; then
  echo "Error: unique checksum entry for ${ASSET} not found in ${CHECKSUMS_URL}." >&2
  echo "Refusing to install unverified binary." >&2
  exit 1
fi

if [ "$ACTUAL_SUM" != "$EXPECTED_SUM" ]; then
  echo "Error: SHA256 checksum mismatch for ${ASSET}." >&2
  echo "  expected: ${EXPECTED_SUM}" >&2
  echo "  actual:   ${ACTUAL_SUM}" >&2
  echo "Refusing to install unverified binary." >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
chmod +x "$TMP_BIN"
mv "$TMP_BIN" "${INSTALL_DIR}/jdi"

echo "Installed jdi to ${INSTALL_DIR}/jdi"
