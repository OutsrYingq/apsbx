#!/usr/bin/env bash
set -euo pipefail

# Strict AP Sandbox-equivalent local smoke test (non-root 1000:1000, read-only rootfs,
# cap-drop=ALL, no-new-privileges, 256m HOME/tmp, 1g /work).
#
# Usage:
#   bash images/smoke.sh <target: base|omp|codex|omp-dev|codex-dev> <image-ref>

TARGET="${1:-}"
IMAGE="${2:-}"

if [ -z "$TARGET" ] || [ -z "$IMAGE" ]; then
  echo "usage: bash images/smoke.sh <base|omp|codex|omp-dev|codex-dev> <image-ref>" >&2
  exit 2
fi

echo "==> Smoking target=${TARGET} image=${IMAGE}"

docker run --rm \
  --platform linux/amd64 \
  --read-only \
  --user 1000:1000 \
  --cap-drop=ALL \
  --security-opt=no-new-privileges \
  --network=none \
  --tmpfs /home/sandbox:rw,size=256m,uid=1000,gid=1000 \
  --tmpfs /tmp:rw,size=256m,uid=1000,gid=1000 \
  --tmpfs /work:rw,size=1g,uid=1000,gid=1000 \
  -e HOME=/home/sandbox \
  -e TMPDIR=/tmp \
  -e TARGET="$TARGET" \
  "$IMAGE" \
  sh -eu -c '
    echo "uid=$(id -u) gid=$(id -g)"
    test "$(id -u)" = "1000"
    test "$(id -g)" = "1000"

    # Verify rootfs is genuinely read-only
    if touch /ro-check 2>/dev/null; then
      echo "FAIL: rootfs is writable!" >&2
      exit 1
    fi

    # Verify no system bwrap on PATH (prevents Codex nested fallback interference)
    if command -v bwrap >/dev/null 2>&1; then
      echo "FAIL: bwrap must not be on PATH" >&2
      exit 1
    fi

    # Verify writable sandbox volumes
    mkdir -p /work/workspace /work/cache /work/outputs /home/sandbox/.test
    touch /work/outputs/ok.txt /home/sandbox/.test/ok.txt

    # Layer 1 baseline tools
    node -v
    npm -v
    git --version
    curl --version | head -n 1
    jq --version
    rg --version | head -n 1
    unzip -v | head -n 1

    # Layer 2 & 3 checks (and verify strict single-Agent separation)
    case "$TARGET" in
      base)
        if command -v omp >/dev/null 2>&1 || command -v codex >/dev/null 2>&1; then
          echo "FAIL: base image must not include any Agent" >&2
          exit 1
        fi
        ;;
      omp)
        bun --version
        omp --version
        if command -v codex >/dev/null 2>&1; then
          echo "FAIL: omp image must not include codex" >&2
          exit 1
        fi
        ;;
      codex)
        codex --version
        if command -v omp >/dev/null 2>&1; then
          echo "FAIL: codex image must not include omp" >&2
          exit 1
        fi
        ;;
      omp-dev)
        bun --version
        omp --version
        go version
        python3 --version
        uv --version
        gcc --version | head -n 1
        make --version | head -n 1
        if command -v codex >/dev/null 2>&1; then
          echo "FAIL: omp-dev image must not include codex" >&2
          exit 1
        fi
        ;;
      codex-dev)
        codex --version
        go version
        python3 --version
        uv --version
        gcc --version | head -n 1
        make --version | head -n 1
        if command -v omp >/dev/null 2>&1; then
          echo "FAIL: codex-dev image must not include omp" >&2
          exit 1
        fi
        ;;
      *)
        echo "FAIL: unknown target $TARGET" >&2
        exit 2
        ;;
    esac
    echo "SMOKE_OK target=${TARGET}"
  '
