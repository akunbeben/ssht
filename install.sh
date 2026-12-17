#!/bin/sh
set -eu

# ssht installer
# Detects your OS and architecture, downloads the latest release binary,
# verifies its checksum, and installs it.
#
# Set SSHT_INSTALL_DIR to choose where the binary goes.

REPO="akunbeben/ssht"
BINARY_NAME="ssht"
BASE_URL="https://github.com/$REPO/releases/latest/download"

fail() {
    echo "Error: $1" >&2
    exit 1
}

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$OS" in
    darwin|linux) ;;
    *) fail "unsupported OS: $OS" ;;
esac

ARCH=$(uname -m)
case "$ARCH" in
    x86_64|amd64) ARCH="amd64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *) fail "unsupported architecture: $ARCH" ;;
esac

command -v curl >/dev/null 2>&1 || fail "curl is required"

ASSET="${BINARY_NAME}-${OS}-${ARCH}"
TMP_DIR=$(mktemp -d)
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM

echo "Downloading $ASSET..."
curl -fsSL "$BASE_URL/$ASSET" -o "$TMP_DIR/$ASSET" || fail "download failed: $BASE_URL/$ASSET"
curl -fsSL "$BASE_URL/checksums.txt" -o "$TMP_DIR/checksums.txt" || fail "download failed: $BASE_URL/checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL=$(sha256sum "$TMP_DIR/$ASSET" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
    ACTUAL=$(shasum -a 256 "$TMP_DIR/$ASSET" | awk '{print $1}')
else
    fail "sha256sum or shasum is required to verify the download"
fi
EXPECTED=$(awk -v name="$ASSET" '$2 == name {print $1}' "$TMP_DIR/checksums.txt")
[ -n "$EXPECTED" ] || fail "no checksum published for $ASSET"
[ "$ACTUAL" = "$EXPECTED" ] || fail "checksum mismatch for $ASSET"

chmod +x "$TMP_DIR/$ASSET"

if [ -n "${SSHT_INSTALL_DIR:-}" ]; then
    INSTALL_DIR="$SSHT_INSTALL_DIR"
elif [ -d "$HOME/.local/bin" ]; then
    INSTALL_DIR="$HOME/.local/bin"
elif [ -d "$HOME/bin" ]; then
    INSTALL_DIR="$HOME/bin"
else
    INSTALL_DIR="/usr/local/bin"
fi

echo "Installing to $INSTALL_DIR..."
if [ ! -d "$INSTALL_DIR" ]; then
    mkdir -p "$INSTALL_DIR" 2>/dev/null || sudo mkdir -p "$INSTALL_DIR"
fi
if [ -w "$INSTALL_DIR" ]; then
    mv "$TMP_DIR/$ASSET" "$INSTALL_DIR/$BINARY_NAME"
else
    echo "sudo is needed to write to $INSTALL_DIR."
    sudo mv "$TMP_DIR/$ASSET" "$INSTALL_DIR/$BINARY_NAME"
fi

"$INSTALL_DIR/$BINARY_NAME" version

case ":$PATH:" in
    *":$INSTALL_DIR:"*) ;;
    *)
        echo
        echo "$INSTALL_DIR is not in your PATH. Add it to run '$BINARY_NAME' from anywhere:"
        case "${SHELL:-}" in
            */fish) echo "  fish_add_path $INSTALL_DIR" ;;
            */zsh) echo "  echo 'export PATH=\"\$PATH:$INSTALL_DIR\"' >> ~/.zshrc" ;;
            */bash) echo "  echo 'export PATH=\"\$PATH:$INSTALL_DIR\"' >> ~/.bashrc" ;;
            *) echo "  export PATH=\"\$PATH:$INSTALL_DIR\"" ;;
        esac
        ;;
esac
