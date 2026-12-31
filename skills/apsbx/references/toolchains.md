# Zero-Sudo Toolchain Installation Recipes (`/work/tools` & `/work/bin`)

AP Sandbox containers run as non-root with `readOnlyRootFilesystem: true` and `capabilities.drop: ["ALL"]`. `sudo` and `apt` do not work. Always install into `/work/tools` and `/work/bin`, put caches and temp downloads under `/work/cache`, and delete downloaded tarballs immediately.

**Best practice for multi-line installs**: write the shell script to a local temp file with LF line endings and run:
```bash
apsbx exec --sandbox <id> --cwd /work --timeout 600 --stdin-file ./install.sh --wait -- sh -s
```
Keep `--inject-gateway` OFF during tool installation.

## Directory & Env Convention

Always pass these on every follow-up `exec` that uses installed tools:
- `--env PATH=/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin`
- Go: `--env GOCACHE=/work/cache/go-build --env GOPATH=/work/cache/go`
- Python / `uv`: `--env UV_CACHE_DIR=/work/cache/uv --env UV_PYTHON_INSTALL_DIR=/work/tools/python`
- Node / npm: `--env npm_config_cache=/work/cache/npm`
- Bun: `--env BUN_INSTALL=/work/tools/bun --env BUN_INSTALL_CACHE_DIR=/work/cache/bun`

Never override `HOME`, `TMPDIR`, or `AP_*` (AP rejects them with `400`).

## 1. Go (pinned official tarball)

```sh
set -eu
mkdir -p /work/tools /work/cache/dl /work/cache/go-build /work/cache/go
GO_VER="1.24.2"
curl -fsSL "https://go.dev/dl/go${GO_VER}.linux-amd64.tar.gz" -o /work/cache/dl/go.tgz
# Verify SHA-256 when pinning strictly:
# echo "<expected-sha256>  /work/cache/dl/go.tgz" | sha256sum -c -
tar -C /work/tools -xzf /work/cache/dl/go.tgz
rm -f /work/cache/dl/go.tgz
/work/tools/go/bin/go version
```

## 2. Python + `uv` (no `curl | sh` into `$HOME`)

```sh
set -eu
mkdir -p /work/bin /work/tools/python /work/cache/dl /work/cache/uv
UV_VER="0.6.14"
curl -fsSL "https://github.com/astral-sh/uv/releases/download/${UV_VER}/uv-x86_64-unknown-linux-gnu.tar.gz" -o /work/cache/dl/uv.tgz
tar -xzf /work/cache/dl/uv.tgz -C /work/cache/dl
mv /work/cache/dl/uv-x86_64-unknown-linux-gnu/uv /work/cache/dl/uv-x86_64-unknown-linux-gnu/uvx /work/bin/
chmod +x /work/bin/uv /work/bin/uvx
rm -rf /work/cache/dl/uv*
/work/bin/uv --version
```

Run tests with `uv`:
```bash
apsbx exec --sandbox <id> --cwd /work/workspace \
  --env PATH=/work/bin:/usr/local/bin:/usr/bin:/bin \
  --env UV_CACHE_DIR=/work/cache/uv \
  --env UV_PYTHON_INSTALL_DIR=/work/tools/python \
  --wait -- /work/bin/uv run pytest
```

## 3. Node / npm User-Space Packages

```sh
set -eu
mkdir -p /work/tools /work/cache/npm
npm_config_cache=/work/cache/npm npm install -g --prefix /work/tools <pkg>@<version>
```
Installed binaries land in `/work/tools/bin/`.

## 4. Bun (pinned release zip into `/work/bin`)

```sh
set -eu
mkdir -p /work/bin /work/cache/dl /work/cache/bun
BUN_VER="1.5.0"
curl -fsSL "https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VER}/bun-linux-x64.zip" -o /work/cache/dl/bun.zip
unzip -qo /work/cache/dl/bun.zip -d /work/cache/dl
mv /work/cache/dl/bun-linux-x64/bun /work/bin/bun
chmod +x /work/bin/bun
rm -rf /work/cache/dl/bun*
/work/bin/bun --version
```

## Space Check Tip

If a multi-toolchain setup feels tight on `/work` (default 4 GiB), check usage at the end of install:
```sh
du -sh "$HOME" /tmp /work/tools /work/bin /work/cache
```
Clean `/work/cache/npm` or `/work/cache/dl` after install if needed.
