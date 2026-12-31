# Verified Codex CLI Playbook in AP Sandbox (`0.179.0`)

Tested on AP Sandbox (`baseline-v2.72`) with `internet-gateway` / `gateway-only` using native OpenAI Responses (`AP_GATEWAY_URL` + `AP_GATEWAY_TOKEN`).

## 1. Upload Project & Non-Secret `codex-home`

- Upload project code to `/work/workspace`.
- Upload non-secret Codex config (`config.toml` pointing to `AP_GATEWAY_URL` / `AP_GATEWAY_TOKEN` env vars, plus any needed skills) to `/work/inputs/codex-home`. Never include raw API keys.

## 2. Install Codex CLI (Only on `internet-gateway`; Keep `--inject-gateway` OFF)

```bash
apsbx exec --sandbox <id> --cwd /work --timeout 300 --wait -- sh -lc '
  set -eu
  mkdir -p /work/tools /work/cache/npm
  npm_config_cache=/work/cache/npm npm install -g --prefix /work/tools @openai/codex@0.179.0
  /work/tools/bin/codex --version
'
```
On `gateway-only`, Codex CLI must already be preinstalled in the template image.

## 3. Round 1 Execution (`--inject-gateway` ON)

Write the prompt to a local file (`./prompt-round-001.txt`) and generate a fresh unique output filename (`round-001.md`):

```bash
apsbx exec --sandbox <id> \
  --cwd /work/workspace \
  --timeout 900 \
  --inject-gateway \
  --env CODEX_HOME=/work/inputs/codex-home \
  --env PATH=/work/tools/bin:/work/bin:/usr/local/bin:/usr/bin:/bin \
  --stdin-file ./prompt-round-001.txt \
  --wait -- \
  /work/tools/bin/codex exec --json --skip-git-repo-check -o /work/outputs/round-001.md -
```

## 4. Check Output & Extract Native `thread_id`

1. Inspect `exec.status == "succeeded"` and `exec.exitCode == 0`.
2. Check JSONL events via `apsbx logs --sandbox <id> --exec <execId> --stream stdout` (or `--out ./round-001.jsonl`) to:
   - Confirm no `turn.failed` event occurred;
   - Extract the explicit `thread_id` if you need a follow-up round.
3. Verify `/work/outputs/round-001.md` is writable and non-empty by downloading it (`apsbx download --sandbox <id> --remote outputs/round-001.md --out ./sandbox-outputs/round-001.md`).
   - Note: if a target Codex version's inner sandbox restricts writes outside `/work/workspace`, write to `/work/workspace/results/round-<unique-id>.md` (pre-creating `/work/workspace/results`) rather than disabling inner isolation.

## 5. Follow-Up Round (Explicit Session Resume)

Never use `--last`. Pass the recorded `<thread_id>` and a **new** unique output filename:

```bash
apsbx exec --sandbox <id> \
  --cwd /work/workspace \
  --timeout 900 \
  --inject-gateway \
  --env CODEX_HOME=/work/inputs/codex-home \
  --env PATH=/work/tools/bin:/work/bin:/usr/local/bin:/usr/bin:/bin \
  --stdin-file ./prompt-round-002.txt \
  --wait -- \
  /work/tools/bin/codex exec resume --json --skip-git-repo-check -o /work/outputs/round-002.md "<thread_id>" -
```

Note: killing a running Codex exec may still allow resuming by `thread_id` inside the same pod, but do not assume an interrupted file write completed or that sessions survive across pods.
