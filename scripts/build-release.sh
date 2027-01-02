#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-0.1.0-dev}"
OUT_DIR="${OUT_DIR:-dist}"

if [ -z "$OUT_DIR" ]; then
  echo "error: OUT_DIR must not be empty" >&2
  exit 2
fi

mkdir -p "$OUT_DIR"
STAGE_DIR="$(mktemp -d "${OUT_DIR}/.apsbx-stage-XXXXXX")"
trap 'rm -rf -- "$STAGE_DIR"' EXIT

TARGETS=(
  "linux/amd64"
  "linux/arm64"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
)

BUILT_NAMES=()
for target in "${TARGETS[@]}"; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  EXT=""
  if [ "$GOOS" = "windows" ]; then
    EXT=".exe"
  fi
  NAME="apsbx-${GOOS}-${GOARCH}${EXT}"
  BIN="${STAGE_DIR}/${NAME}"
  echo "Building ${OUT_DIR}/${NAME} (version=${VERSION})..."
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
    go build -trimpath \
      -ldflags "-s -w -X github.com/OutsrYingq/apsbx/internal/cli.Version=${VERSION}" \
      -o "$BIN" ./cmd/apsbx
  BUILT_NAMES+=("$NAME")
done

(
  cd "$STAGE_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${BUILT_NAMES[@]}" > SHA256SUMS.txt
  else
    shasum -a 256 "${BUILT_NAMES[@]}" > SHA256SUMS.txt
  fi
)

# Replace ONLY the exact apsbx release artifacts inside OUT_DIR; never recursively delete OUT_DIR.
for name in "${BUILT_NAMES[@]}"; do
  mv -f "${STAGE_DIR}/${name}" "${OUT_DIR}/${name}"
done
mv -f "${STAGE_DIR}/SHA256SUMS.txt" "${OUT_DIR}/SHA256SUMS.txt"

echo "Built release artifacts in ${OUT_DIR}:"
cat "${OUT_DIR}/SHA256SUMS.txt"
