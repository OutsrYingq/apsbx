# Large Outputs, Exports, and Lost-Receipt Recovery

## Keeping Logs Out of Model Context

- AP retains up to 16 MiB per stream (192 MiB per sandbox), and each log slice is up to 4 MiB.
- Do **not** dump megabytes of raw logs into agent context. Have commands write detailed reports to `/work/outputs/<unique-name>.txt` and inspect bounded previews first.
- Use `apsbx logs --sandbox <id> --exec <execId> --stream stdout --offset 0 --max-bytes 65536` to page safely, or pass `--out ./local.log` to stream all verified slices directly to disk.

## Choosing `download` vs `export`

- **Single regular file (≤ 128 MiB)**: use `apsbx download --sandbox <id> --remote outputs/report.txt --out ./sandbox-outputs/report.txt`.
  - If an older daemon returns `503 SANDBOX_UNAVAILABLE` (missing `/files` route), this is **not** a missing file — switch to `apsbx export --sandbox <id> --path outputs/report.txt --out-dir ./sandbox-outputs`.
- **Multiple files or directories**: use `apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs`.
  - `apsbx export` verifies the `multipart/mixed` closing boundary, `manifest.complete`, `sandboxId`/`podUid`, `archiveSha256`, every tar entry against the manifest, and the full symlink graph before writing anything.
  - On Windows without symlink privileges, pass `--archive-only --archive-out ./export.tar.gz --manifest-out ./manifest.json` if the export contains symlinks.
- **On any download/export error**: keep the sandbox alive, check `deadlineAt` and `idleTimeoutSeconds`, and retry the read. Never delete the sandbox before confirming local delivery.

## Recovering After Disconnects or Exit Code `10`

`apsbx` persists `Idempotency-Key` metadata locally **before** sending `create`, `upload`, or `exec`.

1. List recent local keys for the current platform/caller:
   `apsbx recover --list`
2. Inspect the original key read-only (never invent a new key to retry an unknown write):
   - Create: `apsbx recover --create-key <key>`
   - Upload: `apsbx recover --sandbox <id> --upload-key <key>`
   - Exec: `apsbx recover --sandbox <id> --exec-key <key>`
3. If an exec is `running`, resume observation with `apsbx wait --sandbox <id> --exec <execId>`.
4. If the sandbox is `writeFenced: true`, either wait briefly for background convergence (`recover` again) or explicitly abandon the sandbox with `apsbx delete --sandbox <id> --wait` (delete is never blocked by `writeFenced`).
