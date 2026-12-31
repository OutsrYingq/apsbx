---
name: apsbx-recover
description: Recover from `apsbx` / AP Sandbox disconnects, terminal crashes, exit code `10` (`unknown` / `SANDBOX_OPERATION_UNKNOWN`), `409 SANDBOX_WRITE_FENCED`, slow upload timeouts, interrupted downloads, or forgotten sandboxes. Use ONLY when an AP Sandbox / `apsbx` operation failed, disconnected, or needs artifact rescue/cleanup. Do NOT use for git recovery, local process crashes, or non-sandbox network issues.
---

# AP Sandbox Incident Recovery & Cleanup (`apsbx-recover`)

Use this skill whenever an `apsbx` command was interrupted, returned exit code `10` (`unknown`), hit `writeFenced`, failed during upload/download, or left an unknown sandbox running.

## 1. Golden Rules (Prevent Data Loss and Duplicate Side Effects)

1. **Never invent a new `Idempotency-Key` to retry an unknown `create`, `upload`, or `exec`.** Unknown is NOT failure. Always inspect the original key read-only first.
2. **Never run `apsbx delete` while trying to rescue outputs or after a failed `download`/`export`.** Deleting destroys the pod's `emptyDir` permanently (`410 SANDBOX_CONTENT_UNAVAILABLE`).
3. **Local Ctrl+C or terminal exit does NOT stop a remote `exec`.** Check whether it is still running before doing anything else.
4. **Never treat `404 SANDBOX_NOT_FOUND` as proof a write never landed** (it can also mean wrong caller, wrong base URL, or expired 24h retention).
5. **Confirm with the user before deleting any sandbox you did not create in the current session**—labels are not unique locks.

## 2. Recovery Decision Tree

### Case A — You have a `nextCommand` from exit code `10` (`unknown`)
Run the returned `nextCommand` verbatim (pure read-only GET, does not re-send payloads or renew idle timeout):
- Create key: `apsbx recover --create-key <createKey>`
- Upload key: `apsbx recover --sandbox <id> --upload-key <uploadKey>`
- Exec key: `apsbx recover --sandbox <id> --exec-key <opKey>`

### Case B — Terminal closed / you lost the `sandboxId` or key
1. Inspect the local non-sensitive recovery journal for the current platform scope:
   ```bash
   apsbx recover --list
   ```
   Pick the latest matching record (`opType`, `key`, `sandboxId`, `execId`, `lastStatus`).
2. Cross-check live sandboxes on the control plane:
   ```bash
   apsbx list --state ready
   # Or filter by labels used at creation:
   apsbx list --label task=<tag>
   ```
3. Check the sandbox's exec history (read-only, does not renew idle):
   ```bash
   apsbx history --sandbox <id>
   ```

### Case C — Interpreting what `recover` returns

| Observed State | Meaning | Exact Next Action |
| --- | --- | --- |
| `create` → `sandbox.state == "queued"` or `"provisioning"` | Still starting | Poll `apsbx inspect --sandbox <id>` until `ready` |
| `create` → `sandbox.state == "ready"` | Creation succeeded! | Continue normally using `--sandbox <id>` |
| `upload` → `status == "committed"` | Upload already committed | Do NOT re-upload; proceed to `exec` |
| `upload` → `status == "starting"` or `"unknown"` | Still streaming or converging after proxy drop | Wait 5–10s and re-run `apsbx recover --sandbox <id> --upload-key <key>` (converges within ~30s) |
| `upload` → `status == "failed"` (e.g. `UPLOAD_NOT_RECEIVED`) | Confirmed not published | Safe to fix cause (e.g. shrink payload / check proxy timeout) and upload with a **new** key |
| `exec` → `status == "running"` | Remote command is still running | Run `apsbx wait --sandbox <id> --exec <execId>` (or `apsbx kill --sandbox <id> --exec <execId>` ONLY if user wants to stop it) |
| `exec` → `status == "succeeded"` / `"failed"` / `"timed_out"` | Remote command already finished | Read bounded logs (`apsbx logs`) and rescue `/work/outputs` |
| `exec` → `status == "not_started"` | Confirmed never dispatched to daemon | Safe to submit with a **new** key |
| `exec` → `status == "unknown"` | CP background reconciliation in progress (30s window) | Wait 5–10s and re-run `apsbx recover --sandbox <id> --exec-key <key>` |

### Case D — `409 SANDBOX_WRITE_FENCED`
The sandbox has an unconverged `starting`/`unknown` operation; new writes and reads are temporarily fenced.
1. Run `apsbx inspect --sandbox <id>` and `apsbx recover` on the pending key from `apsbx recover --list`.
2. Wait up to ~30 seconds for CP background convergence to clear `writeFenced`.
3. If the user wants to abandon the sandbox immediately, `apsbx delete --sandbox <id> --wait` is **never** blocked by `writeFenced`.

### Case E — Rescuing outputs before `deadlineAt` or idle expiry
Check `sandbox.contentAvailable`, `sandbox.deadlineAt`, and `sandbox.idleTimeoutSeconds` via `apsbx inspect --sandbox <id>`:
1. If `contentAvailable == true`:
   - Rescue single file: `apsbx download --sandbox <id> --remote outputs/<file> --out ./sandbox-outputs/<file>`
   - Rescue full directory (or if `download` returns `503` on an older daemon): `apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs`
   - On Windows without symlink privileges, if `export` fails on a symlink, rescue the verified archive without extracting:
     `apsbx export --sandbox <id> --path outputs --archive-only --archive-out ./sandbox-outputs/export.tar.gz --manifest-out ./sandbox-outputs/manifest.json`
   - Rescue full logs directly to disk without flooding context:
     `apsbx logs --sandbox <id> --exec <execId> --stream stdout --out ./sandbox-outputs/stdout.log`
2. If `contentAvailable == false` (`410`): online files and logs are permanently gone; only historical metadata (`inspect`, `history`, `recover`) remains readable during the 24h retention window.

### Case F — Safe Cleanup of Orphaned Sandboxes
1. List active sandboxes: `apsbx list --state ready` (and `apsbx list --state queued`).
2. Show the user each candidate's `id`, `labels`, `network`, `createdAt`, and `deadlineAt`.
3. Only after confirming no outputs still need rescue (and confirming with the user for sandboxes not created in this session), release explicitly:
   ```bash
   apsbx delete --sandbox <id> --wait
   ```
