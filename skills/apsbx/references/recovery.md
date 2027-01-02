# Incident Recovery, Output Rescue & Safe Cleanup

Use this guide whenever an `apsbx` command was interrupted, returned exit code `10` (`unknown`), hit `409 SANDBOX_WRITE_FENCED`, dropped during slow upload, failed during download/export, or left an unknown sandbox behind.

## 1. Golden Rules

1. **Never invent a new `Idempotency-Key` to retry an unknown `create`, `upload`, or `exec`.** Unknown is NOT failure. Always inspect the original key read-only first.
2. **Never run `apsbx delete` while rescuing outputs or after a failed `download`/`export`.** Deleting destroys the pod's `emptyDir` permanently (`410`).
3. **Local Ctrl+C or terminal exit does NOT stop a remote `exec`.** Check its live state first.
4. **Never treat `404 SANDBOX_NOT_FOUND` as proof a write never landed** (it also covers wrong caller, wrong base URL, or expired 24h retention).
5. **Confirm with the user before deleting any sandbox not created in the current session**—labels are not unique locks.

## 2. Recovery Sequence

### Step 1 — Locate the exact key or sandbox
- If you have `nextCommand` from exit code `10`, run it verbatim (`apsbx recover --create-key ...`, `--upload-key ...`, or `--exec-key ...`).
- If the terminal closed and you lost the ID/key:
  ```bash
  apsbx recover --list                    # scoped to current AP_BASE_URL + caller token (fails closed if token missing)
  apsbx recover --list --sandbox <id>     # narrow to a single sandbox in multi-sandbox runs
  apsbx recover --list --all-callers      # explicit opt-in for offline inspection or after dual-key rotation
  apsbx list --state ready
  apsbx history --sandbox <id>
  ```

### Step 2 — Interpret `recover` results deterministically

| Returned State | Meaning | Exact Next Action |
| --- | --- | --- |
| `create` → `queued` / `provisioning` | Still starting | Poll `apsbx inspect --sandbox <id>` until `ready` |
| `create` → `ready` | Created! | Continue with `--sandbox <id>` |
| `upload` → `committed` | Already published | Do NOT re-upload; proceed |
| `upload` → `starting` / `unknown` | Still streaming or converging after proxy drop | Wait 5–10s and re-run `apsbx recover --sandbox <id> --upload-key <key>` (~30s window) |
| `upload` → `failed` (e.g. `UPLOAD_NOT_RECEIVED`) | Confirmed not published | Fix cause (shrink payload / check proxy timeout) and upload with a **new** key |
| `exec` → `running` | Still executing remotely | Run `apsbx wait --sandbox <id> --exec <execId>` (or `apsbx kill` ONLY if user wants to stop it) |
| `exec` → `succeeded` / `failed` / `timed_out` | Already finished | Read bounded logs (`apsbx logs`) and rescue `/work/outputs` |
| `exec` → `not_started` | Confirmed never dispatched | Safe to submit with a **new** key |
| `exec` → `unknown` | CP background reconciliation in progress (30s window) | Wait 5–10s and re-run `apsbx recover --sandbox <id> --exec-key <key>` |

### Step 3 — Handle `409 SANDBOX_WRITE_FENCED`
1. Inspect the pending key via `apsbx recover --list` + `apsbx recover ...`.
2. Wait up to ~30 seconds for CP background convergence to clear `writeFenced`.
3. If the user wants to abandon the sandbox immediately, `apsbx delete --sandbox <id> --wait` is **never** blocked by `writeFenced`.

### Step 4 — Rescue outputs before `deadlineAt`
Check `sandbox.contentAvailable`, `sandbox.deadlineAt`, and `sandbox.idleTimeoutSeconds` via `apsbx inspect --sandbox <id>`:
- If `contentAvailable == true`:
  - Single file: `apsbx download --sandbox <id> --remote outputs/<file> --out ./sandbox-outputs/<file>`
  - Full directory (or on old-daemon `503` with `nextAction: "use_export"`): `apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs`
  - On Windows without symlink privileges, rescue the verified archive intact:
    `apsbx export --sandbox <id> --path outputs --archive-only --archive-out ./sandbox-outputs/export.tar.gz --manifest-out ./sandbox-outputs/manifest.json`
  - Save full logs without flooding context:
    `apsbx logs --sandbox <id> --exec <execId> --stream stdout --out ./sandbox-outputs/stdout.log`
- If `contentAvailable == false` (`410`): online files and logs are permanently gone; only historical metadata remains for 24h.

### Step 5 — Safe orphan cleanup
List active sandboxes (`apsbx list --state ready` and `--state queued`), show the user `id`, `labels`, `network`, `createdAt`, and `deadlineAt`, and run `apsbx delete --sandbox <id> --wait` only after confirming no outputs need rescue and getting user approval for unfamiliar sandboxes.
