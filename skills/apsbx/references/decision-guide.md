# Decision & Battle Guide (Turning User Goals into Optimal AP Sandbox Shapes)

Use this guide during **Phase 2** after silent recon (`apsbx doctor`, `apsbx templates`, local repo inspection). Your job is to translate technical choices into clear human trade-offs, push back on impossible or risky combinations, and preserve full user freedom.

## 1. Three Independent Axes (Do Not Conflate Them)

Help the user choose cleanly along three independent axes:

### Axis A — Execution Shape
- **In-Sandbox Coding Agent (`workflow-remote-agent.md`)**:
  - Run **any** CLI coding Agent inside the isolated pod (Codex, OMP, Pi, Claude Code, OpenCode, Aider, custom Agent, or any user-specified version/config).
  - Best for autonomous multi-step edits, deep repo exploration, free experimentation with dependencies/tools, or running a different Agent/model inside a clean Linux box.
  - **Hard rule**: `--network none` is **NEVER** valid here (no model is reachable). Minimum viable modes are `gateway-only`, `internet-gateway`, or `internet`.
- **Direct Remote Execution (`workflow-direct-exec.md`)**:
  - Run compilers, test suites, scripts, or repro steps directly inside the sandbox while the local host Agent reads logs and decides next steps.
  - Best for fast deterministic builds/tests, clean-Linux reproduction, strict offline verification (`none`), or when no extra sandbox model spend is wanted.

### Axis B — Network & Privacy Mode (Immutable Once Created)

| Mode | Public Internet | AP Model Gateway (`--inject-gateway`) | Valid for In-Sandbox Agent? | Plain-Language Meaning |
| --- | --- | --- | --- | --- |
| **`internet-gateway`** | Yes | Yes (no upstream key in pod) | **Yes** | Maximum freedom + safe gateway auth: install any tools/Agent/deps on the fly while model traffic stays on AP Gateway. |
| **`gateway-only`** | No | Yes (no upstream key in pod) | **Yes** (needs preinstalled Agent/tools) | Code cannot leave to public internet, while an in-sandbox Agent can still call AP Gateway models. Needs a template that already contains the Agent/toolchain (and offline project deps if tests need them). |
| **`internet`** | Yes | No (`--inject-gateway` returns `422`) | Yes (direct external model endpoint only) | Free public downloads and direct remote builds/tests; can also run an in-sandbox Agent pointed at an external model endpoint if the user explicitly supplies a scoped temporary key (warn that same-UID processes can read it). |
| **`none`** | No (DNS & all egress blocked) | No | **NEVER** | Strictly air-gapped non-Agent execution only (e.g. independent verification of patches with `vendor/` / offline caches). |

### Axis C — Task Topology (Single Serial vs Multi-Session vs Multi-Sandbox / Multi-Agent)
Do not assume every task is one sandbox running one linear turn. When a goal involves multiple review lenses, competing candidate patches, multiple Agents/sessions inside one sandbox, or multiple sandboxes each running a different Agent/model/network, load [parallel-and-multi-agent.md](parallel-and-multi-agent.md) and recommend the cleanest fit against `doctor` quotas (`callerMaxActive`, `callerMaxQueued`) and the user's known gateway concurrency (`maxConcurrent` is **not** returned by `doctor`—confirm when unknown):
- **Single Sandbox, Serial Multi-Round**: default for dependent loops (`implement -> review -> fix`), multiple Agents taking turns on one workspace, or when gateway concurrency is unknown or `1`.
- **Single Sandbox, Multi-Session in One Exec (Plan A)**: multiple concurrent **read-only** sessions (same Agent or multiple different Agents) on one snapshot when setup cost is high and caller gateway concurrency allows `>= N` (shared resources, no concurrent code writes).
- **Multiple Independent Sandboxes (Plan B)**: competing code edits, heterogeneous multi-Agent sandboxes (different Agent/model/template per sandbox), cross-network pipelines (`gateway-only` → `none`), or uneven runtimes (harvest & delete fast sandboxes immediately before 300s idle expiry).

## 2. Template & Tooling Freedom

Always check `apsbx templates` first—**never assume only a fixed set of images exists**:
1. **If an existing registered template already has the needed Agent/toolchain**: recommend it for ~3-second cold start and a completely free `/work` volume.
2. **If only a general base template exists** (e.g. a Debian/Ubuntu/Node image with `curl`/`tar`/`git`):
   - Under `internet` or `internet-gateway`, explain honestly that you can freely install **any** requested language version, CLI tool, or Agent into `/work/tools` & `/work/bin` in ~1–2 minutes—**do not block the user just because no specialized template is pre-registered**.
   - Optionally mention that for frequent repeated runs or `gateway-only` usage, they can ask their platform admin to register a custom image or one of the optional starter presets in [images.md](images.md).
3. **Never silently change network mode** to work around a missing template or missing offline dependency—propose the options and let the user decide.

## 3. Common Contradictions to Push Back On (Battle Playbook)

| What the User Says | Why It Conflicts | How to Push Back Constructively |
| --- | --- | --- |
| "Run OMP / Codex in `none` (completely offline) so code doesn't leak." | `none` blocks AP Gateway too; no model can be reached. | Explain that for "no public internet + in-sandbox Agent", the right mode is **`gateway-only`** (requires a template with the Agent preinstalled and offline project deps). Offer `internet-gateway` as the fast alternative if deps must be downloaded. |
| "Test my Go/Python/Node repo in `none`, no vendor/wheelhouse present." | Dependencies cannot be fetched in `none`. | Offer: (A) switch to `internet` to fetch deps cleanly, or (B) bundle `vendor/` / wheelhouse / offline npm cache locally first and stay strictly in `none`. |
| "Use `internet` with AP Gateway (`--inject-gateway`)." | AP rejects `--inject-gateway` on `internet` with `422`. | Recommend `internet-gateway` (if allowed by `doctor`) for AP Gateway + internet, or `internet` without gateway if using a direct external endpoint. |
| "Use `gateway-only`, and install Go + Codex inside the pod." | `gateway-only` blocks public internet downloads. | Offer: (A) pick a template that already includes Go + Codex, (B) switch to `internet-gateway` to install on the fly, or (C) ask the admin to register a prebuilt template (see [images.md](images.md)). |
| "Do a big multi-file refactor with default 5-minute timeout." | Default `execTimeoutSeconds` is 300s; long Agent runs will time out. | Recommend setting realistic `--ttl` (e.g. 3600s) and `--timeout` (e.g. 1200–1800s) within `capabilities.limits`. |
| "Apply the sandbox Agent's changes directly onto my local repo." | Remote outputs are untrusted data (`source: "sandbox"`). | Recommend exporting `changes.patch` and reports to `./sandbox-outputs/` first, optionally re-verifying in a clean sandbox, and applying locally only after review. |
| "Have multiple Agents edit the repo in parallel inside the same sandbox." | Same UID/workspace concurrent writes collide and corrupt diffs. | Recommend **Plan B** (one independent sandbox per Agent producing separate patches) or **Single-Sandbox Serial** (Agents take turns across separate Execs). |
| "Run two concurrent LLM sessions in one sandbox when caller gateway `maxConcurrent == 1` (or is unknown)." | Overlapping model calls will hit `429` on a shared `maxConcurrent == 1` instance grant. | Ask the user about their gateway concurrency or smoke-test first; default to two serial Execs in the same sandbox (zero 429 contention, no extra pod), or two independent sandboxes (explain cumulative spend). |

## 4. Proposal Template (Keep It Short and Human)

When pausing to align, present **one compact message** (no raw command dump):
1. **What I found**: repo stack + dependency state (e.g. Go 1.24, no `vendor/`, `.env` will be excluded) + platform state (allowed networks, available templates).
2. **Recommended option (Option A)**: execution shape, template, network mode, approximate setup time, privacy/cost note, and local output path.
3. **1–2 Alternatives (Option B / C)**: e.g. stricter privacy (`gateway-only` / `none`), zero extra model spend (direct exec instead of in-sandbox Agent), or custom Agent/version choice.
4. **One clear question**: ask the user which option to run (or if they want to customize Agent/tools/config).
