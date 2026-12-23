#!/bin/sh
# Install the latest arx release for Linux / Android Termux.
set -eu

REPO="${ARX_REPO:-AgentNex/Arxoial-CLI}"

if ! command -v curl >/dev/null 2>&1; then
  echo "arx install: curl is required" >&2
  exit 1
fi

case "$(uname -m)" in
  aarch64 | arm64) ARCH="arm64" ;;
  x86_64 | amd64) ARCH="amd64" ;;
  *)
    echo "arx install: unsupported architecture: $(uname -m)" >&2
    exit 1
    ;;
esac

if [ -n "${PREFIX:-}" ] && [ -d "$PREFIX/bin" ]; then
  DEST="$PREFIX/bin"
elif [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
  DEST="/usr/local/bin"
else
  DEST="$HOME/.local/bin"
fi
mkdir -p "$DEST"

URL="https://github.com/$REPO/releases/latest/download/arx-linux-$ARCH"
TMP="${TMPDIR:-/tmp}/arx-install.$$"

cleanup() {
  rm -f "$TMP" 2>/dev/null || true
}
trap cleanup EXIT HUP INT TERM

echo "Downloading $URL"
curl -fsSL "$URL" -o "$TMP"
chmod +x "$TMP"
"$TMP" --help >/dev/null 2>&1 || {
  echo "arx install: downloaded binary failed to run" >&2
  exit 1
}

mv "$TMP" "$DEST/arx"
TMP=""
echo "Installed arx to $DEST/arx"

case ":${PATH:-}:" in
  *":$DEST:"*) ;;
  *) echo "Add $DEST to PATH to run arx from anywhere." ;;
esac

"$DEST/arx" --help >/dev/null 2>&1 && echo "arx is ready."
