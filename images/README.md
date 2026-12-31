# AP Sandbox 预制基础镜像（M3 三层极简架构）

本目录提供面向 **AP Sandbox（`linux/amd64`、非 root `1000:1000`、只读根文件系统、PSA `restricted`）** 的三层极简基础镜像构建定义，由单一多阶段 [Dockerfile](Dockerfile) 生成，严格遵守以下原则：

- **三层共享底层，极省节点磁盘与带宽**：统一基于与 AP 常驻 Worker 相同的固定 digest `node:24-trixie-slim`（自带 `node 24` + `npm` + `npx`），高层逐层复用低层；
- **单 Agent 不混装**：每张 Agent 镜像只包含一个 Agent（`omp` 与 `codex` 严格分离），避免无谓的体积膨胀；
- **零 AP 组件与零 `bubblewrap`**：不内嵌 `ap-sandbox-daemon`（由 AP 通过只读 `ImageVolume` 独立挂载），也不把系统 `/usr/bin/bwrap` 放进 `PATH`（避免干扰 Codex 的嵌套容器回退检测）；
- **全部缓存默认指到 `/work/cache`**：避免踩 `$HOME` / `/tmp` 256 MiB 爆盘坑；
- **全量固定版本与 SHA-256 校验**：不含 `:latest`，不含任何密钥，且在 `internet` / `internet-gateway` 模式下仍可在 `/work/tools` 与 `/work/bin` 自由安装任意额外工具。

---

## 镜像分层一览

| 层级 | Target | 预装内容 | 适合场景 |
| --- | --- | --- | --- |
| **Layer 1（无 Agent）** | `base` | `node:24-trixie-slim`（含 `node 24` + `npm`）+ 最小只读系统 CLI：`ca-certificates`、`git`、`curl`、`tar`、`gzip`、`unzip`、`jq`、`ripgrep`、`procps` | 最轻起手底包；`internet` 自由按需装任何工具/Agent，或纯 Node/JS 任务 |
| **Layer 2（单 Agent）** | `omp` | `base` + `bun 1.5.0` + `@oh-my-pi/pi-coding-agent@19.8.9` | 轻装 OMP 镜像；`gateway-only` 秒起跑 JS/TS/脚本，`internet-gateway` 按需补装其他语言 |
| **Layer 2（单 Agent）** | `codex` | `base` + `@openai/codex@0.179.0` | 轻装 Codex 镜像；同上，只含 Codex |
| **Layer 3（单 Agent + 后端工具）** | `omp-dev` | `omp` + `go 1.24.2` + `python3` + `uv 0.6.14` + `gcc` + `make` | 无公网 `gateway-only` 或 3 秒冷启动的 Go / Python / Node 全栈 OMP 研发 |
| **Layer 3（单 Agent + 后端工具）** | `codex-dev` | `codex` + `go 1.24.2` + `python3` + `uv 0.6.14` + `gcc` + `make` | 同上，单 Agent 为 Codex |

> **注意**：在无网或 `gateway-only` 模式下，预装了语言工具链不等于项目第三方依赖齐全；业务项目依赖仍需由调用方通过 `vendor/`、wheelhouse 或离线缓存包带入 `/work/inputs/`。

---

## 本地构建与严格只读冒烟

```bash
# 按需构建任意 target（例如 base / omp / codex / omp-dev / codex-dev）
docker build --platform linux/amd64 --target omp-dev -t apsbx-omp-dev:local -f images/Dockerfile images

# 用与 AP Sandbox 等价的严格参数冒烟（非 root 1000、--read-only、--cap-drop=ALL、--network=none）
bash images/smoke.sh omp-dev apsbx-omp-dev:local
```

---

## 通过 GitHub Actions 构建并发布到个人 GHCR

仓库提供手动触发工作流 [.github/workflows/images.yml](../.github/workflows/images.yml)：
- `target`：可选 `all`、`base`、`omp`、`codex`、`omp-dev`、`codex-dev`；
- `push`：默认 `false`（仅构建并跑完 `images/smoke.sh` 冒烟，不推送）；设为 `true` 后推送至 `ghcr.io/outsryingq/apsbx-<target>`，并在 Summary 输出可直接填入 AP 的 `@sha256:...` digest。

---

## AP 控制面模板登记示例（`CONTROL_PLANE_SANDBOX_TEMPLATES_JSON`）

将发布工作流输出的规范 `@sha256:<64-lower-hex>` 填入即可（不含 `:tag`）：

```json
[
  {
    "name": "apsbx-base",
    "platform": "linux/amd64",
    "imageDigest": "ghcr.io/outsryingq/apsbx-base@sha256:<替换为真实digest>",
    "daemonImageDigest": "registry.example.internal/ap/ap-sandbox-daemon@sha256:<替换为你的v1 daemon digest>",
    "uid": 1000,
    "gid": 1000,
    "defaultWorkdir": "/work/workspace",
    "defaultNetwork": "none",
    "resourceProfile": "standard"
  },
  {
    "name": "apsbx-omp-dev",
    "platform": "linux/amd64",
    "imageDigest": "ghcr.io/outsryingq/apsbx-omp-dev@sha256:<替换为真实digest>",
    "daemonImageDigest": "registry.example.internal/ap/ap-sandbox-daemon@sha256:<替换为你的v1 daemon digest>",
    "uid": 1000,
    "gid": 1000,
    "defaultWorkdir": "/work/workspace",
    "defaultNetwork": "none",
    "resourceProfile": "standard"
  }
]
```
