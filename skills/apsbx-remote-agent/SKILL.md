---
name: apsbx-remote-agent
description: Run a nested coding Agent (Codex, OMP, or Pi) INSIDE an ephemeral AP Sandbox pod via `apsbx` using AP's model gateway (`gateway-only` or `internet-gateway` + `--inject-gateway`), capture per-round outputs/patches, and optionally re-verify offline. Use ONLY when the user explicitly asks to run a coding Agent inside an AP Sandbox. Do NOT use for ordinary local Agent work, permanent AP resident workers, or ordinary remote builds/tests driven by the local Agent (use `apsbx` instead).
---

# Nested Agents Inside AP Sandbox (`apsbx-remote-agent`)

Most AP Sandbox tasks do **not** need a nested Agent—the local host Agent should simply run compilers and tests via `apsbx`. Use this skill **only** when the user explicitly asks to run Codex, OMP, or Pi *inside* the sandbox.

## 1. Prerequisites & Authorization Gate

1. Run `apsbx doctor` and `apsbx templates`.
2. Confirm **both**:
   - `capabilities.modelCapabilityEnabled == true`
   - `capabilities.allowedNetworks` contains `"gateway-only"` (if tools/Agent are already baked into the template) or `"internet-gateway"` (if installing tools/Agent on the fly).
   - **Never** use `--network none` or `--network internet` for a nested Agent going through AP Gateway: `none` blocks all traffic, and `internet` rejects `--inject-gateway` with `422 SANDBOX_INJECT_GATEWAY_DISALLOWED`.
3. **Confirm with the user before proceeding** if they have not explicitly approved:
   - Spending AP model gateway quota (`--inject-gateway`), and
   - Uploading the target codebase into a networked sandbox (`internet-gateway`).
4. **Never pass upstream model API keys** in `--env`, uploaded files, `models.yml`, or prompts. Use AP's injected `AP_GATEWAY_URL` and `AP_GATEWAY_TOKEN`.

## 2. Choose the Exact Agent Playbook

Load the matching verified reference before running commands—do **not** guess CLI flags:
- **Codex CLI** (verified on `0.179.0`): [references/codex.md](references/codex.md)
- **OMP** (verified on `@oh-my-pi/pi-coding-agent@19.8.9` + Bun `1.5.0`): [references/omp.md](references/omp.md)
- **Pi CLI or unverified Agent versions**: run a 10-second `"Reply OK"` smoke test first to verify writable paths, config loading, and gateway protocol compatibility before launching a long task. Never disable inner Agent isolation by default.

## 3. Mandatory Execution Discipline

1. **Create with explicit gateway network and sufficient TTL**:
   ```bash
   apsbx create --template <name> --network <gateway-only|internet-gateway> --ttl 3600 --idle-timeout 300 --label task=<tag> --wait
   ```
2. **Keep code and agent config in separate upload targets**:
   - Project code → `/work/workspace` (preview first with `apsbx upload --src . --dry-run`; never `mkdir /work/workspace` first).
   - Non-secret agent config (`codex-home` or `omp-config`) → `/work/inputs/<agent-config>`.
3. **Split tool installation from model execution**:
   - **Install exec**: keep `--inject-gateway` OFF (`false`). Install into `/work/tools` and `/work/bin`, caches in `/work/cache`.
   - **Model exec**: pass `--inject-gateway` explicitly and send the prompt via `--stdin-file ./prompt-round-001.txt`.
   - Note: AP's Gateway Token is scoped to the sandbox; omitting `--inject-gateway` on a later exec does **not** revoke an already-issued sandbox grant.
   - If the AP Gateway restarts mid-sandbox, an accepted exec may fail with model `401`; do **not** auto-retry blindly—surface the error to the user.
4. **Unique output path per round**:
   - Write each round's final answer to a fresh unique file `/work/outputs/round-<unique-id>.md` and save patches via `git diff > /work/outputs/changes-<unique-id>.patch`.
   - Never rely on truncated `stdout` tails to determine full output, and never assume a killed/failed round wrote a valid output file.
5. **Handle multi-round resume explicitly**:
   - Save the native session/thread ID externally after round 1 and pass it explicitly in round 2. Never guess with `--last`.
   - On exit code `10` (`unknown`) or disconnect, switch immediately to `apsbx-recover`—**never** re-send a model prompt with a new key before checking the original `opKey`.
6. **Download only verified deliverables—never `$HOME` or `/work/inputs`**:
   - Download `/work/outputs/...` into a dedicated local directory (`apsbx download` or `apsbx export`).
   - If download/export fails, **keep the sandbox alive** (`do NOT delete`) and report `deadlineAt`.
   - Once verified locally, release with `apsbx delete --sandbox <id> --wait`.

## 4. Recommended Independent Offline Re-Verification

When the nested Agent produces code changes or patches that need trustworthy test verification:
1. Do **not** treat the nested Agent's own claim ("all tests pass") as final verification.
2. Create a **new** sandbox with `--network none`.
3. Upload the clean trusted repository + trusted tests to `/work/workspace` and the exported patch to `/work/inputs/candidate.patch`.
4. Apply the patch and run tests offline; download the verification report; delete the `none` sandbox.
5. Always report four facts separately: **remote process exit code**, **artifact verified on host**, **Agent self-report**, and **independent offline test result**.
