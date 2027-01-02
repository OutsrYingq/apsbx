# Zero-Sudo User-Space Tool Installation Patterns

AP Sandbox containers run as non-root with `readOnlyRootFilesystem: true` and `capabilities.drop: ["ALL"]` (`sudo`/`apt` do not work). Under `internet` or `internet-gateway`, you can freely install **any** user-space language, compiler, CLI, or Agent into `/work/tools` and `/work/bin`—the recipes below are common examples, not a fixed menu.

## Universal Rules

1. Put downloads in `/work/cache/dl/`, **verify SHA-256 checksums before extracting** (especially when running with private code), extract into `/work/tools` or `/work/bin`, and delete tarballs immediately so `$HOME` and `/tmp` (typically 256 MiB) never hit `ENOSPC`.
2. Avoid upstream `curl | sh` installers that write into `$HOME` unless you redirect their install & cache env vars to `/work/tools` and `/work/cache`.
3. Write multi-line install scripts to a local LF file and run via `apsbx exec --sandbox <id> --cwd /work --timeout 600 --stdin-file ./install.sh --wait -- sh -s`.
4. Pass `--env PATH=...` and cache env vars explicitly on every subsequent `exec` (never override `HOME`, `TMPDIR`, or `AP_*`).

## Common Examples

### Go (any pinned version + SHA-256 verification)
```sh
set -eu
mkdir -p /work/tools /work/cache/dl /work/cache/go-build /work/cache/go
GO_VER="1.24.2"
GO_SHA256="68097bd680839cbc9d464a0edce4f7c333975e27a90246890e9f1078c7e702ad"
curl -fsSL "https://go.dev/dl/go${GO_VER}.linux-amd64.tar.gz" -o /work/cache/dl/go.tgz
echo "${GO_SHA256}  /work/cache/dl/go.tgz" | sha256sum -c -
tar -C /work/tools -xzf /work/cache/dl/go.tgz
rm -f /work/cache/dl/go.tgz
/work/tools/go/bin/go version
```
(Replace `GO_VER` and `GO_SHA256` with the official checksum from `go.dev/dl` for any other Go version.)
Follow-up env: `--env PATH=/work/tools/go/bin:/work/bin:/usr/local/bin:/usr/bin:/bin --env GOCACHE=/work/cache/go-build --env GOPATH=/work/cache/go`

### Python / `uv` (any pinned version + SHA-256 verification)
```sh
set -eu
mkdir -p /work/bin /work/tools/python /work/cache/dl /work/cache/uv
UV_VER="0.6.14"
UV_SHA256="0aaf451c391d3913823bfb8ed354b446dcfd0553a32ed8266611e4181c61fd51"
curl -fsSL "https://github.com/astral-sh/uv/releases/download/${UV_VER}/uv-x86_64-unknown-linux-gnu.tar.gz" -o /work/cache/dl/uv.tgz
echo "${UV_SHA256}  /work/cache/dl/uv.tgz" | sha256sum -c -
tar -xzf /work/cache/dl/uv.tgz -C /work/cache/dl
mv /work/cache/dl/uv-x86_64-unknown-linux-gnu/uv /work/cache/dl/uv-x86_64-unknown-linux-gnu/uvx /work/bin/
chmod +x /work/bin/uv /work/bin/uvx
rm -rf /work/cache/dl/uv*
```
Follow-up env: `--env UV_CACHE_DIR=/work/cache/uv --env UV_PYTHON_INSTALL_DIR=/work/tools/python`

### Node / npm Global CLIs
```sh
mkdir -p /work/tools /work/cache/npm
npm_config_cache=/work/cache/npm npm install -g --prefix /work/tools <pkg>@<version>
```
Binaries land in `/work/tools/bin/`.

### Bun (any pinned version + official `SHASUMS256.txt` verification)
```sh
set -eu
mkdir -p /work/bin /work/cache/dl /work/cache/bun
BUN_VER="1.5.0"
curl -fsSL "https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VER}/bun-linux-x64.zip" -o /work/cache/dl/bun-linux-x64.zip
curl -fsSL "https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VER}/SHASUMS256.txt" -o /work/cache/dl/SHASUMS256.txt
(cd /work/cache/dl && grep ' bun-linux-x64.zip$' SHASUMS256.txt | sha256sum -c -)
unzip -qo /work/cache/dl/bun-linux-x64.zip -d /work/cache/dl
mv /work/cache/dl/bun-linux-x64/bun /work/bin/bun
chmod +x /work/bin/bun
rm -rf /work/cache/dl/bun* /work/cache/dl/SHASUMS256.txt
```

### Rust (user-space `RUSTUP_HOME` & `CARGO_HOME` in `/work`)
Point `RUSTUP_HOME=/work/tools/rustup` and `CARGO_HOME=/work/tools/cargo` before running `rustup-init -y --no-modify-path`.
