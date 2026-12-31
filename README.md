# apsbx

**面向 AI Agent 与开发者的 AgentPlatform Sandbox 零依赖单二进制 CLI + Skill 套装。**

`apsbx` 让你的本地宿主 Agent（Codex、OMP、Pi、Antigravity、Claude Code 等）用一句话就能调度 **AP Sandbox** 临时隔离 Linux 环境——你不需要手写 JSON、不用懂 Kubernetes、不用手打 tar 包、不用操心幂等重试或下载校验，也不需要为每个工具维护专属镜像。

> **设计原则**：`apsbx` 是纯确定性的外部消费端工具（零外部 Go 依赖，只消费 AP 控制面公开 HTTP API），不调模型、不常驻后台、不直连集群。决策归你的宿主 Agent，安全边界与传输完整性由 `apsbx` 强制执行。

---

## AP Sandbox 能帮你干什么？

AP Sandbox 的核心定位是 **Agent Sandbox**：在受控隔离的临时 Linux 集群环境里，赋予容器内 Agent（Codex、OMP、Pi 等）与工具链高自由度，同时把代码范围、模型网关凭据和产物交付关在明确边界里。

1. **在沙箱内运行 Codex / OMP / Pi 自主改代码、装依赖、跑测试并带回补丁**
   - 预构建了 Agent 镜像且测试无需外网 → 用 **`gateway-only`**（模型走 AP 网关，不外泄代码、不放上游明文 Key）；
   - 需要现装工具/Agent/依赖并走 AP 模型网关 → 用 **`internet-gateway`**；
   - 需要联网且直连外部模型/工具 → 用 **`internet`**（不走 AP 网关）。
2. **在干净的临时 Linux 环境现装任意版本工具跑构建与复测，不污染本机**
   用 `internet` 模式按需现装 Go、Python (`uv`)、Node、Bun 等版本跑测试；失败就在 5 分钟闲置窗内就地传补丁复测，只把验证过的报告和补丁带回本机独立目录，不动本地 Git 工作树。
3. **可追踪、可恢复的工程自动化与批处理**
   确定性 JSON 输出 + 语义退出码 + `--label` 标签检索 + 写前本地原子落盘幂等键；断连或遇到 `504` 时精准按原键只读查回，绝不重复执行有副作用的命令。
4. **严格无网（`none`）复验与集群算力隔离（按需）**
   需要完全断网独立复验第三方补丁，或大内存/高并发集群离线跑测时可选 `none`（注意：`none` 下无法访问任何模型，**绝不能用于容器内 Agent**）。

### 一眼看清：什么时候该用 AP Sandbox？

| 维度 | 本机直接跑 | **AP Sandbox (`apsbx`)** | AP 常驻 Worker |
| --- | --- | --- | --- |
| 适用场景 | 日常高频编码、秒级本地单测 | 干净 Linux 复现、跨版本工具测试、隔离试错、离线复验、临时嵌套 Agent | 长期项目开发、持久化工作区与对话 |
| 生命周期 | 长期驻留本机 | 临时按需创建，默认 5 分钟闲置回收，用完即删 | 长期常驻（PVC 持久化） |
| 隔离与网络 | 共享本机文件与凭据 | 非 root + 只读根文件系统 + 四档受控网络（`none` / `internet` / `gateway-only` / `internet-gateway`） | 独立常驻环境 |
| 使用门槛 | 低，但易污染本机 | **拿到 URL + Caller Key，装上 CLI 与 Skill 即可一句话调度** | 需申请与维护常驻实例 |

---

## 你只需要说一句话

装好 `apsbx` 和内嵌 Skill 后，直接对你的本地 Agent 说：

> “用 AP Sandbox 把当前 Go 项目放到干净的 Linux 临时环境，按 `go.mod` 装对应 Go 版本跑测试，有失败就分析并复测，把测试报告和补丁带回本地，别动我现在的工作树。”

背后本地 Agent 会按 Skill 自动完成整条确定性链路（你全程无需手写 JSON 或手动清理）：
1. `apsbx doctor` + `apsbx templates` → 核对权限、可用网络与模板；
2. `apsbx create --template <name> --network internet --wait` → 创建并等待就绪；
3. `apsbx upload --src . --dry-run` → 自动排除 `.git`、`.env*`、`*.pem`/`*.key`、`node_modules` 等后原子上传；
4. `apsbx exec --cwd /work --wait` → 零 `sudo` 安装指定 Go 到 `/work/tools`，在 `/work/workspace` 跑测试并将完整报告写入 `/work/outputs/`；
5. 分析有界日志预览 → 5 分钟闲置窗内就地传补丁复测；
6. `apsbx download` / `apsbx export` → 校验长度、SHA-256 与符号链接图后原子落盘到本地独立目录（失败绝不删现场）；
7. `apsbx delete --wait` → 确认终态释放。

---

## 3 分钟快速开始

### 第 1 步：安装 `apsbx` 二进制

```powershell
# 方式 A：直接从 Go 工具链安装（推荐）
go install github.com/OutsrYingq/apsbx/cmd/apsbx@latest

# 方式 B：使用带 SHA-256 校验的安装脚本（发版后）
# Windows PowerShell:
.\scripts\install.ps1 -Repo "OutsrYingq/apsbx" -Version "latest" -SkillTarget agents
# Linux / macOS:
# APSBX_REPO="OutsrYingq/apsbx" APSBX_VERSION="latest" bash scripts/install.sh
```

### 第 2 步：安装内嵌 4-Skill 套装到宿主 Agent

`apsbx` 二进制内置了 4 个正交 Skill（**全部带严格防误触发边界**——平时本机跑 `go test`/`pytest`/`npm test` 绝不会误触发 `apsbx`）：

| Skill | 职责 | 触发条件 |
| --- | --- | --- |
| `apsbx-remote-agent` | 在 AP Sandbox **内部**运行 Codex / OMP / Pi（`gateway-only` / `internet-gateway` / `internet`、基线 diff、长任务等待、多轮续聊与校验带回） | 明确要求在 AP Sandbox 内部跑 Agent |
| `apsbx` | 在 AP Sandbox 内直接执行命令、装工具、跑测试与无网复验（不启容器内 Agent） | 明确提到 AP Sandbox / `apsbx` 或要求远端临时隔离 Linux 环境跑命令 |
| `apsbx-setup` | 2 分钟接入配置、权限翻译、10 秒烟测与排障 | 明确要求配置/诊断 `apsbx` 或解决 401/403/422/TLS 报错 |
| `apsbx-recover` | 断连抢救、退出码 `10`、`writeFenced`、慢传中断与滞留清理 | `apsbx` 操作异常、中断或需要抢救产物 |

```powershell
apsbx skill list                      # 查看内置 4 个 Skill
apsbx skill install                   # 默认装到 ~/.agents/skills/apsbx*
apsbx skill install --target codex    # 装到 ~/.codex/skills/apsbx*
apsbx skill install --target omp      # 装到 ~/.omp/agent/skills/apsbx*
apsbx skill install --target pi       # 装到 ~/.pi/agent/skills/apsbx*
apsbx skill install --target claude   # 装到 ~/.claude/skills/apsbx*
apsbx skill status                    # 检查安装是否与当前 CLI 版本一致
```

### 第 3 步：配置平台地址与 Caller Key 并自检

```powershell
# 方式 A：纯环境变量（零配置文件，Token 永不进命令行参数）
$env:AP_BASE_URL = "https://ap.example.internal"
$env:AP_SANDBOX_TOKEN = "<your-caller-key>"
# 自托管私有 CA 时可选：
# $env:AP_CA_FILE = "C:\path\to\ca.pem"

# 方式 B：非敏感 Profile（适合常切多个集群，绝不保存明文 Token）
apsbx profile set --name dev --base-url https://ap.example.internal --token-env AP_DEV_TOKEN --default-template node24-dev --default
$env:AP_DEV_TOKEN = "<your-caller-key>"

# 验证连通性、可用网络、配额与模板
apsbx doctor
apsbx templates
```

---

## 文档导航

- **[docs/capabilities.md](docs/capabilities.md)** — 给普通用户的 AP Sandbox 能力、四档网络、容器约束与安全边界白话指南
- **[docs/scenarios.md](docs/scenarios.md)** — 5 个真实端到端实战剧本（干净 Linux 跑测、严格离线复验、沙箱内现装 OMP+Bun+Go+uv、断连抢救、批处理集成）
- **[docs/troubleshooting.md](docs/troubleshooting.md)** — 常见报错速查表 + 可直接发给平台管理员的开通申请模板
- **[images/README.md](images/README.md)** — M3 三层极简预制基础镜像（`base` / 单 Agent `omp` & `codex` / `omp-dev` & `codex-dev`）构建、只读冒烟与 AP 模板登记指南
- **[docs/design-m0.md](docs/design-m0.md)** — 完整命令表、退出码规范、JSON 信封、本地恢复日志与 OpenAPI 契约参考
- **[contracts/ap-sandbox-openapi-v2.72.yaml](contracts/ap-sandbox-openapi-v2.72.yaml)** — 对齐 AP `baseline-v2.72` 的公开 HTTP 契约快照

## 本地源码构建与四端打包

```powershell
go test -count=1 ./...
pwsh -File scripts/build-release.ps1 -Version v0.1.0
# Linux / macOS: bash scripts/build-release.sh v0.1.0
```
