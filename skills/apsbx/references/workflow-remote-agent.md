# Full-Loop Workflow A: Running ANY Coding Agent Inside AP Sandbox

Use this end-to-end playbook once the user chooses to run a coding Agent **inside** an AP Sandbox pod.

**Agent & Configuration Freedom**: This workflow works with **any** Linux CLI coding Agent (Codex, OMP, Pi, Claude Code, OpenCode, Aider, custom in-house Agents, or any specific version/fork) and **any** custom Agent configuration, skills, rules, or model setup. If the user picked OMP or Codex, you may also consult the verified example cards ([agent-omp.md](agent-omp.md), [agent-codex.md](agent-codex.md)); for any other Agent or version, follow the universal discovery + 10-second smoke pattern below—never guess flags.

## 1. Network Mode Gate

- **`--network none` is NEVER valid** (blocks all models).
- **`gateway-only`**: uses AP Gateway (`--inject-gateway`); requires the chosen template to already contain the Agent and required tools/deps.
- **`internet-gateway`**: uses AP Gateway (`--inject-gateway`) AND public internet (freely install any Agent, version, language toolchain, or project deps into `/work/tools` & `/work/bin`).
- **`internet`**: public internet WITHOUT AP Gateway (**never** pass `--inject-gateway`, or AP returns `422`); used when the user explicitly points the in-sandbox Agent at a direct external model endpoint using a scoped temporary credential (warn that same-UID processes can read it; never upload long-lived high-privilege keys).

## 2. Step-by-Step Execution Loop

### Step 1 — Create the sandbox with realistic TTL and Exec limits
Size `--ttl` and `--timeout` for real Agent work (often 5–30+ minutes) within `capabilities.limits`:
```bash
apsbx create --template <chosen-template> --network <gateway-only|internet-gateway|internet> \
  --ttl 3600 --idle-timeout 300 --label task=<short-tag> --wait
```
Save `sandbox.id`, `sandbox.deadlineAt`, and `sandbox.execMaxTimeoutSeconds`.

### Step 2 — Upload workspace, Agent config, and prompt separately
1. **Codebase → `/work/workspace`**:
   - Never `mkdir /work/workspace` before this upload.
   - `apsbx upload --sandbox <id> --src . --dest /work/workspace`
2. **Custom Agent config / skills / rules → `/work/inputs/<agent-config>`**:
   - Keep Agent configs completely outside `/work/workspace` so they never pollute code diffs or exported patches.
   - Use directory upload (`apsbx upload --sandbox <id> --src ./agent-config --dest /work/inputs/<agent-config>`) for nested config folders. **Do not** call single-file `upload --file` into a non-existent nested directory like `/work/inputs/sub/file` (AP returns `404 SANDBOX_PATH_NOT_FOUND` unless the parent directory already exists—either use `--src`, put single files directly in pre-created `/work/inputs/<file>`, or `mkdir -p` first).
   - On `gateway-only` / `internet-gateway`, never embed plaintext upstream API keys—reference `AP_GATEWAY_URL` and `AP_GATEWAY_TOKEN` (or render at exec time into `$HOME/...`).
3. **Task prompt → `/work/inputs/prompt-round-001.txt`**:
   - `apsbx upload --sandbox <id> --file ./prompt-round-001.txt --dest /work/inputs/prompt-round-001.txt`

### Step 3 — Setup Exec: Install Any Tools/Agent + Initialize Clean Git Baseline (Non-Gateway)
Keep `--inject-gateway` **OFF** during setup. Write a local LF `./setup.sh` and run `apsbx exec --sandbox <id> --cwd /work --timeout 600 --stdin-file ./setup.sh --wait -- sh -s`:
1. **Install any missing Agent or language toolchains** (on `internet-gateway` / `internet`):
   - Install user-space tools into `/work/tools` and `/work/bin` (e.g. `npm install --prefix /work/tools ...`, pinned GitHub release tarballs, `uv`, Go, Rust, etc.).
   - Keep downloads and caches in `/work/cache` and delete tarballs right after extracting (keep `$HOME` and `/tmp` well under 256 MiB). See [toolchains.md](toolchains.md) for examples.
   - On `gateway-only`, verify required binaries already exist (`command -v <agent>`); if missing, fail fast and report cleanly—never silently change network.
2. **Wire Agent configuration** from `/work/inputs/<agent-config>` to where the chosen Agent reads it (e.g. `$HOME/.<agent>/` or an env var like `CODEX_HOME`).
3. **Initialize a throwaway baseline git commit inside `/work/workspace` and record its SHA** (since `apsbx upload` excludes host `.git/` by default, and the in-sandbox Agent may itself run `git add` or `git commit`):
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
   mkdir -p /work/inputs
   git rev-parse HEAD > /work/inputs/base-commit.sha
   ```
4. **For any unverified Agent or version**: inspect `<agent> --help` and run a quick 10-second `"Reply with exactly: OK"` smoke exec before launching a long coding run to confirm non-interactive flags, writable state paths under read-only rootfs, and model/gateway protocol compatibility.

### Step 4 — Execute the Remote Agent (Unique Output Files Per Round)
- Pass `--inject-gateway` for `gateway-only` and `internet-gateway` (omit for `internet`).
- Pass explicit `--env PATH=...` and `/work/cache` env vars on every `exec` (never override `HOME`, `TMPDIR`, or `AP_*`).
- Write all round outputs to fresh unique paths under `/work/outputs/` (`round-001.md`, `round-001.stderr.log`, `changes-001.patch`, `diff-stat-001.txt`, `changed-files-001.txt`). Always diff against the recorded baseline commit SHA (so work the Agent already staged or committed is **never** lost) and never mask git failures with `|| true`:
  ```sh
  set -eu
  cd /work/workspace
  BASE_SHA="$(cat /work/inputs/base-commit.sha)"
  git add -N .
  git status --short > /work/outputs/changed-files-001.txt
  git diff --stat "$BASE_SHA" > /work/outputs/diff-stat-001.txt
  git diff --binary "$BASE_SHA" > /work/outputs/changes-001.patch
  ```
- Before running `apsbx delete`, inspect the downloaded `diff-stat-001.txt` and `changes-001.patch` (confirm non-empty when edits were expected, and optionally check applicability with `git apply --check`). SHA-256 verification proves intact transport, not that a patch captured committed work.
- Note on Gateway Tokens: AP's Gateway Token is scoped to the sandbox; omitting `--inject-gateway` on a later exec does not revoke an already-issued sandbox grant. If the AP Gateway restarts mid-sandbox and a model call returns `401`, stop and report to the user instead of auto-retrying blindly.

### Step 5 — Handle PSA `restricted` Inner-Sandbox Conflicts Transparently
AP Sandbox pods enforce Kubernetes **PSA `restricted`** (`allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile: RuntimeDefault`, `readOnlyRootFilesystem: true`, non-root `uid=1000`, `NetworkPolicy`).

Some Agents attempt to spawn an inner Linux sandbox (`bubblewrap` / `CLONE_NEWUSER` / Landlock) that conflicts with `RuntimeDefault` (`EPERM`) or blocks writing outside `/work/workspace`:
- **Never disable an Agent's inner sandbox silently by default.**
- If an inner-sandbox conflict occurs (`EPERM`, user namespace / `bwrap` error, or blocked output write):
  1. Do not loop on the failing command, and never ask to relax Pod PSA `restricted`.
  2. Explain the conflict and the outer Pod isolation boundary to the user.
  3. **After explicit user confirmation**, disable the Agent's inner sandbox flag/setting for that run and continue.

### Step 6 — Observe Long Runs, Interrupt, or Iterate
- **Single active `exec` only**: never send a second `exec` to check progress while an install or Agent turn is still running (AP enforces single-activity exclusion and returns `409 SANDBOX_BUSY`). Always observe in-flight runs using read-only `apsbx wait` and `apsbx logs`.
- **`waitTimedOut: true`**: the remote Agent is still running (NOT killed). Resume with `apsbx wait --sandbox <id> --exec <execId>`, and optionally inspect progress via `apsbx logs --sandbox <id> --exec <execId> --stream stdout --offset <n>`.
- **Exit code `10` (`unknown`) or disconnect**: STOP—never re-send the prompt with a new key. Switch to [recovery.md](recovery.md) and inspect the original `opKey`.
- **Stop active turn without destroying sandbox**: `apsbx kill --sandbox <id> --exec <execId>`.
- **Follow-up round (within the 5-minute idle window)**: download/read `round-001.md` and `changes-001.patch` (never rely on truncated log tails), optionally run a plain test `exec` in the same sandbox, or upload `prompt-round-002.txt` and run a fresh round writing to `round-002.*` / `changes-002.patch` (use explicit native session/thread ID if resuming; never guess with `--last`).

### Step 7 — Deliver Verified Artifacts & Clean Up
1. Export only `/work/outputs` (and selected workspace outputs if requested) into a dedicated local directory (e.g. `./sandbox-outputs/`). **Never export `$HOME` or `/work/inputs`.**
   ```bash
   apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs
   ```
   **Path note**: `export` preserves the relative `--path` prefix under `--out-dir`, so exported files land at `./sandbox-outputs/outputs/<file>` (not flattened directly into `./sandbox-outputs/<file>`). (Use `apsbx download` for a single file; switch to `apsbx export` if an older daemon returns `503` with `nextAction: "use_export"`.)
2. **If download/export fails (`exit 7`), DO NOT run `delete`.** Keep the sandbox alive, report `deadlineAt`, and retry reading.
3. Once verified on host disk, release explicitly:
   ```bash
   apsbx delete --sandbox <id> --wait
   ```
4. **Optional independent verification**: if the user wants edits verified independently, spin up a fresh sandbox (e.g. `--network none` with offline deps), apply `changes-001.patch` onto a clean repo checkout, and run trusted tests.
5. Report clearly and separately: remote process status/`exitCode`, verified local files, code diff summary, test verdict, and confirmed sandbox deletion.
