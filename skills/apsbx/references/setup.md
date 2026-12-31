# Setup, Onboarding & Connectivity Diagnostics

Use this guide when `apsbx` is not installed/configured yet, when `apsbx doctor` fails, or when the user asks what their AP Sandbox Caller Key can do.

## 1. Security Rules During Setup

- **Never ask the user to paste their Caller Key into chat, into CLI flags, or into `profiles.json`.**
- `apsbx` has no `--token` flag and rejects any `"token"` key inside `profiles.json`.
- Tokens come strictly from `AP_SANDBOX_TOKEN` (or a custom `--token-env`), or a read-only file via `AP_SANDBOX_TOKEN_FILE`.
- Never bypass TLS verification. For self-hosted private CAs, set `AP_CA_FILE` (or `--ca-file`).

## 2. Onboarding Steps

### Step 1 — Check binary & skill status
```bash
apsbx version
apsbx skill status
```
If `apsbx` is missing, guide the user to install via `go install github.com/OutsrYingq/apsbx/cmd/apsbx@latest` or `scripts/install.ps1` / `scripts/install.sh`, then run `apsbx skill install --target <agents|codex|omp|pi|claude>` (adding `--overwrite --prune-legacy` if upgrading from older split skills).

### Step 2 — Configure URL, optional CA, and token reference
- **Zero-config env vars (single AP instance)**:
  - PowerShell:
    ```powershell
    $env:AP_BASE_URL = "https://ap.example.internal"
    $env:AP_SANDBOX_TOKEN = "<paste-locally-in-terminal>"
    # Optional private CA:
    # $env:AP_CA_FILE = "C:\path\to\ca.pem"
    ```
  - Linux / macOS:
    ```bash
    export AP_BASE_URL="https://ap.example.internal"
    export AP_SANDBOX_TOKEN="<paste-locally-in-terminal>"
    ```
- **Optional non-sensitive Profile (multiple AP instances or Callers)**:
  ```bash
  apsbx profile set --name dev \
    --base-url https://ap.example.internal \
    --token-env AP_DEV_TOKEN \
    --default-template <template-name> \
    --default
  ```
  Then the user only sets `AP_DEV_TOKEN` locally.

### Step 3 — Run `doctor` + `templates` and translate into plain language
```bash
apsbx doctor
apsbx templates
```
Summarize in plain language (never dump raw JSON without explaining it):
- Caller identity (`callerId`) and concurrency quota (`callerMaxActive`)
- Which network modes are enabled (`allowedNetworks`) and what each unlocks (`internet-gateway`, `gateway-only`, `internet`, `none`)
- Time & storage budgets (`ttlSeconds.max`, `execTimeoutSeconds.max`, `idleTimeoutSeconds.default`, CPU/RAM/`workVolumeMiB`)
- Registered templates (`items[].name`, `defaultWorkdir`, notable `defaultEnv`)

### Step 4 — Optional 10-second zero-risk smoke test
```bash
apsbx create --template <template-name> --network none --ttl 120 --label task=setup-smoke --wait
apsbx exec --sandbox <id> --cwd /work --wait -- echo apsbx-smoke-ok
apsbx delete --sandbox <id> --wait
```
Confirm `exec.exitCode == 0`, stdout prints `apsbx-smoke-ok`, and `delete` returns `confirmed: true`.

## 3. Error Triage

| Observed Failure | Root Cause | Exact Next Action |
| --- | --- | --- |
| `exit 2` missing base URL / token | Env vars or default profile not set | Set `AP_BASE_URL` + `AP_SANDBOX_TOKEN` (or `AP_SANDBOX_TOKEN_FILE` / `apsbx profile set`) |
| TLS `unknown authority` | Self-hosted private CA not trusted | Set `AP_CA_FILE=/path/to/ca.pem` |
| `exit 3` `REDIRECT_BLOCKED` | `AP_BASE_URL` redirects (e.g. HTTP→HTTPS or cross-host) | Change `AP_BASE_URL` to the exact final HTTPS origin |
| `exit 3` `401 UNAUTHORIZED` | Invalid/revoked Caller Key or wrong token type (e.g. CP admin token) | Obtain a valid Sandbox Caller Key; do not retry the old key |
| `exit 3` `422` capability disabled | Platform or Caller lacks requested network/model permission | Use an allowed mode from `doctor` or send the admin request below |
| `503 SANDBOX_UNAVAILABLE` on `doctor` | Sandbox feature is disabled on AP Control Plane | Ask admin to enable `CONTROL_PLANE_SANDBOX_ENABLED=true` |

## 4. Copy-Paste Admin Request Template

Draft only the capabilities the user actually needs (optionally referencing starter presets from [images.md](images.md)):
- Desired `callerId`, `maxActive`, `maxQueued`
- Network/model permissions: `allowInternet: true` and/or `gateway: { models, maxRequests, maxConcurrent }`
- Template request: any needed `linux/amd64` non-root digest (or a starter preset from [images.md](images.md))
- Delivery: Control Plane HTTPS URL, optional private CA PEM, and one-time Caller Key via a secure secret channel.
