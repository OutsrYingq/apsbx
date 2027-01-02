# Verified Example Card: Codex CLI (`0.179.0`)

> This is a **verified example** for `@openai/codex@0.179.0` on AP Sandbox (`baseline-v2.72`), not a restriction—users may run any Codex version or any other CLI Agent freely.

## Non-Secret Config & Install Pattern

- Upload non-secret `config.toml` (referencing `AP_GATEWAY_URL` / `AP_GATEWAY_TOKEN` env vars) and any custom skills to `/work/inputs/codex-home`.
- If Codex is not preinstalled in the template (`internet-gateway` / `internet`, `--inject-gateway` OFF):
  ```sh
  mkdir -p /work/tools /work/cache/npm
  npm_config_cache=/work/cache/npm npm install -g --prefix /work/tools @openai/codex@0.179.0
  ```

## Round 1 Run Snippet (`--inject-gateway` ON for Gateway Modes)

```sh
set -eu
export PATH="/work/tools/bin:/work/bin:/usr/local/bin:/usr/bin:/bin"
export CODEX_HOME="/work/inputs/codex-home"

cd /work/workspace
codex exec --json --skip-git-repo-check \
  -o /work/outputs/round-001.md - \
  < /work/inputs/prompt-round-001.txt \
  > /work/outputs/round-001.jsonl \
  2> /work/outputs/round-001.stderr.log

BASE_SHA="$(cat /work/inputs/base-commit.sha)"
git add -N .
git status --short > /work/outputs/changed-files-001.txt
git diff --stat "$BASE_SHA" > /work/outputs/diff-stat-001.txt
git diff --binary "$BASE_SHA" > /work/outputs/changes-001.patch
```

## Multi-Round Resume (Explicit `thread_id`)

Inspect `round-001.jsonl` to confirm no `turn.failed` event and extract the explicit `thread_id`. Never guess with `--last`. For round 2, use a fresh output filename:
```sh
codex exec resume --json --skip-git-repo-check \
  -o /work/outputs/round-002.md "<thread_id>" - \
  < /work/inputs/prompt-round-002.txt \
  > /work/outputs/round-002.jsonl \
  2> /work/outputs/round-002.stderr.log
```

## PSA `restricted` & Codex Inner Sandbox Notes

- **Never put system Debian `/usr/bin/bwrap` on `PATH`** inside an AP Sandbox image; it interferes with Codex's bundled-bwrap fallback detection.
- Under Kubernetes PSA `restricted` (`RuntimeDefault`), Codex's inner Linux sandbox (`CLONE_NEWUSER` / `bwrap` / Landlock) can hit `EPERM` or restrict writes outside `/work/workspace`:
  - If only `/work/outputs` writes are blocked by inner `workspace-write`, write to `/work/workspace/.ap-out/round-001.md` (pre-creating the directory) without disabling inner isolation.
  - If shell tool calls fail with user namespace `EPERM` / `bwrap` errors, **inform the user** about the PSA `restricted` conflict and outer Pod isolation boundary; **only after explicit user confirmation**, disable Codex's inner sandbox for that run (`--dangerously-bypass-approvals-and-sandbox` or `sandbox_mode = "danger-full-access"` in `config.toml`).
