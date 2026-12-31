# Optional Starter Base Images Catalog (Not a Closed Whitelist)

**Important**: AP Sandbox accepts **any** `linux/amd64`, non-root, read-only-root-compatible container image digest registered by the platform administrator. Always run `apsbx templates` first to see what the user's AP deployment already provides. Under `internet` or `internet-gateway`, you can install **any** tool or Agent on top of **any** suitable base template.

The 5 images below are **optional, ready-made, minimal starter presets** published in `ghcr.io/outsryingq/apsbx-*` (three-layer Debian 13 `node:24-trixie-slim` stack, single Agent per image, zero `bubblewrap`, zero AP daemon, all caches directed to `/work/cache`). Reference them only when:
- The user wants `gateway-only` with a preinstalled Agent,
- The user wants ~3-second cold starts without spending ~1 GiB of `/work` installing tools every run, or
- The user asks what templates to request from their AP platform administrator.

## Starter Preset Matrix (`v0.1.0`, `linux/amd64`, `uid/gid: 1000`)

| Layer | Preset | Preinstalled Stack | Best Fit | Pinned Digest (`CONTROL_PLANE_SANDBOX_TEMPLATES_JSON`) |
| --- | --- | --- | --- | --- |
| **Layer 1 (No Agent)** | `apsbx-base` | `node 24` + `npm` + minimal CLI (`ca-certificates`, `git`, `curl`, `tar`, `gzip`, `unzip`, `jq`, `ripgrep`, `procps`) | Minimal starting point for `internet` / `internet-gateway` free assembly or pure JS/Node tasks | `ghcr.io/outsryingq/apsbx-base@sha256:8d881cfaff4da900d288f7fc08c8c82b4ca2bafda1d4974b7d468a602c7d1625` |
| **Layer 2 (Single Agent)** | `apsbx-omp` | `apsbx-base` + `bun 1.5.0` + OMP `19.8.9` | Lean OMP image for `gateway-only` (JS/TS/scripts) or fast `internet-gateway` | `ghcr.io/outsryingq/apsbx-omp@sha256:cbbc508bb3851d8122b2cb185fc879eedbbbc8d8d0fc601708ba7d95036511b6` |
| **Layer 2 (Single Agent)** | `apsbx-codex` | `apsbx-base` + Codex `0.179.0` | Lean Codex image for `gateway-only` (JS/TS/scripts) or fast `internet-gateway` | `ghcr.io/outsryingq/apsbx-codex@sha256:0215d04451f9fc17c242d03f6b61b3ee57c2c4d76a16b38961ab16aca820ed66` |
| **Layer 3 (Agent + Dev)** | `apsbx-omp-dev` | `apsbx-omp` + `go 1.24.2` + `python3` + `uv 0.6.14` + `gcc` + `make` | Ready-to-run Go / Python / Node + OMP in `gateway-only` or 3s cold-start `internet-gateway` | `ghcr.io/outsryingq/apsbx-omp-dev@sha256:9b1a4fdc0966efd2f254133cfe68a222269e9027fcbd825759127c39ff31b8f5` |
| **Layer 3 (Agent + Dev)** | `apsbx-codex-dev` | `apsbx-codex` + `go 1.24.2` + `python3` + `uv 0.6.14` + `gcc` + `make` | Ready-to-run Go / Python / Node + Codex in `gateway-only` or 3s cold-start `internet-gateway` | `ghcr.io/outsryingq/apsbx-codex-dev@sha256:887f892a2a5f59d1f13799d9e1d7135aced9102021bf28e473a74a777ff54e73` |

## Ready-to-Send Admin Template Registration Snippet

If the user wants their AP administrator to register one of these presets (or any custom `linux/amd64` digest):

```json
{
  "name": "apsbx-omp-dev",
  "platform": "linux/amd64",
  "imageDigest": "ghcr.io/outsryingq/apsbx-omp-dev@sha256:9b1a4fdc0966efd2f254133cfe68a222269e9027fcbd825759127c39ff31b8f5",
  "daemonImageDigest": "registry.example.internal/ap/ap-sandbox-daemon@sha256:<cluster-v1-daemon-digest>",
  "uid": 1000,
  "gid": 1000,
  "defaultWorkdir": "/work/workspace",
  "defaultNetwork": "none",
  "resourceProfile": "standard"
}
```
