# apsbx M0 设计与契约规范

> 协议真源：`AgentPlatform` `baseline-v2.72`（`2a83ad6e0b9b5062e297103006c8d38cb628c754`），公开 HTTP 契约子集快照见 [contracts/ap-sandbox-openapi-v2.72.yaml](../contracts/ap-sandbox-openapi-v2.72.yaml)。

## 1. 定位与边界

`apsbx` 是面向宿主 AI Agent（Codex、OMP、Pi 等）与工程脚本的零依赖单二进制 CLI + 内嵌 Skill 套装，严格消费 AP Sandbox 公开 HTTP API（15 个端点）。

- **拥有**：认证与 TLS/CA 传输安全、幂等键预落盘与按 key 找回、安全打包排秘上传、有界流式下载与 `multipart/mixed` 完整校验（含符号链接图防越界）、有界日志分页、稳定 JSON 输出与退出码、内嵌 Skill 安装。
- **不拥有**：模型决策、工作流 DSL、长驻守护进程、Kubernetes/daemon/SQLite 直连、Caller 管理后台、多租户防篡改审计。

## 2. 认证、传输与安全底线

- **凭据注入**：
  - `AP_BASE_URL`（或 `--base-url`）：控制面基址，例如 `https://ap.example.internal`。
  - `AP_SANDBOX_TOKEN`（默认，可用 `--token-env` 改环境变量名）或 `AP_SANDBOX_TOKEN_FILE`（只读文件，自动去首尾空白）。
  - `AP_CA_FILE`（或 `--ca-file`）：附加自托管 PEM CA 证书池，**永不关闭 TLS 校验**。
  - **禁止 `--token` 命令行参数**；Bearer Token 绝不写入 stdout、stderr、错误信息或本地恢复日志。
- **防凭据泄露与防字节改写**：
  - HTTP 客户端拒绝所有重定向（`CheckRedirect` 直接 fail-closed），防止跨站重定向泄露 `Authorization` 头或静默重放变更请求。
  - 传输层设置 `DisableCompression: true`，避免隐式 gzip 编解码破坏 `Content-Length`、`X-AP-Content-SHA256`、`X-AP-Slice-SHA256` 与 `multipart/mixed` 摘要核对。
- **信任归属**：所有远端返回均带有 `source: "sandbox"` 语义，工作区日志和文件属于不可信数据，不作为本地可信指令执行。

## 3. 命令面与组合语义

所有子命令的 `stdout` 输出单个稳定 JSON 对象；进度与提示一律走 `stderr`（`--quiet` 可静默）。不设全局可变的 `current sandbox`，所有针对具体现场的操作显式传 `--sandbox <id>`，避免同一机器上并行运行的多个 Agent 互相串用。

| 命令 | 对应公开端点 | 关键参数与行为 |
| --- | --- | --- |
| `apsbx doctor` | `GET /v1/sandbox/capabilities` | 校验连通性、Caller 权限、`allowedNetworks`、配额与限额；零写操作 |
| `apsbx templates` | `GET /v1/sandbox/templates[/{name}]` | 列出所有已钉死模板，或 `--name <t>` 查单个模板详情 |
| `apsbx create` | `POST /v1/sandboxes` (+ `GET /v1/sandboxes/{id}`) | `--template` 必填；`--network` 可选（默认保守走服务端默认，不隐式升网）；支持 `--label k=v`（最多 8 个）、`--ttl`、`--idle-timeout`、`--key`、`--wait`（轮询至 `ready` 或终态） |
| `apsbx list` | `GET /v1/sandboxes` | 支持 `--state`、重复 `--label k=v`（AND 精确匹配）、`--limit`、`--cursor` |
| `apsbx inspect` | `GET /v1/sandboxes/{id}` | 即时只读查单现场状态，不续租 |
| `apsbx upload` | `POST /v1/sandboxes/{id}/uploads` | 目录模式（`--src <dir> --dest /work/workspace\|/work/inputs/...`）或单文件模式（`--file <path> --dest /work/workspace/...\|/work/inputs/...`）；目录模式默认遵守 `.gitignore` 并硬排除密钥/缓存，支持 `--dry-run`、`--include`、`--exclude`、`--include-ignored`、`--key` |
| `apsbx exec` | `POST /v1/sandboxes/{id}/execs` (+ `GET .../execs/{execId}` + `logs`) | `--sandbox`、`--cwd`、`--env K=V`、`--stdin-file`、`--timeout`、`--inject-gateway`（默认 `false`）、`--key`、`--wait`、`--preview-bytes`（默认 `8192`）、`-- <argv...>` |
| `apsbx wait` | `GET /v1/sandboxes/{id}/execs/{execId}?waitMs=...` | 对已有 `execId` 有界长轮询（单次上限 `30000ms`），区分 `waitTimedOut` 与远端 `timedOut`；本地中断不杀远端进程 |
| `apsbx logs` | `GET /v1/sandboxes/{id}/execs/{execId}/logs` | `--stream stdout\|stderr`、`--offset`、`--max-bytes`（默认 `65536` 保护上下文，上限 `4194304`）；逐片核验 `X-AP-Slice-SHA256`，支持 `--out <file>` 写完整日志到文件 |
| `apsbx history` | `GET /v1/sandboxes/{id}/execs` | 分页查看已保存的执行历史，不续租 |
| `apsbx kill` | `POST /v1/sandboxes/{id}/execs/{execId}/kill` | 终止指定在途 Exec（`--grace` 0..10s），不销毁现场 |
| `apsbx download` | `GET /v1/sandboxes/{id}/files?path=...` | 单文件下载（≤128 MiB），严格校验 `Content-Length`、`X-AP-Content-SHA256`、`X-AP-Source: sandbox`，含 0 字节文件；同目录临时文件原子落盘，默认不覆盖已有文件（需 `--overwrite`）；遇旧 daemon `503` 明确建议改用 `export` |
| `apsbx export` | `POST /v1/sandboxes/{id}/exports` | 多文件/目录流式导出，严格核验 `multipart/mixed` 结束边界 `--<boundary>--`、`manifest.complete`、`sandboxId`/`podUid`、`archiveBytes`/`archiveSha256`、逐条 tar 成员、禁止越界/重名/符号链接穿越与环；默认解压至 `--out-dir`（不覆盖已有文件，需 `--overwrite`），亦支持 `--archive-only` |
| `apsbx delete` | `DELETE /v1/sandboxes/{id}` (+ `GET`) | 幂等释放现场；支持 `--wait` 确认到达 `terminated`/`cancelled` 终态 |
| `apsbx recover` | `GET /v1/sandbox/create-keys/{k}` / `upload-keys/{k}` / `exec-keys/{k}` | 按键只读查回未知/断连操作结果，或 `--list` 列出本地恢复日志中当前作用域的未决/近期记录 |
| `apsbx profile` | 本地 | `apsbx profile set\|list\|remove` 管理非敏感连接配置（仅允许 `baseUrl`/`caFile`/`tokenEnv`/`tokenFile`/`defaultTemplate`，反序列化严格拒绝未知字段如 `token`） |
| `apsbx skill` | 本地 | `apsbx skill list` 查看内置统一抽象层 Skill（`apsbx`）与全部参考模块；`apsbx skill install [--target agents\|codex\|omp\|pi\|claude] [--dir <root>] [--overwrite] [--prune-legacy]` 安装，`apsbx skill status` 检查安装状态与旧版拆分目录残留 |

## 4. 退出码与错误分类

| 退出码 | 类别 (`category`) | 适用场景 | 语义约束 |
| --- | --- | --- | --- |
| `0` | — | CLI 与控制面操作成功 | `exec` 远端命令退出码非 0 仍返回 CLI `0`（在 JSON `exitCode` 标出），将传输成功、AP 状态与业务退出码解耦 |
| `1` | `internal` | 未知本地或服务端 500 错误 | — |
| `2` | `invalid_argument` | 参数错误、缺少必需环境变量、本地路径/格式非法 | 客户端预检失败，未发写请求 |
| `3` | `auth_or_forbidden` | `401 UNAUTHORIZED`、`403 SANDBOX_CAPABILITY_FORBIDDEN`、能力未开放 `422` | 不重试旧凭据，不自动降级/升网 |
| `4` | `not_found` | `404 SANDBOX_NOT_FOUND`、`404 SANDBOX_PATH_NOT_FOUND` | 跨归属/过期/不存在同形，严禁据此自动换键重放 |
| `5` | `conflict_or_limit` | `409`（BUSY / WRITE_FENCED / IDEMPOTENCY_CONFLICT / TARGET_EXISTS / INVALID_STATE）、`413`、`415`、`416`、`422`、`429` | 仅在服务端确认未占键（如 `BUSY`/`QUEUE_FULL`）时标 `retrySafe: true` |
| `6` | `gone` | `410 SANDBOX_LOST`、`SANDBOX_TERMINATED`、`SANDBOX_CONTENT_UNAVAILABLE` | 在线内容已不可用，仅保留期元数据可读 |
| `7` | `integrity_or_io` | SHA-256 校验失败、截断、缺结束边界、恶意 tar/symlink、本地覆盖拒绝、写盘失败 | 删本地临时文件，**严禁调用 DELETE**，保留现场供重试 |
| `10` | `unknown` | `503`/`504 SANDBOX_OPERATION_UNKNOWN`、写请求传输断连/超时、`status: "unknown"` | `retrySafe: false`，返回精确 `nextCommand`（`apsbx recover ...`），绝不自动换键重发 |

## 5. 本地最小恢复日志（原子且隔离）

- 存放位置：`$AP_SANDBOX_STATE_DIR`（若设置），否则 OS 用户缓存/状态目录下 `apsbx/journal/`（权限目录 `0700`、文件 `0600`）。
- 作用域隔离：每条记录按 `sha256(baseURL + "\n" + callerId)`（或未查 capabilities 前用 `baseURL` 哈希）划分独立目录，单操作独立文件 `<opType>-<sanitizedKey>.json`，同目录临时文件 `Sync + Rename` 原子落盘，多进程并行互不踩踏。
- 最小持久化字段：`version`、`baseUrl`、`callerId`、`opType`（`create`/`upload`/`exec`）、`key`、`sandboxId`、`target`（仅路径/摘要，不含敏感内容）、`createdAt`、`deadlineAt`、`lastStatus`。**绝不保存 Bearer Token、`stdin`、Prompt、`env` 值或完整命令敏感参数**。
- 写入时机：发起 `POST /sandboxes`、`POST /uploads`、`POST /execs` **之前**落盘；请求确认或明确未占键拒绝后更新状态；超过 48h 的历史条目在写入新条目时顺带清理。

## 6. 首次目录上传默认过滤规则

默认排除以下目录与文件（防止泄露凭据和撑爆 128 MiB 限制）：
- 规则文件：默认读取根目录与子目录 `.gitignore` 基础规则（可用 `--include-ignored` 关闭）。
- 硬排除（除非通过 `--include <relpath>` 显式放行）：`.git`、`.env`、`.env.*`（不含 `.env.example` / `.env.sample`）、`*.pem`、`*.key`、`*.p12`、`*.pfx`、`.ssh`、`id_rsa`、`id_ed25519`、`node_modules`、`.venv`、`venv`、`__pycache__`、`.DS_Store`。
- 符号链接保护：打包前校验所有符号链接必须为相对路径且解析后不逃逸上传根目录；越界符号链接直接 fail-closed 报错（列出路径），不静默跟随打包宿主机外文件。
- 限额预检：打包落临时文件后在发请求前校验压缩体积 ≤ 128 MiB、展开体积 ≤ 512 MiB（或由 `capabilities` 覆盖）。
