#!/usr/bin/env bash
set -euo pipefail

REPO="${CODETECTIVE_REPOSITORY:-Eng-Elias/codetective}"
VERSION="${CODETECTIVE_VERSION:-v0.3.0}"
case "$VERSION" in
  v*) TAG="$VERSION" ;;
  *) TAG="v$VERSION" ;;
esac
BARE_VERSION="${TAG#v}"

if [ "$VERSION" = "local" ]; then
  if command -v codetective >/dev/null 2>&1; then
    echo "▸ using codetective already on PATH"
    codetective version
    exit 0
  fi
  echo "codetective action: version=local requires codetective on PATH" >&2
  exit 2
fi

case "$(uname -s)" in
  Linux) OS=linux ;;
  Darwin) OS=darwin ;;
  *) echo "codetective action: unsupported OS $(uname -s)" >&2; exit 2 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) echo "codetective action: unsupported architecture $(uname -m)" >&2; exit 2 ;;
esac

ASSET="codetective_${BARE_VERSION}_${OS}_${ARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "▸ installing codetective ${TAG} (${OS}/${ARCH})"
curl -fLsS "${BASE_URL}/${ASSET}" -o "${TMP}/${ASSET}"
curl -fLsS "${BASE_URL}/checksums.txt" -o "${TMP}/checksums.txt"

EXPECTED="$(awk -v asset="$ASSET" '$2 == asset { print $1 }' "${TMP}/checksums.txt")"
if [ -z "$EXPECTED" ]; then
  echo "codetective action: checksum for ${ASSET} not found" >&2
  exit 2
fi
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "${TMP}/${ASSET}" | awk '{print $1}')"
else
  ACTUAL="$(shasum -a 256 "${TMP}/${ASSET}" | awk '{print $1}')"
fi
if [ "$EXPECTED" != "$ACTUAL" ]; then
  echo "codetective action: checksum mismatch for ${ASSET}" >&2
  exit 2
fi

INSTALL_ROOT="$(mktemp -d "${RUNNER_TEMP:-/tmp}/codetective.XXXXXX")"
mkdir -p "${INSTALL_ROOT}/bin"
tar -xzf "${TMP}/${ASSET}" -C "${INSTALL_ROOT}/bin"
chmod +x "${INSTALL_ROOT}/bin/codetective"
echo "${INSTALL_ROOT}/bin" >> "$GITHUB_PATH"
"${INSTALL_ROOT}/bin/codetective" version
