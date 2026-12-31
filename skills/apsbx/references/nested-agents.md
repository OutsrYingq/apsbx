# Nested Agents Inside AP Sandbox (Optional)

Most tasks should **not** run an Agent inside the sandbox. Only use this pattern when the user explicitly requests running Codex/OMP/Pi remotely and `apsbx doctor` confirms `modelCapabilityEnabled: true` and `gateway-only` or `internet-gateway` in `allowedNetworks`.

## Security & Gateway Rules

- Create the sandbox with `--network gateway-only` (offline tools preinstalled) or `--network internet-gateway` (needs both internet and model permissions).
- Never pass upstream model API keys in `env`, uploaded files, or prompts.
- Pass `--inject-gateway` **only** on model-calling execs (keep tool installs with `--inject-gateway=false`).
- Note that AP's Gateway Token is scoped to the sandbox; clearing `--inject-gateway` on a later exec does not revoke an already-issued sandbox grant.
- If the Gateway restarts, an accepted exec may still fail with model `401`; do **not** auto-retry blindly—surface the error to the user.

## Verified Codex CLI Pattern (0.179.0)

1. Upload non-secret config/skills to `/work/inputs/codex-home` and project code to `/work/workspace`.
2. Install Codex CLI during a non-gateway exec (`npm install -g --prefix /work/tools @openai/codex@0.179.0`) if using `internet-gateway`, or use a preinstalled offline image for `gateway-only`.
3. Generate a fresh, unique output filename per round (`/work/outputs/round-<id>.md`) and pass the prompt via `--stdin-file`:

```bash
# Round 1
apsbx exec --sandbox "$ID" --cwd /work/workspace \
  --env CODEX_HOME=/work/inputs/codex-home \
  --stdin-file ./prompt-round-1.txt \
  --inject-gateway --wait -- \
  /work/tools/bin/codex exec --json --skip-git-repo-check -o /work/outputs/round-001.md -

# Follow-up round: extract explicit thread_id from round 1 JSONL events (never guess with --last)
apsbx exec --sandbox "$ID" --cwd /work/workspace \
  --env CODEX_HOME=/work/inputs/codex-home \
  --stdin-file ./prompt-round-2.txt \
  --inject-gateway --wait -- \
  /work/tools/bin/codex exec resume --json --skip-git-repo-check -o /work/outputs/round-002.md "<thread_id>" -
```

4. Verify exit code, check for `turn.failed` events, download `/work/outputs/round-<id>.md` (never rely on truncated log tails or assume killed/failed runs wrote complete output), and report process success, artifact delivery, and test verification separately.

## Verified OMP CLI Pattern (`@oh-my-pi/pi-coding-agent@19.8.9`)

- Requires **Bun >= 1.4.4** (verified with `bun 1.5.0` in `/work/bin/bun`; Bun 1.2.x is rejected).
- Install package into `/work/tools/omp` (`npm_config_cache=/work/cache/npm npm install --prefix /work/tools/omp --omit=dev @oh-my-pi/pi-coding-agent@19.8.9`) and symlink `cli.ts` to `/work/bin/omp` so `$HOME` (256 MiB) stays small.
- Upload non-secret `config.yml` and `models.yml` template to `/work/inputs/omp-config`, copy `config.yml` to `$HOME/.omp/agent/config.yml`, and render `models.yml` into `$HOME/.omp/agent/models.yml` at exec time using `${AP_GATEWAY_URL%/}/v1` and `apiKey: AP_GATEWAY_TOKEN`.
- **Protocol constraint**: AP Sandbox gateway authorization (`baseline-v2.72`) permits `api: openai-responses` (`/v1/responses`) and rejects `api: openai-completions` (`/v1/chat/completions`) with `403 protocol_not_allowed`. Configure `models.yml` providers with `api: openai-responses` and a model authorized in Caller `gateway.models`.
- Under non-root read-only rootfs, OMP `19.8.9` writes its SQLite databases (`agent.db`, `models.db`) and logs cleanly inside writable `$HOME/.omp/agent/` (~4–5 MiB).
- Do **not** assume other OMP/Pi versions or flags work identically without a quick smoke test. Do not disable inner agent isolation by default.
