#!/usr/bin/env sh
# codetective installer — detect OS/arch, fetch release binary, verify
# checksum, install to PATH. Usage:
#   curl -sSfL https://raw.githubusercontent.com/Eng-Elias/codetective/main/install.sh | sh
#   sh install.sh --version v0.2.0 --dir /usr/local/bin
set -eu

REPO="Eng-Elias/codetective"
VERSION=""
INSTALL_DIR=""

log() { printf '%s\n' "$*" >&2; }
fail() { log "error: $*"; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --dir) INSTALL_DIR="$2"; shift 2 ;;
    *) fail "unknown flag: $1" ;;
  esac
done

need() { command -v "$1" >/dev/null 2>&1 || fail "need $1 installed"; }
need curl
need uname

# --- detect platform ---
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$OS" in
  linux|darwin) ;;
  mingw*|msys*|cygwin*) OS=windows ;;
  *) fail "unsupported OS: $OS" ;;
esac
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) fail "unsupported arch: $ARCH" ;;
esac
log "platform: $OS/$ARCH"

# --- resolve version ---
if [ -z "$VERSION" ]; then
  VERSION=$(curl -sSfL "https://api.github.com/repos/$REPO/releases/latest" | grep '"tag_name"' | sed -E 's/.*"tag_name": *"([^"]+)".*/\1/') \
    || fail "could not resolve latest release"
fi
[ -n "$VERSION" ] || fail "no release found"
log "version: $VERSION"

# --- pick install dir ---
if [ -z "$INSTALL_DIR" ]; then
  if [ -w /usr/local/bin ]; then
    INSTALL_DIR=/usr/local/bin
  else
    INSTALL_DIR="$HOME/.local/bin"
  fi
fi
mkdir -p "$INSTALL_DIR"

# --- download + verify ---
EXT=tar.gz
[ "$OS" = windows ] && EXT=zip
ASSET="codetective_${VERSION#v}_${OS}_${ARCH}.${EXT}"
BASE="https://github.com/$REPO/releases/download/$VERSION"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

log "downloading $ASSET"
curl -sSfL "$BASE/$ASSET" -o "$TMP/asset" || fail "download failed — does release $VERSION have $OS/$ARCH?"
curl -sSfL "$BASE/checksums.txt" -o "$TMP/checksums.txt" 2>/dev/null || log "warning: no checksums.txt in release — skipping verification"

if [ -f "$TMP/checksums.txt" ]; then
  EXPECTED=$(grep " $ASSET\$" "$TMP/checksums.txt" | awk '{print $1}')
  if [ -n "$EXPECTED" ]; then
    if command -v sha256sum >/dev/null 2>&1; then
      ACTUAL=$(sha256sum "$TMP/asset" | awk '{print $1}')
    else
      ACTUAL=$(shasum -a 256 "$TMP/asset" | awk '{print $1}')
    fi
    [ "$EXPECTED" = "$ACTUAL" ] || fail "checksum mismatch! expected $EXPECTED got $ACTUAL"
    log "checksum verified"
  fi
fi

# --- extract + install ---
if [ "$EXT" = zip ]; then
  need unzip
  unzip -q -o "$TMP/asset" -d "$TMP/x"
else
  mkdir -p "$TMP/x"
  tar -xzf "$TMP/asset" -C "$TMP/x"
fi
BIN=codetective
[ "$OS" = windows ] && BIN=codetective.exe
install -m 0755 "$TMP/x/$BIN" "$INSTALL_DIR/$BIN" 2>/dev/null || cp "$TMP/x/$BIN" "$INSTALL_DIR/$BIN"
# bundled ruleset: install alongside the binary
if [ -d "$TMP/x/rules" ]; then
  rm -rf "$INSTALL_DIR/codetective-rules" 2>/dev/null || true
  cp -r "$TMP/x/rules" "$INSTALL_DIR/codetective-rules"
fi

log ""
log "codetective $VERSION installed to $INSTALL_DIR/$BIN"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) log "note: $INSTALL_DIR is not in your PATH" ;;
esac
log ""
log "next steps:"
log "  cd your-repo"
log "  codetective init     # interactive setup wizard"
log "  codetective scan     # scan the repo"
