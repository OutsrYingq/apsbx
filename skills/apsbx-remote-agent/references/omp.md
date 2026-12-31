# Verified OMP CLI Playbook in AP Sandbox (`@oh-my-pi/pi-coding-agent@19.8.9`)

Tested live on AP Sandbox (`baseline-v2.72`) using a non-root `node:24` template (`readOnlyRootFilesystem: true`) with `--network internet-gateway`.

## Verified Facts & Constraints

1. **Bun version**: `@oh-my-pi/pi-coding-agent@19.8.9` requires **Bun `>= 1.4.4`** (verified with **`bun 1.5.0`**; Bun `1.2.x` exits immediately with a runtime version error).
2. **AP Gateway protocol**: On AP `baseline-v2.72`, sandbox gateway authorization permits **`api: openai-responses`** (`/v1/responses`) and rejects `api: openai-completions` (`/v1/chat/completions`) with `403 protocol_not_allowed` until multi-protocol authorization is enabled on your AP deployment.
3. **Writable state paths**: Under non-root read-only rootfs, OMP `19.8.9` writes `agent.db`, `models.db`, cache, and logs cleanly into writable `$HOME/.omp/agent/` (~4–5 MiB out of the 256 MiB `$HOME` budget) with zero permission errors.
4. **Disk budget**: Installing `uv` + `go` + `bun 1.5.0` + `omp 19.8.9` under `/work/bin` & `/work/tools` (with caches under `/work/cache`) uses ~1.07 GiB out of `/work`'s 4 GiB volume while keeping `$HOME` under 5 MiB.

## 1. Prepare Non-Secret Config Files

`./omp-config/config.yml`:
```yaml
modelRoles:
  default: ap-resp/<authorized-model-id>
extendedContext: true
```

`./omp-config/models.yml` (template rendered at exec time for `gateway-only` / `internet-gateway`—zero plaintext keys):
```yaml
providers:
  ap-resp:
    api: openai-responses
    baseUrl: __AP_GATEWAY_URL__/v1
    apiKey: AP_GATEWAY_TOKEN
    models:
      - id: <authorized-model-id>
        name: <authorized-model-id>
```
> If the user explicitly chose `--network internet` (direct external provider without AP Gateway), set `baseUrl` to the external endpoint, point `apiKey` to a user-provided temporary env var name (passed via `--env` on the exec), and omit `--inject-gateway`.

Upload config and prompt outside `/work/workspace`:
```bash
apsbx upload --sandbox <id> --src ./omp-config --dest /work/inputs/omp-config
apsbx upload --sandbox <id> --file ./prompt-round-001.txt --dest /work/inputs/prompt-round-001.txt
```

## 2. Setup Exec (Install Bun `1.5.0` + OMP `19.8.9` + Optional `uv`/`go` + Baseline Git Commit)

Keep `--inject-gateway` OFF during setup. Write `./setup-omp.sh` (LF line endings) and run via `--stdin-file`:
```sh
set -eu
mkdir -p /work/bin /work/tools/omp /work/cache/dl /work/cache/npm /work/cache/xdg-data /work/cache/xdg-cache "$HOME/.omp/agent"

# On internet-gateway / internet, install Bun 1.5.0 + OMP 19.8.9 (skip if preinstalled in gateway-only template)
if [ ! -x /work/bin/bun ]; then
  BUN_VER="1.5.0"
  curl -fsSL "https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VER}/bun-linux-x64.zip" -o /work/cache/dl/bun.zip
  unzip -qo /work/cache/dl/bun.zip -d /work/cache/dl
  mv /work/cache/dl/bun-linux-x64/bun /work/bin/bun
  chmod +x /work/bin/bun
  rm -rf /work/cache/dl/bun*
fi

if [ ! -x /work/bin/omp ]; then
  OMP_VER="19.8.9"
  npm_config_cache=/work/cache/npm npm install --prefix /work/tools/omp --omit=dev "@oh-my-pi/pi-coding-agent@${OMP_VER}"
  chmod +x /work/tools/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts
  ln -sf /work/tools/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts /work/bin/omp
fi

cp /work/inputs/omp-config/config.yml "$HOME/.omp/agent/config.yml"

# Create baseline git commit so git diff captures all edits and new files cleanly
cd /work/workspace
if [ ! -d .git ]; then
  git init -q
  git config user.name "ap-sandbox"
  git config user.email "sandbox@example.invalid"
  git add -A
  git commit -q --allow-empty -m "sandbox-baseline"
fi

export PATH="/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin"
bun --version
omp --version
```
```bash
apsbx exec --sandbox <id> --cwd /work --timeout 600 --stdin-file ./setup-omp.sh --wait -- sh -s
```

## 3. Run OMP Task (`--inject-gateway` ON for Gateway Modes)

On any new model or OMP version, run a 10-second `"Reply with exactly: OK"` smoke test first.

Write `./run-omp-r1.sh` (LF line endings):
```sh
set -eu
export PATH="/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin"
mkdir -p "$HOME/.omp/agent"

# Render models.yml into sandbox $HOME only (never into /work/workspace or /work/outputs)
GW_BASE="${AP_GATEWAY_URL%/}"
sed "s|__AP_GATEWAY_URL__|${GW_BASE}|g" /work/inputs/omp-config/models.yml > "$HOME/.omp/agent/models.yml"
cp /work/inputs/omp-config/config.yml "$HOME/.omp/agent/config.yml"

cd /work/workspace
omp -p --no-session --model "ap-resp/<authorized-model-id>" "$(cat /work/inputs/prompt-round-001.txt)" \
  > /work/outputs/round-001.md \
  2> /work/outputs/round-001.stderr.log

git status --short > /work/outputs/changed-files-001.txt || true
git add -N . || true
git diff > /work/outputs/changes-001.patch || true
```
Execute:
```bash
apsbx exec --sandbox <id> --cwd /work/workspace --timeout 1200 --inject-gateway \
  --env PATH=/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin \
  --env GOCACHE=/work/cache/go-build \
  --env GOPATH=/work/cache/go \
  --env UV_CACHE_DIR=/work/cache/uv \
  --env XDG_DATA_HOME=/work/cache/xdg-data \
  --env XDG_CACHE_HOME=/work/cache/xdg-cache \
  --stdin-file ./run-omp-r1.sh --wait -- sh -s
```

## 4. Multi-Round Follow-Up With OMP

- **Stateless follow-up (simplest, verified)**: upload `./prompt-round-002.txt` referencing the current `/work/workspace` edits and run another `omp -p --no-session` turn writing to `/work/outputs/round-002.md` and `/work/outputs/changes-002.patch`.
- **Session resume**: if the user explicitly wants native OMP session continuity across rounds, inspect `omp --help` in the sandbox first to verify the exact session-file flag supported by the installed OMP version, store the session file under `/work/cache/omp-sessions/`, and always pass the explicit session path rather than guessing `--last`.

## 5. Deliver & Clean Up

Export `/work/outputs` (never `$HOME` or `/work/inputs`), verify `round-001.md` and `changes-001.patch` locally, and delete the sandbox with `apsbx delete --sandbox <id> --wait`.
