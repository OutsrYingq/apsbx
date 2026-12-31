#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-0.1.0-dev}"
OUT_DIR="${OUT_DIR:-dist}"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

TARGETS=(
  "linux/amd64"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
)

for target in "${TARGETS[@]}"; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  EXT=""
  if [ "$GOOS" = "windows" ]; then
    EXT=".exe"
  fi
  BIN="${OUT_DIR}/apsbx-${GOOS}-${GOARCH}${EXT}"
  echo "Building ${BIN} (version=${VERSION})..."
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
    go build -trimpath \
      -ldflags "-s -w -X github.com/OutsrYingq/apsbx/internal/cli.Version=${VERSION}" \
      -o "$BIN" ./cmd/apsbx
done

(
  cd "$OUT_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum apsbx-* > SHA256SUMS.txt
  else
    shasum -a 256 apsbx-* > SHA256SUMS.txt
  fi
)

echo "Built release artifacts in ${OUT_DIR}:"
cat "${OUT_DIR}/SHA256SUMS.txt"
