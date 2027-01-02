# Full-Loop Workflow B: Direct Remote Execution (No In-Sandbox Agent)

Use this end-to-end playbook when the user wants to run builds, test suites, dependency checks, scripts, or air-gapped verification directly inside AP Sandbox while the local host Agent analyzes results and drives any follow-up iterations.

Keep `--inject-gateway` OFF throughout this workflow.

## Step 1 — Create One Sandbox and Reuse It Across Test + Re-Test
```bash
apsbx create --template <chosen-template> --network <internet|none> \
  --ttl 1800 --idle-timeout 300 --label task=<short-tag> --wait
```
Record `sandbox.id`, `sandbox.deadlineAt`, and `sandbox.idleTimeoutSeconds` (default 300s idle window gives plenty of time to inspect failures and re-test in the same sandbox—do not create/delete a fresh sandbox per command).

## Step 2 — Upload Code & Optional Inputs
- Never `mkdir /work/workspace` before the first directory upload.
- Upload project: `apsbx upload --sandbox <id> --src . --dest /work/workspace`
- For `none` mode with offline dependencies (`vendor/`, wheelhouse, npm cache), see [offline-deps.md](offline-deps.md).

## Step 3 — Install Any Needed Toolchains (Only on `internet` If Missing in Template)
See [toolchains.md](toolchains.md) for zero-sudo user-space install patterns under `/work/tools`, `/work/bin`, and `/work/cache`. Remember:
- Pass `--cwd /work` if installing before `/work/workspace` exists.
- Keep `$HOME` and `/tmp` well under 256 MiB.
- On `none`, never silently switch to `internet` if a tool or dependency is missing—report clearly and offer alternatives.

## Step 4 — Run Commands & Capture Full Reports in `/work/outputs/`
Always pass explicit `--env PATH=...` and cache env vars on every `exec`, and use non-login `sh -c` (never `sh -lc`, since login shells may read `/etc/profile` and overwrite your explicit `PATH`):
```bash
apsbx exec --sandbox <id> --cwd /work/workspace \
  --env PATH=/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin \
  --env GOCACHE=/work/cache/go-build \
  --env GOPATH=/work/cache/go \
  --wait -- sh -c 'go test -v ./... > /work/outputs/round-1.txt 2>&1'
```
Interpret the returned JSON accurately:
- `waitTimedOut: true` → still running remotely; continue with `apsbx wait --sandbox <id> --exec <execId>`.
- `exec.exitCode != 0` with CLI exit `0` → remote command failed; inspect `logPreview` and page with `apsbx logs` (or download `/work/outputs/round-1.txt`) if `moreAvailable: true` or `stdoutTruncated: true`.
- Exit code `10` (`unknown`) → STOP and follow [recovery.md](recovery.md).

## Step 5 — Iterate Inside the Same Sandbox (Within 5-Minute Idle Window)
Upload a candidate patch or replacement file and re-run without recreating the sandbox:
```bash
apsbx upload --sandbox <id> --file ./candidate.patch --dest /work/inputs/candidate.patch
apsbx exec --sandbox <id> --cwd /work/workspace \
  --env PATH=/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin \
  --env GOCACHE=/work/cache/go-build \
  --env GOPATH=/work/cache/go \
  --wait -- sh -c 'git apply /work/inputs/candidate.patch && go test ./... > /work/outputs/round-2.txt 2>&1'
```

## Step 6 — Verify Local Download Before Deleting
Save artifacts into a dedicated local output directory (never overwrite the host Git worktree unless asked):
- Single regular file (≤ 128 MiB):
  `apsbx download --sandbox <id> --remote outputs/round-2.txt --out ./sandbox-outputs/round-2.txt`
- Directory / multiple files (or on old-daemon `503` with `nextAction: "use_export"`):
  `apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs` *(note: preserves the `outputs/` prefix, so files land under `./sandbox-outputs/outputs/...`)*
- **If download/export fails (`exit 7`), DO NOT call `delete`.** Report `deadlineAt` and retry.

## Step 7 — Delete Explicitly & Confirm Terminal State
```bash
apsbx delete --sandbox <id> --wait
```
Confirm `confirmed: true` (`terminated` or `cancelled`).
