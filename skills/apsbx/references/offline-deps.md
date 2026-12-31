# Offline Dependencies & Independent Verification (`--network none`)

Use `--network none` for air-gapped verification or independent re-testing of patches without any network egress.

## Hard Rules

- **Never** silently upgrade `none` to `internet` or `gateway-only`.
- `none` blocks DNS, public internet, and AP Model Gateway—no in-sandbox Agent can run in `none`.
- Preinstalled language compilers in a template do **not** mean project third-party dependencies are present. Supply dependencies via `/work/workspace` or `/work/inputs/...`.

## Offline Dependency Patterns

- **Go (`vendor/` or uploaded `GOMODCACHE`)**:
  ```bash
  apsbx exec --sandbox <id> --cwd /work/workspace \
    --env GOPROXY=off --env GOCACHE=/work/cache/go-build \
    --wait -- go test -mod=vendor ./...
  ```
- **Python (wheelhouse in `/work/inputs/wheels`)**:
  ```bash
  apsbx upload --sandbox <id> --src ./wheelhouse --dest /work/inputs/wheels
  apsbx exec --sandbox <id> --cwd /work/workspace \
    --wait -- sh -lc 'python3 -m venv /work/tools/venv && /work/tools/venv/bin/pip install --no-index --find-links /work/inputs/wheels -r requirements.txt && /work/tools/venv/bin/pytest'
  ```
- **Node (offline npm cache in `/work/inputs/npm-cache`)**:
  ```bash
  apsbx upload --sandbox <id> --src ./offline-npm-cache --dest /work/inputs/npm-cache
  apsbx exec --sandbox <id> --cwd /work/workspace \
    --env npm_config_cache=/work/inputs/npm-cache \
    --wait -- npm ci --offline
  ```

## Independent Patch Verification Pattern

1. Create a fresh `--network none` sandbox.
2. Upload the clean trusted repo + tests to `/work/workspace` and the candidate patch to `/work/inputs/candidate.patch` (never prior `$HOME`, Agent configs, or secrets).
3. Apply the patch, run tests writing the full report to `/work/outputs/verify-report.txt`, download and verify SHA-256, then `apsbx delete --sandbox <id> --wait`.
