---
name: apsbx-remote-agent
description: Run a coding Agent (Codex, OMP, Pi, or another CLI Agent) INSIDE an ephemeral AP Sandbox pod via `apsbx`, manage network/gateway auth (`gateway-only`, `internet-gateway`, or `internet`), initialize clean diff baselines, observe long runs, run multi-round follow-ups, and safely bring back verified patches and reports. Use ONLY when the user explicitly asks to run a coding Agent inside an AP Sandbox. Do NOT use for ordinary local Agent work, permanent AP resident workers, or direct non-Agent commands in AP Sandbox (use `apsbx` for direct commands without an in-sandbox Agent).
---

# Running an Agent Inside AP Sandbox (`apsbx-remote-agent`)

Use this skill when the user wants to run a coding Agent (such as Codex, OMP, or Pi) **inside** an AP Sandbox pod—giving the remote Agent full freedom to inspect files, install dependencies, edit code, and run tests inside an isolated Linux environment while returning verified patches and reports to the host.

This skill defines the deterministic execution workflow; **the user decides** which Agent, model, and network mode to use.

## 1. Network Mode Rules (Read Carefully Before Creating)

**`--network none` is NEVER a valid choice for an in-sandbox Agent.** `none` blocks DNS, public internet, and the AP model gateway, so no Agent inside the pod can reach any model.

First run `apsbx doctor` and `apsbx templates` to check `capabilities.allowedNetworks`, `capabilities.modelCapabilityEnabled`, `limits.ttlSeconds.max`, `limits.execTimeoutSeconds.max`, and which templates exist. Then match the user's requirement to the exact network mode:

| Mode | AP Model Gateway (`--inject-gateway`) | Public Internet | When It Applies |
| --- | --- | --- | --- |
| **`gateway-only`** | Yes (`AP_GATEWAY_URL` + `AP_GATEWAY_TOKEN`) | No | Template image **already includes** the target Agent and needed toolchain, and the task needs no external network access (air-gapped Agent execution through AP Gateway). |
| **`internet-gateway`** | Yes (`AP_GATEWAY_URL` + `AP_GATEWAY_TOKEN`) | Yes | Template is a general base image (e.g. `node:24`), so the sandbox installs the Agent/toolchains/dependencies on the fly while all model calls stay on AP Gateway (no upstream model keys inside the pod). |
| **`internet`** | **No** (do NOT pass `--inject-gateway`, or AP returns `422`) | Yes | The user explicitly wants the in-sandbox Agent to call an external/public model endpoint directly instead of AP Gateway, using a user-provided temporary/scoped external credential. Never upload high-privilege long-lived host keys or personal home directories. |

Hard rules:
- Never silently switch network modes (e.g. do not upgrade `gateway-only` to `internet-gateway` without user confirmation).
- On `gateway-only`, if a required Agent binary or toolchain is missing in the template, stop and report the missing dependency—do not try to `curl`/`npm install` or change network silently.
- Ask the user for confirmation before spending model quota or uploading private/sensitive repositories to a networked sandbox, unless they already authorized it in this request.

## 2. Choose the Verified Agent Playbook

Load the matching reference before building commands—do **not** guess CLI flags:
- **Codex CLI** (`0.179.0` verified): [references/codex.md](references/codex.md)
- **OMP** (`@oh-my-pi/pi-coding-agent@19.8.9` + Bun `1.5.0` verified): [references/omp.md](references/omp.md)
- **Pi CLI or another Agent / newer version**: run `apsbx exec ... -- <agent> --help` and a 10-second `"Reply with exactly: OK"` smoke test first to verify writable state paths, config format, non-interactive flags, and gateway protocol compatibility before launching a long coding run.

### Inner Agent Sandbox vs Kubernetes PSA `restricted` (Important)

AP Sandbox pods already run inside Kubernetes **PSA `restricted`** (`allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile: RuntimeDefault`, `readOnlyRootFilesystem: true`, non-root `uid=1000`, and strict `NetworkPolicy`).

Some Agents (notably **Codex CLI**) attempt to spin up an inner Linux sandbox (`bubblewrap` / `CLONE_NEWUSER` user namespaces / Landlock), which can conflict with `RuntimeDefault` (`EPERM`) or block writes outside `/work/workspace` (such as `/work/outputs`).

- **Do not disable an Agent's inner sandbox silently by default.**
- **When an inner-sandbox conflict occurs** (`EPERM`, user namespace / `bwrap` failure, or inner sandbox rejecting `/work/outputs` / `/work/cache`):
  1. Do **not** retry the same failing invocation in a loop, and never ask to weaken AP's Pod PSA `restricted` baseline.
  2. Explain clearly to the user that the Agent's inner sandbox conflicts with the Pod's PSA `restricted` (`RuntimeDefault`) boundary while the outer AP Sandbox Pod still enforces container, filesystem, UID, and network isolation.
  3. **With the user's explicit confirmation**, disable the Agent's inner sandbox for that run (e.g. Codex `--dangerously-bypass-approvals-and-sandbox` or matching `sandbox_mode` in `config.toml`) and proceed cleanly.

## 3. Full End-to-End Execution Workflow

### Step 1 — Create the sandbox with realistic TTL and Exec budgets
Remote Agent tasks often take 5–30+ minutes. Do **not** rely on the default 300s exec timeout for complex work—size `--ttl` and `--timeout` within `capabilities.limits`:
```bash
apsbx create --template <name> --network <gateway-only|internet-gateway|internet> \
  --ttl 3600 --idle-timeout 300 --label task=<short-tag> --wait
```
Save `sandbox.id`, `sandbox.deadlineAt`, and `sandbox.execMaxTimeoutSeconds`.

### Step 2 — Separate workspace, agent config, and prompt inputs
1. **Workspace (`/work/workspace`)**:
   - Preview scope first: `apsbx upload --src . --dry-run`.
   - Upload project files: `apsbx upload --sandbox <id> --src . --dest /work/workspace`.
   - Never `mkdir /work/workspace` before this first directory upload (`409 SANDBOX_UPLOAD_TARGET_EXISTS`).
2. **Agent config & prompts (`/work/inputs/...`)**:
   - Keep config and prompts strictly outside `/work/workspace` so the remote Agent never mixes them into code diffs or exported patches:
     - `apsbx upload --sandbox <id> --src ./agent-config --dest /work/inputs/agent-config`
     - `apsbx upload --sandbox <id> --file ./prompt-round-001.txt --dest /work/inputs/prompt-round-001.txt`

### Step 3 — Prepare environment & baseline diff commit (Non-Gateway Exec)
Before invoking the remote Agent, run one setup `exec` (keep `--inject-gateway` **OFF**) via `--stdin-file ./setup.sh --wait -- sh -s`:
1. If using `internet-gateway` or `internet`, install any missing Agent/toolchains into `/work/tools` and `/work/bin` (all caches and temp downloads in `/work/cache`; delete tarballs immediately so `$HOME`/`/tmp` 256 MiB volumes never hit `ENOSPC`).
2. **Create a clean local baseline commit inside `/work/workspace`** so `git diff` accurately captures every file edit and new file even though `apsbx upload` excluded host `.git/`:
   ```sh
   set -eu
   cd /work/workspace
   if [ ! -d .git ]; then
     git init -q
     git config user.name "ap-sandbox"
     git config user.email "sandbox@example.invalid"
     git add -A
     git commit -q --allow-empty -m "sandbox-baseline"
   fi
   ```
3. Verify tool versions (`codex --version` / `omp --version`, `go version`, etc.) before spending model calls.

### Step 4 — Run the remote Agent (Explicit Timeout + Unique Output Files)
- For `gateway-only` and `internet-gateway`, pass `--inject-gateway`. (For `internet` direct mode, omit `--inject-gateway`.)
- Pass `PATH` and cache env vars explicitly on every `exec` (env vars never persist across `exec`s; never pass `HOME`, `TMPDIR`, or `AP_*`).
- Always use **fresh unique filenames per round** under `/work/outputs/`:
  - `/work/outputs/round-001.md` — final Agent answer/report
  - `/work/outputs/round-001.stderr.log` — stderr diagnostics
  - `/work/outputs/changes-001.patch` — complete unified diff (including newly created files!)
  - `/work/outputs/changed-files-001.txt` — `git status --short`
- Capture newly created untracked files into the patch cleanly after the Agent finishes:
  ```sh
  cd /work/workspace
  git status --short > /work/outputs/changed-files-001.txt || true
  git add -N . || true
  git diff > /work/outputs/changes-001.patch || true
  ```
- Note on Gateway Tokens: AP's Gateway Token is scoped to the sandbox; omitting `--inject-gateway` on a later exec does not revoke an already-issued sandbox grant. If the AP Gateway restarts mid-sandbox, a model call may fail with `401`—do not blindly auto-retry; report it to the user.

### Step 5 — Observe long runs, handle interruption, and iterate
- **Long run (`waitTimedOut: true`)**: the remote Agent is **still running** (local wait expired, process was NOT killed). Resume watching with:
  ```bash
  apsbx wait --sandbox <id> --exec <execId>
  ```
  You may inspect incremental output without stopping the run using `apsbx logs --sandbox <id> --exec <execId> --stream stdout --offset <n>`.
- **Exit code `10` (`unknown`) or disconnect**: **STOP. Never re-send the Agent prompt with a new key.** Switch to `apsbx-recover` and run `apsbx recover --sandbox <id> --exec-key <opKey>`.
- **Explicit stop**: `apsbx kill --sandbox <id> --exec <execId>` stops only the active Agent turn and preserves the sandbox so you can still inspect logs, rescue partial diffs, or start another round.
- **Multi-round follow-up (within the 5-minute idle window)**:
  1. Download and inspect `outputs/round-001.md` and `outputs/changes-001.patch` (never trust a truncated log tail or assume a killed/failed turn wrote complete output).
  2. Optionally run a plain verification `exec` (e.g. `go test ./...`) in the same sandbox to verify the remote Agent's edits directly.
  3. If another Agent turn is needed, upload `./prompt-round-002.txt` to `/work/inputs/prompt-round-002.txt`, use the explicit native session ID (see Agent playbook; never guess with `--last`), and write to fresh `round-002.md` / `changes-002.patch`.

### Step 6 — Deliver verified artifacts & optional independent re-verification
1. Download or export **only** `/work/outputs` (and selected workspace deliverables if needed) into a dedicated local directory (e.g. `./sandbox-outputs/`). **Never export `$HOME` or `/work/inputs`** (which may contain rendered configs or tokens).
   ```bash
   apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs
   ```
   (Use `apsbx download --sandbox <id> --remote outputs/round-001.md --out ./sandbox-outputs/round-001.md` for a single file; on old-daemon `503` with `nextAction: "use_export"`, switch to `export`.)
2. **If download/export fails (`exit 7`), DO NOT call `delete`.** Keep the sandbox alive, report `deadlineAt`, and retry reading.
3. Once verified on host disk, release cleanly:
   ```bash
   apsbx delete --sandbox <id> --wait
   ```
4. **Optional independent verification**: if the user wants untrusted remote Agent edits verified independently, spin up a clean sandbox (e.g. `--network none` with vendor/offline deps, or a fresh sandbox without agent configs), apply `changes-001.patch` to a clean base checkout, and run trusted tests.
5. **Report clearly with 4 separate facts**:
   - Remote Agent process status & `exitCode` (`source: "sandbox"`)
   - Artifacts verified & saved locally (paths + SHA-256)
   - What the remote Agent changed (`changed-files-001.txt`)
   - Independent test result (if run)

## 4. Fast Troubleshooting Inside the Sandbox

| Failure | Likely Cause | Exact Fix |
| --- | --- | --- |
| `422 SANDBOX_INJECT_GATEWAY_DISALLOWED` | Sandbox was created with `none` or `internet` | Recreate with `gateway-only` or `internet-gateway` to use AP Gateway |
| `403 protocol_not_allowed` from AP Gateway | Agent sent `/v1/chat/completions` or `/v1/messages` while AP Sandbox only authorized `responses` | Switch provider `api` to `openai-responses` (or upgrade AP gateway multi-protocol authorization) |
| Model call returns `401` mid-sandbox | AP Gateway restarted and dropped in-memory grant | Do not auto-retry blindly; report to user and start a fresh sandbox if needed |
| `No space left on device` (`ENOSPC`) | `$HOME` or `/tmp` (256 MiB) filled up | Move tools/caches/downloads to `/work/tools` & `/work/cache`; delete tarballs after extract |
| Empty `changes-001.patch` | `/work/workspace` had no `.git` baseline before Agent ran | Run the baseline `git init && git add -A && git commit` step before running the Agent |
| `EPERM` / `bwrap` / user namespace failure | Agent inner sandbox conflicts with Pod PSA `restricted` (`RuntimeDefault`) | Do not loop; explain outer Pod isolation to the user and, after explicit confirmation, disable the Agent's inner sandbox flag/mode |
| `Bun runtime must be >= 1.4.4` (OMP) | Older Bun binary installed | Upgrade `/work/bin/bun` to `1.5.0+` |
