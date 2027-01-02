# Multi-Task, Parallel & Multi-Agent Topology Guide

Load this reference during **Phase 2 (Proposal & Battle)** and **Phase 3 (Execution)** whenever a user's request involves multiple angles, competing solutions, independent verification, or **multi-Agent** execution (such as multiple Agents / multiple sessions inside one sandbox, or multiple sandboxes where each sandbox runs a different Agent, model, template, or network mode).

**Keep full freedom**: these topologies work with **any** CLI coding Agent (Codex, OMP, Pi, Claude Code, OpenCode, Aider, custom Agents) and **any** registered template. No special CLI batch DSL, local daemon, or AP protocol change is required—everything composes from explicit `apsbx` primitives.

## 1. Check Quotas First (From `apsbx doctor` + User Confirmation)

Before proposing any parallel or multi-Agent shape, read what `apsbx doctor` actually provides—and recognize what it does **not** expose:
- **Returned by `apsbx doctor`**: `quotas.callerMaxActive`, `quotas.callerMaxQueued`, `quotas.globalMaxActive`, `quotas.globalMaxQueued`, `capabilities.allowedNetworks`, and `capabilities.modelCapabilityEnabled`.
- **NOT returned by `apsbx doctor`**: per-caller gateway `models`, `maxConcurrent`, and `maxRequests` (these are admin-configured Caller policy fields on AP `baseline-v2.72`). Never pretend you read them from `doctor` or guess them—ask the user/admin if unknown, or verify with a short smoke exec before launching high-concurrency paid runs.
- **Protocol honesty**: `baseline-v2.72` only registers `responses` on AP Gateway; newer AP deployments may add `chat`/`messages` depending on configured upstream slots. Never assume every Agent API protocol works on a site without verifying via a quick 10-second smoke exec.

## 2. Choose the Right Topology (Explain in Plain Language to the User)

| Topology | Best For | Key Trade-Offs & Hard Limits |
| --- | --- | --- |
| **1. Single Sandbox — Serial Multi-Round** *(default baseline)* | Dependent steps (`implement -> review -> fix`), `gateway.maxConcurrent == 1`, or **Single-Sandbox Serial Multi-Agent** (e.g. Agent A implements in Exec 1, Agent B reviews/tests in Exec 2, Agent C fixes in Exec 3 on the same workspace). | Lowest cost and simplest recovery; each round has its own `execId`, timeout, logs, and `kill`. Shared workspace means later Agents see earlier Agents' working tree directly. |
| **2. Single Sandbox — Multi-Session in One Exec (Plan A)** | Multiple **read-only** lenses on the same snapshot when setup cost is high (multiple independent sessions of one Agent, or multiple different Agents cross-checking concurrently), AND `gateway.maxConcurrent >= N` (or non-gateway tasks). | AP allows only **one active Exec** per sandbox: no independent `kill`, no reading one sibling's outputs until the whole Exec ends, shared CPU/RAM/disk/UID/gateway quota. **Concurrent writes to `/work/workspace` collide.** |
| **3. Multiple Independent Sandboxes (Plan B)** | Competing candidate patches, **heterogeneous multi-Agent sandboxes** (each sandbox running a different Agent, model, template, or network mode), wildly uneven runtimes (2 min vs 15 min), or strong write/anti-bias isolation (e.g. Agent sandbox → separate `none` verification sandbox). | Full Pod isolation and independent `kill`/download/cleanup. Consumes `callerMaxActive` slots and multiplies model spend linearly; each sandbox must be harvested and deleted as soon as it finishes. |

### How Multi-Agent Workflows Map Onto These Topologies

Propose the multi-Agent layout that matches the user's real goal (never force multiple sandboxes when one sandbox suffices, and never cram multiple concurrent code writers into one sandbox):

- **Single Sandbox, Multiple Agents / Sessions Sequentially**: Multiple different (or identical) Agents take turns across separate Execs on the same `/work/workspace`, each using its own config directory under `/work/inputs/<agent>-config` and explicit session IDs when resuming. Cheapest loop when strict filesystem separation is unnecessary.
- **Single Sandbox, Multiple Agents / Sessions Concurrently in One Exec (Plan A)**: Multiple independent sessions of the same Agent—or multiple different Agents (e.g. Codex + OMP + Pi, or any user-chosen mix)—inspect the same read-only snapshot concurrently inside one foreground Exec, writing to separate `/work/outputs/r1/<role>.*` paths; round 2 optionally resumes each session by explicit native session ID (never `--last`) or launches a synthesizer session.
- **Multiple Sandboxes, Different Agent Per Sandbox (Plan B)**:
  - *Heterogeneous parallel candidates*: Sandbox 1 runs Agent/Model A, Sandbox 2 runs Agent/Model B (and Sandbox 3 runs Agent/Model C if quotas allow), each with its own template, config, and clean copy of the repo; the host Agent compares patches/reports and picks the best result.
  - *Producer + independent reviewer/verifier*: Sandbox A (`gateway-only` or `internet-gateway`) produces `changes.patch`; Sandbox B (`none` for deterministic offline tests, or `gateway-only` running a different Agent) starts from a clean snapshot + only `changes.patch`—zero shared process state or workspace clutter.

## 3. Battle Rules (Push Back When a Request Hits These Traps)

- **Multiple Agents editing code concurrently inside one sandbox** → Push back to **Plan B** (one sandbox per writer) or **Single-Sandbox Serial**; same-workspace parallel writes corrupt diffs.
- **Plan A concurrent LLM calls when caller gateway `maxConcurrent == 1` (or unknown)** → Push back to **Serial Multi-Round** (same sandbox, zero 429 contention) or **Plan B** (separate gateway grants, explain cost), or confirm/smoke-test `maxConcurrent` first.
- **Holding all `callerMaxActive` slots while waiting for another sandbox** (e.g. `maxActive == 2`, holding A + B active while trying to create verification sandbox C) → Explain slot order: finish, verify-download, and `delete --wait` A or B before creating C.
- **Waiting for the slowest sandbox before downloading the fast one** → Push back immediately. Default idle timeout is **300s**, and `inspect`/`logs`/`download` do **not** extend it. Always **start on ready, harvest & `delete --wait` on finish**.
- **Sharing one writable Agent home/state dir across concurrent children in Plan A** → Copy `/work/inputs/<agent-base>` into per-child writable copies under `/work/cache/<agent>-home-<role>` to avoid SQLite/history/cache write contention (still not a security boundary).
- **Verification boundary**: 2-way concurrent Codex exec + round-2 concurrent explicit `resume` (with per-child `CODEX_HOME`) and 2-sandbox parallel heterogeneous harvest have been verified on AP `baseline-v2.72` when caller `maxConcurrent >= 2` and `maxActive >= 2`; for higher fan-out or other Agents/models, run a short smoke check first before long paid runs.

## 4. Safe Execution Mechanics (Using Existing `apsbx` Commands)

### Recipe A — Plan A Wrapper (Single Sandbox, Multi-Session Foreground Exec)

1. Upload source once (`--dest /work/workspace`), base non-secret Agent config(s) (`--dest /work/inputs/<agent-base>`), **separate prompt files** (`--dest /work/inputs/prompt-<role>-r1.txt`—never interpolate dynamic prompts into shell strings or share stdin), and the wrapper script (`--dest /work/inputs/run-r1.sh`).
2. Inside the wrapper script (POSIX `sh` works on minimal images):
   - Do **not** enable `set -e` across `wait`, or the first failing child aborts before waiting for its sibling.
   - **Must wait for every child in the foreground**—AP daemon reaps the entire process tree as soon as the leader exits (`nohup` does not survive across Execs).
   - Give each child its own writable state dir copy (`/work/cache/<agent>-home-<role>`) and unique output files under `/work/outputs/r1/`.
   ```sh
   set -u
   OUT="/work/outputs/r1"
   mkdir -p "$OUT" /work/cache/home-a /work/cache/home-b
   cp -R /work/inputs/agent-a-base/. /work/cache/home-a/
   cp -R /work/inputs/agent-b-base/. /work/cache/home-b/
   cd /work/workspace

   <AGENT_A_ENV> <agent-a-cmd> -o "$OUT/a.md" </work/inputs/prompt-a-r1.txt >"$OUT/a.jsonl" 2>"$OUT/a.err" &
   pa=$!
   <AGENT_B_ENV> <agent-b-cmd> -o "$OUT/b.md" </work/inputs/prompt-b-r1.txt >"$OUT/b.jsonl" 2>"$OUT/b.err" &
   pb=$!

   ra=0; wait "$pa" || ra=$?
   rb=0; wait "$pb" || rb=$?
   printf 'a_rc=%s\nb_rc=%s\n' "$ra" "$rb" >"$OUT/status.txt"
   [ "$ra" -eq 0 ] && [ "$rb" -eq 0 ]
   ```
3. Run `apsbx exec --sandbox <id> --cwd /work/workspace --timeout 1200 --inject-gateway --wait -- sh /work/inputs/run-r1.sh`.
4. After the Exec ends (releasing AP's single-activity lock), export the entire round directory even if `exec.exitCode != 0`:
   `apsbx export --sandbox <id> --path outputs/r1 --out-dir ./sandbox-outputs/r1`.
5. **Judge each child separately across four layers**: AP Exec status, per-child exit code in `status.txt`, native JSONL/stderr failure events, and whether each output file exists and is complete (on timeout/`kill`, `status.txt` or `-o` may be unwritten). Never discard a healthy sibling's report just because the other failed.
6. For round-2 follow-up (within the 5-minute idle window): extract each child's explicit native session/thread ID (never `--last`), reuse its matching `/work/cache/home-<role>`, pass IDs via `--env`, and write to a fresh `/work/outputs/r2/`.

### Recipe B — Plan B Lifecycle (Multiple Independent Sandboxes)

1. Create sandboxes with shared `task` and distinct `role` labels (non-blocking—omit `--wait` so they provision in parallel):
   ```bash
   apsbx create --template <tpl-a> --network <net-a> --ttl 3600 --label task=fix-42 --label role=cand-a
   apsbx create --template <tpl-b> --network <net-b> --ttl 3600 --label task=fix-42 --label role=cand-b
   ```
2. Target every operation explicitly with `--sandbox <id>` (labels are for discovery via `apsbx list --label task=fix-42`, never a unique lock or delete authority).
3. As soon as each sandbox is `ready`, upload its inputs and launch its `exec` (omit `--wait` to submit concurrently, or drive each sandbox in parallel host workers). When uploading a repo for patch generation (since `apsbx upload` excludes `.git/` by default), initialize a throwaway baseline commit inside `/work/workspace`, record `git rev-parse HEAD > /work/inputs/base-commit.sha`, and after the Agent finishes run `git add -N . && git diff --binary "$(cat /work/inputs/base-commit.sha)" > /work/outputs/candidate.patch` (captures committed, staged, unstaged, and new files without ignoring errors).
4. Poll active sandboxes with `apsbx wait --sandbox <id> --exec <execId> --wait-ms 30000` (bounded single poll—timeout means still running, not failed).
5. **Immediate per-sandbox harvest & release**: as soon as ANY sandbox finishes, `download`/`export` into its own local folder (`./sandbox-outputs/<role>/`), verify exit `0`, and run `apsbx delete --sandbox <id> --wait` right away to free slots and avoid 300s idle expiry. If a download fails (`exit 7`), keep ONLY that sandbox alive, report its `deadlineAt`, and do not cancel or alter siblings.
6. **Isolated recovery on disconnect / exit `10`**: inspect ONLY the affected sandbox via `apsbx recover --list --sandbox <id>` and `apsbx recover --sandbox <id> --exec-key <opKey>`—never replay the whole batch or duplicate paid runs.
7. **Optional independent verification sandbox**: once the host picks a patch (and a slot is free), create a fresh sandbox (e.g. `--network none` with preinstalled toolchain + offline deps), upload the clean snapshot + chosen patch, apply via `git apply` (or `patch -p1`), run tests, download the report, and `delete --wait`.
