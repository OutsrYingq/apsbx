# 常见问题排查与管理员申请清单

## 一、常见报错速查表

| 现象 / 退出码 / 错误码 | 真实原因 | 正确处理动作 |
| --- | --- | --- |
| `exit 2` 缺少 `AP_BASE_URL` 或 Token | 当前终端未注入环境变量，也未配置默认 Profile | 设置 `AP_BASE_URL` + `AP_SANDBOX_TOKEN`（或 `AP_SANDBOX_TOKEN_FILE` / `apsbx profile set`） |
| TLS `certificate signed by unknown authority` | 自托管 AP 使用私有 CA，系统信任库未包含该根证书 | 设置 `AP_CA_FILE=/path/to/ca.pem`（`apsbx` 永不关闭 TLS 校验） |
| `exit 3` `REDIRECT_BLOCKED` | `AP_BASE_URL` 指向了会触发 301/302 跳转的地址（如 `http://` 跳 `https://`） | 把 `AP_BASE_URL` 改为最终直达的精确 `https://` 地址，防重定向泄露 Bearer Token |
| `exit 3` `401 UNAUTHORIZED` | Caller Key 缺失、已吊销、或误用了 CP 管理员 Token | 更换有效的 Sandbox Caller Key，不要重试旧密钥 |
| `exit 3` `422 SANDBOX_INTERNET_CAPABILITY_DISABLED` / `SANDBOX_MODEL_CAPABILITY_DISABLED` / `SANDBOX_INJECT_GATEWAY_DISALLOWED` | 平台或 Caller 没开对应权限，或在 `none`/`internet` 现场传了 `--inject-gateway` | 跑 `apsbx doctor` 看 `allowedNetworks`；需要走网关必须用 `gateway-only` 或 `internet-gateway` |
| `exit 5` `409 SANDBOX_UPLOAD_TARGET_EXISTS` | 首次目录上传 `/work/workspace` 前手动 `mkdir` 占用了目录，或目标已存在 | 首次上传前不要 `mkdir`；覆盖单个文件改用 `apsbx upload --file` |
| `exit 5` `409 SANDBOX_WRITE_FENCED` | 沙箱存在未收敛的 `starting`/`unknown` 写操作 | 跑 `apsbx recover --list` 查待收敛 key，等 ~30s 观察收敛；若决定放弃可直接 `apsbx delete --sandbox <id> --wait` |
| `exit 5` `download` 返回 `503` 且 `nextAction: "use_export"` | 旧版沙箱 daemon 尚不支持 `GET /v1/files`（**不是文件缺失**） | 直接运行返回的 `nextCommand`（改走 `apsbx export`） |
| `exit 7` `LOCAL_FILE_EXISTS` 或 `INTEGRITY_VERIFICATION_FAILED` | 本地目标文件已存在（默认防覆盖）或下载流截断/哈希不符 | **绝不运行 `delete`**；换新输出路径（或确认后加 `--overwrite`），或趁未过 `deadlineAt` 重试下载 |
| `exit 10` `category: "unknown"` / `SANDBOX_OPERATION_UNKNOWN` | 控制面或反向代理超时/断连（含大文件慢上传在 60s 被网关断开），结果未知 | **`retrySafe: false`，绝不换键重发**；直接运行返回的 `apsbx recover ...` 查回原操作状态 |
| 沙箱内 `No space left on device` (`ENOSPC`) | `$HOME`（`/home/sandbox`）或 `/tmp` 仅 256 MiB，被下载包或默认缓存撑爆 | 把工具装到 `/work/tools` 与 `/work/bin`，把 `GOCACHE`/`GOPATH`/`UV_CACHE_DIR`/`npm_config_cache`/`BUN_INSTALL_CACHE_DIR` 全指到 `/work/cache`，下载包解压后立刻删除 |
| 沙箱内 OMP 调网关报 `403 protocol_not_allowed` | AP `baseline-v2.72` 沙箱网关默认仅授权 `responses` 协议 | 在 `models.yml` 中使用 `api: openai-responses`（若需 `chat`/`messages` 协议，需先升级 AP 侧网关多协议授权） |
| Windows `export` 创建符号链接失败 | 导出归档包含符号链接，但当前 Windows 账号未开启开发者模式/符号链接权限 | 改用 `apsbx export --archive-only --archive-out ./export.tar.gz --manifest-out ./manifest.json` 先把校验通过的归档无损保存下来 |

---

## 二、给平台管理员的开通申请模板

如果你执行 `apsbx doctor` 发现没有账号、缺少联网/模型权限或没有可用模板，可以直接把下面这段发给你们的 AP 平台管理员（按需勾选）：

> **申请开通 AP Sandbox Caller 权限**
> - **期望 Caller ID**：`<your-team-or-name>`（仅小写字母、数字、`.`、`_`、`-`）
> - **并发配额**：`maxActive: 2`，`maxQueued: 8`
> - **网络与模型需求**（按需保留）：
>   - 需要从公网下载语言工具链与依赖：`allowInternet: true`
>   - 需要在沙箱内经 AP 网关运行嵌套 Agent：`gateway.models: ["<model-name>"]`，`maxRequests: 200`，`maxConcurrent: 2`
> - **推荐基础模板**：1 张固定 `linux/amd64` digest 的通用镜像（例如 `index.docker.io/library/node@sha256:<amd64-digest>`，`uid: 1000`，`gid: 1000`，`defaultWorkdir: "/work/workspace"`，无需预装任何 AP 组件）
> - **请通过安全通道提供**：控制面 HTTPS 地址（`AP_BASE_URL`）、自托管私有 CA 证书（如有）以及一次性签发的 Caller Key。
> - **反向代理提示**（若经 Nginx/Traefik 暴露）：Sandbox 路由建议放宽请求体至 `132m`、关闭上传/响应缓冲、并将读超时调至 `>= 360s`（避免慢上传在默认 60s 被断连）。
