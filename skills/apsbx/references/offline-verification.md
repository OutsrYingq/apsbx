# Offline Verification (`--network none`)

Use `--network none` whenever the user requests offline/air-gapped verification or independent re-testing of untrusted outputs.

## Strict Boundaries

- Never silently upgrade `none` to `internet` or `gateway-only`.
- `gateway-only` is **not** offline (it grants controlled model gateway access).
- A preinstalled language toolchain in an offline template does **not** guarantee third-party project dependencies exist inside the image.

## Preparing Offline Dependencies

Upload dependencies explicitly into `/work/workspace` or `/work/inputs/...` before running tests:

- **Go**: commit or upload `vendor/` and run `go test -mod=vendor ./...`, or upload a pre-populated module cache to `/work/inputs/gomodcache` and pass `--env GOMODCACHE=/work/inputs/gomodcache --env GOPROXY=off`.
- **Python**: upload a wheelhouse to `/work/inputs/wheels` and install with `--no-index --find-links /work/inputs/wheels`.
- **Node**: upload an offline npm/pnpm store to `/work/inputs/npm-store` and run with `--offline`.

## Independent Re-Verification Pattern

If you assembled dependencies or generated patches in a networked or gateway-enabled sandbox:

1. Export/download only the verified source + patch artifacts to the host.
2. Create a **new** sandbox with `--network none`.
3. Upload the clean source, trusted tests, and patch (never credentials or prior agent home directories).
4. Run bounded tests and report process exit code, artifact delivery, and test pass/fail separately.
