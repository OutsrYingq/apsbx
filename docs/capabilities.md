# AP Sandbox 能力与特性白话指南

本文面向**第一次接触 AP Sandbox 的普通开发者与 Agent 用户**，用直白的话讲清：它里面长什么样、四档网络怎么选、安全边界在哪、以及哪些活**不适合**用它。

---

## 1. 一句话理解 AP Sandbox

AP Sandbox 是自托管 AgentPlatform 提供的一种**一次性、非 root、只读根文件系统、按需销毁的 `linux/amd64` 隔离执行环境**。

它不要求你写 Dockerfile，也不要求你在业务镜像里安装任何 AP 组件（AP 通过只读 `ImageVolume` 独立挂载沙箱守护进程）。只要平台管理员登记了一张基础模板镜像（例如通用的 `node:24-bookworm`），你就可以随时开箱即用。

---

## 2. 四档网络模式怎么选（最重要的一张表）

网络模式在**创建沙箱时一次性选定，运行期间不可切换**。你能使用哪些模式，取决于平台全局开关以及你这把 Caller Key 的授权（运行 `apsbx doctor` 查看 `allowedNetworks`）。

> **核心前提**：只要你要在容器内运行 Agent（Codex / OMP / Pi 等），**`none` 从来不是可选项**——`none` 会阻断所有网络与网关流量，容器内 Agent 根本调不了任何模型。最低也应根据是否有预构建 Agent 镜像与联网需求，在 `gateway-only`、`internet` 或 `internet-gateway` 三者中选择。

| 网络模式 | 能否连 AP 模型网关 | 能否连公网 | 容器内可否跑 Agent | 适用场景 |
| --- | --- | --- | --- | --- |
| **`internet-gateway`** | 能（`--inject-gateway`） | 能 | **可以** | **既要联网又要走 AP 网关**：用任意通用基础镜像（如 `linux-dev`）自由现装任意 Agent、语言工具链与依赖，同时所有模型调用走 AP 网关（沙箱内不放上游明文 Key）。 |
| **`gateway-only`** | 能（`--inject-gateway`） | 不能 | **可以**（需预构建镜像） | **无公网但要跑容器内 Agent**：模板镜像里已预先打好 Agent 和工具链，且测试不需要额外联网下载依赖；既享受 Agent 自由度，又防止代码外传到任意公网。 |
| **`internet`** | 不能（传 `--inject-gateway` 返 `422`） | 能 | 可以（仅直连外部公网模型） | **需要公网自由度、但不经 AP 网关**：适合本地 Agent 驱动远端现装工具跑测试，或在明确提供临时受限外部凭据时让容器内 Agent 直连外部模型端点。 |
| **`none`** | 不能 | 不能 | **不能** | **纯离线无 Agent 执行**：工具链固化在镜像中、无网无网关；更接近集群托管的离线 Docker 容器，仅适用于需要集群大算力或严格离线复验补丁的场景。 |

> **如何做到“既要上网装依赖/跑 Agent，又要严格离线复验结果”？**
> 不要在同一个沙箱里假装断网。正确做法是：先在 `internet-gateway` / `gateway-only` / `internet` 现场产出代码补丁并校验下载到本机，若需要独立离线复验，再另开一个 `--network none` 现场，只上传干净源码、离线依赖和补丁跑可信测试。

---

## 3. 沙箱内部长什么样（避坑必看）

理解下面 5 条事实，就能避开 90% 的意外报错：

1. **架构与权限固定**：始终为 `linux/amd64`、非 root（通常 `uid=1000`）、`readOnlyRootFilesystem: true`、`capabilities.drop: ["ALL"]`。**不能用 `sudo` 或 `apt-get install`**，但所有用户态工具都可以直接装到 `/work/tools` 和 `/work/bin`。
2. **目录分工与容量预算**（以标准资源档为例，具体以 `apsbx doctor` 返回为准）：
   - `/work`（默认 **4 GiB**）：主工作卷。
     - `/work/workspace`：你的项目代码目录（**首次上传前不要预先 `mkdir`**，AP 原子发布目录）。
     - `/work/inputs`：附加输入（补丁、配置文件、离线依赖缓存）。
     - `/work/outputs`：建议把长测试报告、补丁、最终回答写在这里，方便校验下载，不会把几兆日志塞爆 Agent 上下文。
     - `/work/tools`、`/work/bin`、`/work/cache`：预建好的可写目录，用来放 Go/Node/Bun/`uv`/OMP 和编译缓存。
   - `$HOME`（`/home/sandbox`）与 `/tmp`（默认各 **256 MiB**）：**容量很小！** 下载大压缩包、放编译缓存或运行直接往 `$HOME` 装东西的一键脚本容易把 256 MiB 撑爆（`ENOSPC`），务必把工具和缓存指到 `/work`。
3. **环境变量不跨轮继承**：每次 `apsbx exec` 都是独立进程，在上一轮 `export PATH=...` 不会保留到下一轮；并且 AP 禁止覆盖 `HOME`、`TMPDIR` 与 `AP_*`。每轮执行时显式传 `--env PATH=...` 或直接写绝对路径（如 `/work/tools/go/bin/go`）。
4. **单活动互斥**：同一沙箱一次只能执行一个前台操作（上传、导出、文件下载或 `exec` 互斥）。如果并发触发会返回 `409 SANDBOX_BUSY` 并带 `Retry-After`（`apsbx` 会用原幂等键自动退避重试）。
5. **结果属性分离**：远端进程退出码、AP 执行状态、文件传输完整性和业务判分是四件独立的事。`apsbx exec` 正常完成但远端测试失败时，CLI 退出码仍为 `0`，JSON 里会明确标出 `exec.exitCode: 1` 和 `source: "sandbox"`。

---

## 4. 生命周期：长任务友好、短闲置、用完即删

- **默认时间预算**（以 `apsbx doctor` 实际返回为准）：
  - 单次总时长 `ttlSeconds`：默认 1800 秒（30 分钟），部署默认上限 7200 秒（最高可配至 28800 秒 / 8 小时）。
  - 单轮命令 `execTimeoutSeconds`：默认 300 秒，部署默认上限 3600 秒（最高可配至 25200 秒）。
  - 空闲回收 `idleTimeoutSeconds`：默认 **300 秒（5 分钟）**（范围 30–1800 秒）。
- **最佳使用姿势**：在一个任务内**复用同一个沙箱**完成安装、测试、分析日志和复测（5 分钟闲置窗就是为“分析失败 → 传补丁 → 再测一次”设计的），不要每条命令都开关一个新沙箱；确认本地成果校验落盘后，立刻运行 `apsbx delete --sandbox <id> --wait`。
- **注意**：只读查询（`inspect`、`logs`、`history`、`download`）**不会续期**闲置计时；现场销毁后元数据保留 24 小时可查，但在线文件与日志随容器回收立即失效（返回 `410`）。

---

## 5. 安全、隐私与信任边界

- **上传默认排秘**：`apsbx upload` 目录模式默认遵守 `.gitignore`，并硬排除 `.git`、`.env` / `.env.*`（保留 `.env.example`/`.sample`/`.template`）、`*.pem` / `*.key` / `*.p12` / `*.pfx`、`.ssh`、`id_rsa`、`id_ed25519`、`node_modules`、`.venv`、`__pycache__`，同时拦截逃逸根目录的符号链接。
- **凭据不落盘不泄露**：`apsbx` 不接受 `--token` 命令行参数、拒绝所有 HTTP 重定向、默认验证 TLS（支持 `AP_CA_FILE`）；本地恢复日志与非敏感 Profile 绝不保存 Bearer Token、`stdin`、Prompt 或 `env` 值。
- **完整性防静默损坏**：单文件下载校验 `Content-Length` 与 `X-AP-Content-SHA256`（含 0 字节文件）；多文件导出校验 `multipart/mixed` 结束边界、`manifest.complete`、`sandboxId`/`podUid`、逐条 tar 成员哈希和完整符号链接图；全部先写同目录临时文件再原子重命名，默认拒绝覆盖本地已有文件；**任何下载失败绝不自动删除远端现场**。
- **明确边界（什么不适合用 AP Sandbox）**：
  - 不是隔离恶意第三方多租户代码的防篡改审计边界（沙箱内 daemon 与被执行命令同 UID，所有输出均标注 `source: "sandbox"`，视为不可信数据）；
  - 不是持久化开发机或远程 SSH 跳板（需要长期留存环境请用 AP 常驻 Worker）；
  - 联网模式（`internet` / `internet-gateway`）下工作负载可向公网发请求，上传私有或敏感仓库前请确认范围与授权。
