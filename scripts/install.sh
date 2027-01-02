#!/usr/bin/env bash
set -euo pipefail

# Verified installer for apsbx (Linux / macOS).
# Example:
#   APSBX_REPO="OutsrYingq/apsbx" APSBX_VERSION="v0.1.0" bash scripts/install.sh

REPO="${APSBX_REPO:-OutsrYingq/apsbx}"
VERSION="${APSBX_VERSION:-latest}"
INSTALL_DIR="${APSBX_INSTALL_DIR:-${HOME}/.local/bin}"
SKILL_TARGET="${APSBX_SKILL_TARGET:-agents}"
SKILL_OVERWRITE="${APSBX_SKILL_OVERWRITE:-0}"

if [ -z "$REPO" ]; then
  echo "error: set APSBX_REPO='OutsrYingq/apsbx' (e.g. export APSBX_REPO='your-user/apsbx')" >&2
  exit 2
fi

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$OS" in
  linux|darwin) ;;
  *) echo "error: unsupported OS '$OS'" >&2; exit 2 ;;
esac
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "error: unsupported architecture '$ARCH'" >&2; exit 2 ;;
esac

ASSET="apsbx-${OS}-${ARCH}"
if [ "$VERSION" = "latest" ]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMPDIR_WORK="$(mktemp -d)"
trap 'rm -rf -- "$TMPDIR_WORK"' EXIT

echo "Downloading ${ASSET} and SHA256SUMS.txt..."
curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMPDIR_WORK}/${ASSET}"
curl -fsSL "${BASE_URL}/SHA256SUMS.txt" -o "${TMPDIR_WORK}/SHA256SUMS.txt"

EXPECTED="$(awk -v f="$ASSET" '$2 == f { print $1 }' "${TMPDIR_WORK}/SHA256SUMS.txt")"
if [ -z "$EXPECTED" ]; then
  echo "error: checksum entry for ${ASSET} not found in SHA256SUMS.txt" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "${TMPDIR_WORK}/${ASSET}" | awk '{ print $1 }')"
else
  ACTUAL="$(shasum -a 256 "${TMPDIR_WORK}/${ASSET}" | awk '{ print $1 }')"
fi
if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "error: SHA-256 mismatch for ${ASSET}: got ${ACTUAL}, expected ${EXPECTED}" >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
chmod 0755 "${TMPDIR_WORK}/${ASSET}"
mv -f "${TMPDIR_WORK}/${ASSET}" "${INSTALL_DIR}/apsbx"
echo "Installed apsbx to ${INSTALL_DIR}/apsbx"

if [ "${SKILL_TARGET}" != "none" ]; then
  SKILL_ARGS=(skill install --target "${SKILL_TARGET}")
  if [ "${SKILL_OVERWRITE}" = "1" ] || [ "${SKILL_OVERWRITE}" = "true" ]; then
    SKILL_ARGS+=(--overwrite)
  fi
  if ! "${INSTALL_DIR}/apsbx" "${SKILL_ARGS[@]}"; then
    echo "note: apsbx binary was installed, but existing customized Skill files were preserved." >&2
    echo "      Run '${INSTALL_DIR}/apsbx skill status --target ${SKILL_TARGET}' or re-run with '--overwrite' to replace them." >&2
  fi
fi
