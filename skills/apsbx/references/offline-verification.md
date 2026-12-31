# Offline Verification Playbook (`--network none`)

Use `--network none` whenever the user requests air-gapped verification, untrusted code execution, or independent re-testing of patches produced elsewhere.

## Hard Rules

- **Never** silently upgrade `none` to `internet` or `gateway-only`.
- `none` blocks DNS (`:53`), all public IPs, and all cluster services including the model gateway. A nested Agent cannot run inside a `none` sandbox (use `gateway-only` for air-gapped nested Agents).
- Having a compiler preinstalled in a template does **not** mean third-party dependencies are present. If dependencies are missing in `none`, report clearly what offline bundle is needed (`vendor/`, wheelhouse, or offline store) instead of switching networks.

## Supplying Offline Dependencies

Upload dependencies into `/work/workspace` (if committed) or `/work/inputs/...` (separate from source):

### Go
- With `vendor/` inside the repo:
  ```bash
  apsbx exec --sandbox <id> --cwd /work/workspace \
    --env GOPROXY=off --env GOCACHE=/work/cache/go-build \
    --wait -- go test -mod=vendor ./...
  ```
- With an uploaded module cache (`/work/inputs/gomodcache`):
  ```bash
  apsbx upload --sandbox <id> --src ./offline-gomodcache --dest /work/inputs/gomodcache
  apsbx exec --sandbox <id> --cwd /work/workspace \
    --env GOMODCACHE=/work/inputs/gomodcache --env GOPROXY=off --env GOCACHE=/work/cache/go-build \
    --wait -- go test ./...
  ```

### Python
```bash
apsbx upload --sandbox <id> --src ./wheelhouse --dest /work/inputs/wheels
apsbx exec --sandbox <id> --cwd /work/workspace \
  --env UV_CACHE_DIR=/work/cache/uv \
  --wait -- sh -lc 'python3 -m venv /work/tools/venv && /work/tools/venv/bin/pip install --no-index --find-links /work/inputs/wheels -r requirements.txt && /work/tools/venv/bin/pytest'
```

### Node / npm
Upload a pre-populated offline cache to `/work/inputs/npm-cache` and run:
```bash
apsbx exec --sandbox <id> --cwd /work/workspace \
  --env npm_config_cache=/work/inputs/npm-cache \
  --wait -- npm ci --offline
```

## Independent Patch Re-Verification Pattern

When re-verifying code or patches generated in a networked or gateway-enabled sandbox:
1. Export/download only the patch or clean source artifacts to a host folder.
2. Create a **new** sandbox with `--network none`.
3. Upload the trusted clean base repo + trusted test suite to `/work/workspace`, and upload the patch to `/work/inputs/candidate.patch` (never upload prior `$HOME`, agent config, or secrets).
4. Apply the patch and run bounded tests, writing the full report to `/work/outputs/verify-report.txt`.
5. Download the report, confirm SHA-256, delete the sandbox, and report **process exit code**, **artifact delivery**, and **test verdict** separately.
