# Verified Example Card: OMP (`@oh-my-pi/pi-coding-agent@19.8.9`)

> This is a **verified example** for OMP `19.8.9` on AP Sandbox (`baseline-v2.72`), not a restriction—users may run any OMP version or any other CLI Agent freely.

## Verified Constraints

1. **Bun version**: `@oh-my-pi/pi-coding-agent@19.8.9` requires **Bun `>= 1.4.4`** (verified with `bun 1.5.0`; Bun `1.2.x` exits immediately).
2. **AP Gateway protocol**: AP `baseline-v2.72` sandbox gateway tokens authorize **`api: openai-responses`** (`/v1/responses`). `api: openai-completions` (`/v1/chat/completions`) returns `403 protocol_not_allowed` unless your AP deployment enables multi-protocol sandbox authorization.
3. **Writable paths**: Under non-root read-only rootfs, OMP `19.8.9` writes `agent.db`, `models.db`, cache, and logs cleanly into writable `$HOME/.omp/agent/` (~4–5 MiB out of 256 MiB).

## Non-Secret Config Pattern (`/work/inputs/omp-config`)

`config.yml`:
```yaml
modelRoles:
  default: ap-resp/<authorized-model-id>
extendedContext: true
```

`models.yml` (template rendered into `$HOME/.omp/agent/models.yml` at exec time for `gateway-only` / `internet-gateway`):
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
> On `--network internet` (direct external endpoint without AP Gateway), set `baseUrl` to the external URL, point `apiKey` to a user-provided temporary env var name, and omit `--inject-gateway`.

## Install Snippet (If Not Preinstalled in Template; `--inject-gateway` OFF)

```sh
set -eu
mkdir -p /work/bin /work/tools/omp /work/cache/dl /work/cache/npm "$HOME/.omp/agent"

if ! command -v bun >/dev/null 2>&1; then
  BUN_VER="1.5.0"
  curl -fsSL "https://github.com/oven-sh/bun/releases/download/bun-v${BUN_VER}/bun-linux-x64.zip" -o /work/cache/dl/bun.zip
  unzip -qo /work/cache/dl/bun.zip -d /work/cache/dl
  mv /work/cache/dl/bun-linux-x64/bun /work/bin/bun
  chmod +x /work/bin/bun
  rm -rf /work/cache/dl/bun*
fi

if ! command -v omp >/dev/null 2>&1; then
  OMP_VER="19.8.9"
  npm_config_cache=/work/cache/npm npm install --prefix /work/tools/omp --omit=dev "@oh-my-pi/pi-coding-agent@${OMP_VER}"
  chmod +x /work/tools/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts
  ln -sf /work/tools/omp/node_modules/@oh-my-pi/pi-coding-agent/src/cli.ts /work/bin/omp
fi
```

## Run Snippet (`--inject-gateway` ON for Gateway Modes)

```sh
set -eu
export PATH="/work/bin:/work/tools/bin:/opt/apsbx/go/bin:/usr/local/bin:/usr/bin:/bin"
mkdir -p "$HOME/.omp/agent"
GW_BASE="${AP_GATEWAY_URL%/}"
sed "s|__AP_GATEWAY_URL__|${GW_BASE}|g" /work/inputs/omp-config/models.yml > "$HOME/.omp/agent/models.yml"
cp /work/inputs/omp-config/config.yml "$HOME/.omp/agent/config.yml"

cd /work/workspace
omp -p --no-session --model "ap-resp/<authorized-model-id>" "$(cat /work/inputs/prompt-round-001.txt)" \
  > /work/outputs/round-001.md \
  2> /work/outputs/round-001.stderr.log

BASE_SHA="$(cat /work/inputs/base-commit.sha)"
git add -N .
git status --short > /work/outputs/changed-files-001.txt
git diff --stat "$BASE_SHA" > /work/outputs/diff-stat-001.txt
git diff --binary "$BASE_SHA" > /work/outputs/changes-001.patch
```
(For native multi-round session continuity, check `omp --help` in the sandbox for the installed version's explicit session-file flag and store sessions under `/work/cache/omp-sessions/`; never guess `--last`.)
