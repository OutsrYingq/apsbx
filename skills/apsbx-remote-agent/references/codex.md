# Verified Codex CLI Playbook in AP Sandbox (`0.179.0`)

Verified on AP Sandbox (`baseline-v2.72`) with `internet-gateway` / `gateway-only` using native OpenAI Responses (`AP_GATEWAY_URL` + `AP_GATEWAY_TOKEN`).

## 1. Upload Project, Non-Secret `codex-home`, and Prompt

- Project code → `/work/workspace` (`apsbx upload --sandbox <id> --src . --dest /work/workspace`)
- Non-secret Codex config (`config.toml` referencing `AP_GATEWAY_URL` / `AP_GATEWAY_TOKEN` env vars, plus any skills) → `/work/inputs/codex-home`
- Round 1 prompt → `/work/inputs/prompt-round-001.txt`

Never put raw upstream API keys inside `codex-home` or prompts.

## 2. Setup Exec (Install Codex on `internet-gateway` + Baseline Git Commit)

Keep `--inject-gateway` OFF during setup. Write `./setup-codex.sh` (LF line endings) and run via `--stdin-file`:
```sh
set -eu
mkdir -p /work/tools /work/bin /work/cache/npm

# On internet-gateway, install pinned Codex CLI (skip on gateway-only if preinstalled in template)
if [ ! -x /work/tools/bin/codex ]; then
  npm_config_cache=/work/cache/npm npm install -g --prefix /work/tools @openai/codex@0.179.0
fi
/work/tools/bin/codex --version

# Initialize clean baseline commit so git diff captures all Agent edits & new files
cd /work/workspace
if [ ! -d .git ]; then
  git init -q
  git config user.name "ap-sandbox"
  git config user.email "sandbox@example.invalid"
  git add -A
  git commit -q --allow-empty -m "sandbox-baseline"
fi
```
```bash
apsbx exec --sandbox <id> --cwd /work --timeout 300 --stdin-file ./setup-codex.sh --wait -- sh -s
```

## 3. Round 1 Execution (`--inject-gateway` ON for Gateway Modes)

Write `./run-codex-r1.sh` (LF line endings):
```sh
set -eu
export PATH="/work/tools/bin:/work/bin:/usr/local/bin:/usr/bin:/bin"
export CODEX_HOME="/work/inputs/codex-home"

cd /work/workspace
/work/tools/bin/codex exec --json --skip-git-repo-check \
  -o /work/outputs/round-001.md - \
  < /work/inputs/prompt-round-001.txt \
  > /work/outputs/round-001.jsonl \
  2> /work/outputs/round-001.stderr.log

git status --short > /work/outputs/changed-files-001.txt || true
git add -N . || true
git diff > /work/outputs/changes-001.patch || true
```
Execute:
```bash
apsbx exec --sandbox <id> --cwd /work/workspace --timeout 1200 --inject-gateway \
  --env CODEX_HOME=/work/inputs/codex-home \
  --env PATH=/work/tools/bin:/work/bin:/usr/local/bin:/usr/bin:/bin \
  --stdin-file ./run-codex-r1.sh --wait -- sh -s
```

## 4. Verify Round 1 & Extract Native `thread_id`

1. Confirm `exec.status == "succeeded"` and `exec.exitCode == 0`.
2. Download `/work/outputs/round-001.md`, `/work/outputs/round-001.jsonl`, and `/work/outputs/changes-001.patch` (or `apsbx export --sandbox <id> --path outputs --out-dir ./sandbox-outputs`).
3. Inspect `round-001.jsonl` to confirm no `turn.failed` event occurred and extract the explicit `thread_id` for any follow-up turn.
   - Note: if a target Codex version's inner sandbox restricts writes outside `/work/workspace`, write to `/work/workspace/.ap-out/round-001.md` (pre-creating the directory) instead of disabling inner isolation.

## 5. Follow-Up Round (Explicit `thread_id` Resume)

Never guess with `--last`. Upload `./prompt-round-002.txt` to `/work/inputs/prompt-round-002.txt`, pass the explicit `<thread_id>`, and write to fresh `round-002.*` / `changes-002.patch`:
```sh
set -eu
export PATH="/work/tools/bin:/work/bin:/usr/local/bin:/usr/bin:/bin"
export CODEX_HOME="/work/inputs/codex-home"

cd /work/workspace
/work/tools/bin/codex exec resume --json --skip-git-repo-check \
  -o /work/outputs/round-002.md "<thread_id>" - \
  < /work/inputs/prompt-round-002.txt \
  > /work/outputs/round-002.jsonl \
  2> /work/outputs/round-002.stderr.log

git status --short > /work/outputs/changed-files-002.txt || true
git add -N . || true
git diff > /work/outputs/changes-002.patch || true
```

Killing a running Codex exec may still allow resuming by `thread_id` inside the same pod, but never assume an interrupted turn finished writing its output file, and never expect sessions to survive across pods.
