# Installing Toolchains in AP Sandbox

AP Sandbox pods run as non-root with `readOnlyRootFilesystem: true` and `capabilities.drop: ["ALL"]`. Do **not** assume `sudo`, `apt`, or writable `/usr/local`.

## Writable Layout

- `/work/tools` — unpacked user-space toolchains (Go, Node, npm global prefixes)
- `/work/bin` — helper binaries
- `/work/cache` — build and package caches (`GOCACHE`, `GOPATH`, `UV_CACHE_DIR`, `npm_config_cache`)
- `/work/outputs` — reports, patches, and deliverables to download/export
- `/work/workspace` and `/work/inputs` — uploaded on demand (do not `mkdir /work/workspace` before the first directory upload)
- `/tmp` and `$HOME` — small ephemeral volumes (often 256 MiB); keep large caches under `/work/cache`.

## Key Rules

- Never set `--inject-gateway` during tool installation.
- `export PATH=...` inside one `exec` does **not** persist to the next `exec`, and login shells may reset `PATH`. Pass explicit binary paths or `--env PATH=...` on every `exec`.
- If you install tools before uploading `/work/workspace`, pass `--cwd /work`.
- Verify checksums when downloading release tarballs.

## Examples (`--network internet`)

### Go (pinned tarball)

```bash
apsbx exec --sandbox "$ID" --cwd /work --wait -- sh -lc '
  set -eu
  curl -fsSL "https://go.dev/dl/go1.24.2.linux-amd64.tar.gz" -o /tmp/go.tgz
  echo "<expected-sha256>  /tmp/go.tgz" | sha256sum -c -
  tar -C /work/tools -xzf /tmp/go.tgz
  rm -f /tmp/go.tgz
  /work/tools/go/bin/go version
'
```

Run tests with explicit cache dirs and `PATH`:

```bash
apsbx exec --sandbox "$ID" --cwd /work/workspace \
  --env PATH=/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin \
  --env GOCACHE=/work/cache/go-build \
  --env GOPATH=/work/cache/go \
  --wait -- sh -lc 'go test ./... 2>&1 | tee /work/outputs/test-report.txt'
```

### Node / npm (user-space prefix)

```bash
apsbx exec --sandbox "$ID" --cwd /work \
  --env npm_config_cache=/work/cache/npm \
  --wait -- sh -lc 'npm install -g --prefix /work/tools <pkg>@<version>'
```

### Python / `uv`

Install a pinned `uv` binary into `/work/bin` and point `UV_CACHE_DIR=/work/cache/uv` and `UV_PYTHON_INSTALL_DIR=/work/tools/python`.
