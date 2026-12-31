---
name: apsbx-setup
description: Configure, verify, and troubleshoot `apsbx` and AP Sandbox onboarding (URL, Caller Key env/file, non-sensitive profiles, self-hosted CA, `apsbx doctor`, `apsbx templates`, 401/403/422/TLS errors, and drafting platform admin access requests). Use ONLY when the user explicitly asks to set up, check, or fix `apsbx` / AP Sandbox connectivity, permissions, or Skill installation. Do NOT use for general local dev setup, unrelated network errors, or Kubernetes cluster administration.
---

# AP Sandbox Setup & Diagnostics (`apsbx-setup`)

Use this skill to take a user from "I have an AP URL and Caller Key (or I'm getting an `apsbx` error)" to a verified, working setup in under 2 minutes without leaking credentials.

## 1. Security Rules During Setup

- **Never ask the user to paste their Caller Key into chat, into CLI flags, or into `profiles.json`.**
- `apsbx` intentionally has **no `--token` flag** and rejects any `"token"` key in `profiles.json`.
- Tokens must come only from `AP_SANDBOX_TOKEN` (or custom `--token-env`), or a read-only file via `AP_SANDBOX_TOKEN_FILE`.
- Never disable TLS verification. For self-hosted private CAs, use `AP_CA_FILE` (or `--ca-file`).

## 2. Deterministic Onboarding Sequence

### Step 1 — Verify `apsbx` binary and Skill installation
```bash
apsbx version
apsbx skill status
```
- If `apsbx` is not installed, guide the user to install via `go install github.com/OutsrYingq/apsbx/cmd/apsbx@latest` or the verified release installer (`scripts/install.ps1` / `scripts/install.sh`), then run `apsbx skill install --target <agents|codex|omp|pi|claude>`.

### Step 2 — Configure URL, optional CA, and token reference
Offer the simplest working method:
- **Single AP instance (zero config file)**:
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
- **Multiple AP instances / Callers (optional non-sensitive Profile)**:
  ```bash
  apsbx profile set --name dev \
    --base-url https://ap.example.internal \
    --token-env AP_DEV_TOKEN \
    --default-template <template-name> \
    --default
  ```
  Then the user only sets `$env:AP_DEV_TOKEN` / `export AP_DEV_TOKEN=...` locally.

### Step 3 — Run `doctor` and `templates` and translate into plain language
```bash
apsbx doctor
apsbx templates
```
Translate the JSON output into a crisp human summary so the user immediately knows what they can do:
- **Identity**: `capabilities.callerId`
- **Allowed network modes**: explain in plain words what `capabilities.allowedNetworks` permits:
  - `gateway-only` → air-gapped in-sandbox Agent using AP model gateway (requires preinstalled Agent & tools in template; no public internet)
  - `internet-gateway` → in-sandbox Agent with both public internet (install tools/Agents/deps on the fly) and AP model gateway (no upstream model keys in pod)
  - `internet` → public internet access for installing tools/deps or direct external endpoints (AP model gateway disabled; `--inject-gateway` rejected)
  - `none` → completely air-gapped non-Agent execution only (cannot run an in-sandbox Agent because all network & gateway traffic is blocked)
- **Budgets**: `quotas.callerMaxActive` concurrent sandboxes, `limits.ttlSeconds.max`, `limits.execTimeoutSeconds.max`, `limits.idleTimeoutSeconds.default` (idle window), `resourceProfiles[0]` CPU/RAM/`workVolumeMiB`.
- **Available templates**: list each `name`, `defaultWorkdir`, `defaultNetwork`, and notable `defaultEnv` entries (e.g. `PATH`).

### Step 4 — Optional 10-second zero-risk smoke test
If the user wants to confirm end-to-end execution right away (using `none`, zero internet, zero model cost):
```bash
apsbx create --template <template-name> --network none --ttl 120 --label task=setup-smoke --wait
apsbx exec --sandbox <id> --cwd /work --wait -- echo apsbx-smoke-ok
apsbx delete --sandbox <id> --wait
```
Confirm `exec.exitCode == 0`, stdout contains `apsbx-smoke-ok`, and `delete` returns `confirmed: true`.

## 3. Diagnostic Triage Table

| Observed Failure | Root Cause | Exact Next Step |
| --- | --- | --- |
| `exit 2` missing base URL or token | Env vars / profile not set in current shell | Set `AP_BASE_URL` + `AP_SANDBOX_TOKEN` (or `AP_SANDBOX_TOKEN_FILE` / profile) |
| TLS `x509: certificate signed by unknown authority` | Self-hosted private CA not trusted | Set `AP_CA_FILE=/path/to/ca.pem` (never bypass TLS) |
| `exit 3` `REDIRECT_BLOCKED` | `AP_BASE_URL` hits HTTP→HTTPS or cross-host redirect | Fix `AP_BASE_URL` to the exact final HTTPS origin |
| `exit 3` `401 UNAUTHORIZED` | Missing, revoked, or wrong-type token (e.g. CP admin token instead of Caller Key) | Obtain a valid Sandbox Caller Key; do not retry old key |
| `exit 3` `422 SANDBOX_INTERNET_CAPABILITY_DISABLED` or `SANDBOX_MODEL_CAPABILITY_DISABLED` | Platform or Caller lacks requested network/model permission | Use an allowed mode from `apsbx doctor` or send the admin request below |
| `503 SANDBOX_UNAVAILABLE` on `doctor` | Sandbox subsystem is disabled on AP Control Plane | Ask platform admin to enable `CONTROL_PLANE_SANDBOX_ENABLED=true` |

## 4. Ready-to-Send Platform Admin Request Template

When a user lacks permissions or templates, draft a copy-paste message for their AP administrator with only the fields they actually need:
- Requested Caller ID & quota (`maxActive`, `maxQueued`)
- Needed capabilities: `allowInternet: true` (for downloading Go/Python/Node tools) and/or `gateway` (`models`, `maxRequests`, `maxConcurrent` for nested Agents)
- Needed template: e.g. pinned `linux/amd64` `node:24-bookworm` digest (non-root `1000:1000`, `defaultWorkdir: /work/workspace`, no AP components baked in)
- Delivery: AP Control Plane HTTPS URL (`AP_BASE_URL`), optional private CA PEM, and the one-time Caller Key via a secure secret channel.
