# Verified OMP CLI Playbook in AP Sandbox (`@oh-my-pi/pi-coding-agent@19.8.9`)

Tested live on AP Sandbox (`baseline-v2.72`) using a non-root `node:24` template (`readOnlyRootFilesystem: true`) with `--network internet-gateway`.

## Hard Facts Verified on Real AP Sandbox

1. **Bun version**: `@oh-my-pi/pi-coding-agent@19.8.9` requires **Bun `>= 1.4.4`** (verified with **`bun 1.5.0`**; Bun `1.2.x` fails immediately).
2. **Gateway protocol**: In AP `baseline-v2.72`, sandbox gateway tokens authorize **`api: openai-responses`** (`/v1/responses`). Calling `api: openai-completions` (`/v1/chat/completions`) returns `403 protocol_not_allowed` unless the AP cluster has been upgraded to authorize additional protocols.
3. **Writable paths**: OMP `19.8.9` writes its SQLite databases (`agent.db`, `models.db`), cache, and logs cleanly into writable `$HOME/.omp/agent/` (~4–5 MiB out of the 256 MiB `$HOME` budget) with zero read-only rootfs errors.
4. **Disk budget**: Keep `bun`, `go`, `uv`, and OMP's `node_modules` under `/work/bin` and `/work/tools` (total ~1.07 GiB with caches, comfortably inside `/work`'s 4 GiB volume).

## 1. Prepare Non-Secret Config Files Locally

`./omp-config/config.yml`:
```yaml
modelRoles:
  default: ap-resp/<authorized-model-id>
extendedContext: true
```

`./omp-config/models.yml` (template rendered at exec time—no plaintext token):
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

Upload to `/work/inputs/omp-config`:
```bash
apsbx upload --sandbox <id> --src ./omp-config --dest /work/inputs/omp-config
```

## 2. Install Bun `1.5.0` + OMP `19.8.9` (Keep `--inject-gateway` OFF)

Write `./install-omp.sh` (LF line endings) and run via `--stdin-file`:
```sh
set -eu
mkdir -p /work/bin /work/tools/omp /work/cache/dl /work/cache/npm "$HOME/.omp/agent"

BUN_VER="1.5.0"
curl -fsSL "https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VER}/bun-linux-x64.zip" -o /work/cache/dl/bun.zip
unzip -qo /work/cache/dl/bun.zip -d /work/cache/dl
mv /work/cache/dl/bun-linux-x64/bun /work/bin/bun
chmod +x /work/bin/bun
rm -rf /work/cache/dl/bun*

OMP_VER="19.8.9"
npm_config_cache=/work/cache/npm npm install --prefix /work/tools/omp --omit=dev "@oh-my-pi/pi-coding-agent@${OMP_VER}"
chmod +x /work/tools/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts
ln -sf /work/tools/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts /work/bin/omp
cp /work/inputs/omp-config/config.yml "$HOME/.omp/agent/config.yml"

export PATH="/work/bin:/usr/local/bin:/usr/bin:/bin"
bun --version
omp --version
```
```bash
apsbx exec --sandbox <id> --cwd /work --timeout 600 --stdin-file ./install-omp.sh --wait -- sh -s
```

## 3. Run OMP Task (`--inject-gateway` ON)

Always run a 10-second `"Reply with exactly: OK"` smoke test first on any new model or OMP version. Write `./run-omp.sh` (LF line endings):
```sh
set -eu
export PATH="/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin"
mkdir -p "$HOME/.omp/agent"
GW_BASE="${AP_GATEWAY_URL%/}"
sed "s|__AP_GATEWAY_URL__|${GW_BASE}|g" /work/inputs/omp-config/models.yml > "$HOME/.omp/agent/models.yml"
cp /work/inputs/omp-config/config.yml "$HOME/.omp/agent/config.yml"

omp -p --no-session --model ap-resp/<authorized-model-id> "$(cat /work/inputs/prompt-round-001.txt)" \
  > /work/outputs/round-001.md 2> /work/outputs/round-001.stderr.log

git diff > /work/outputs/changes-001.patch 2>/dev/null || true
```
Upload `./prompt-round-001.txt` to `/work/inputs/prompt-round-001.txt`, then execute:
```bash
apsbx exec --sandbox <id> --cwd /work/workspace --timeout 900 --inject-gateway \
  --env PATH=/work/bin:/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin \
  --env XDG_DATA_HOME=/work/cache/xdg-data \
  --env XDG_CACHE_HOME=/work/cache/xdg-cache \
  --stdin-file ./run-omp.sh --wait -- sh -s
```

Download `/work/outputs/round-001.md` and `/work/outputs/changes-001.patch` (never export `$HOME`), verify locally, then `apsbx delete --sandbox <id> --wait`.
