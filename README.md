# apsbx

`apsbx` 是面向 AI Agent（Codex、OMP、Pi 等）与工程自动化的 **AP Sandbox** 单二进制 CLI 与内嵌 Skill 套装。它只消费 AgentPlatform 控制面公开 HTTP API（基于 `baseline-v2.72`），零外部 Go 依赖，不直连 Kubernetes、daemon 或 AP 内部包。

## 核心特点

- **AI-Native 确定性输出**：`stdout` 始终输出单条稳定 JSON，`stderr` 输出进度与诊断；远端进程退出码、AP 状态、传输完整性与业务结果严格分离。
- **默认安全与幂等恢复**：不接受命令行明文 Token、拒绝跨站重定向、支持自托管 CA；写操作前先本地原子落盘幂等键，断连或 `SANDBOX_OPERATION_UNKNOWN` 时返回精确 `apsbx recover` 指令，绝不盲目重放。
- **受保护的文件传输**：目录上传默认遵守 `.gitignore` 并排除常见密钥与依赖缓存，支持 `--dry-run`；下载与导出逐字节校验 SHA-256、长度、`multipart/mixed` 结束边界与符号链接图，原子落盘且默认拒绝覆盖已有本地文件；校验失败绝不自动删除远端现场。
- **内嵌 Skill 同步分发**：单一静态二进制自带匹配的 `SKILL.md` 与场景参考文档，支持按宿主一键安装与升级。

## 构建、安装与跨平台打包

```powershell
# 从 Go 工具链直接安装
go install github.com/OutsrYingq/apsbx/cmd/apsbx@latest

# 或本地构建单二进制
go build -o apsbx.exe ./cmd/apsbx   # Windows
# go build -o apsbx ./cmd/apsbx     # Linux / macOS

# 生成四端静态发布包（linux/amd64, darwin/amd64, darwin/arm64, windows/amd64 + SHA256SUMS.txt）
pwsh -File scripts/build-release.ps1 -Version v0.1.0
# 或在 Linux / macOS：
# bash scripts/build-release.sh v0.1.0
```

安装内嵌 Skill 到宿主 Agent（可选 `--target agents|codex|omp|pi|claude` 或 `--dir <自定义目录>`）：

```powershell
./apsbx skill install                 # 默认写入 ~/.agents/skills/apsbx
./apsbx skill install --target codex  # 写入 ~/.codex/skills/apsbx
./apsbx skill install --target omp    # 写入 ~/.omp/agent/skills/apsbx
./apsbx skill status
```

发布到 GitHub Releases 后，终端用户可使用带 SHA-256 校验的安装脚本：

```powershell
# Windows PowerShell
.\scripts\install.ps1 -Repo "OutsrYingq/apsbx" -Version "v0.1.0" -SkillTarget agents

# Linux / macOS
# APSBX_REPO="OutsrYingq/apsbx" APSBX_VERSION="v0.1.0" bash scripts/install.sh
```

## 快速开始

### 1. 配置平台地址与受限 Caller Key

方式 A（纯环境变量，零配置文件）：

```powershell
$env:AP_BASE_URL = "https://ap.example.internal"
$env:AP_SANDBOX_TOKEN = "<your-caller-key>"
# 自托管私有 CA 时可选：
# $env:AP_CA_FILE = "C:\path\to\ca.pem"
```

方式 B（可选非敏感 Profile，仅存 URL / CA 路径 / Token 环境变量名，**绝不存明文 Token**）：

```powershell
./apsbx profile set --name dev --base-url https://ap.example.internal --token-env AP_DEV_TOKEN --default-template node24-dev --default
$env:AP_DEV_TOKEN = "<your-caller-key>"
```

### 2. 典型 5 分钟闭环

```powershell
# 1. 检查权限、网络模式与可用模板
./apsbx doctor
./apsbx templates

# 2. 创建现场并等待就绪
./apsbx create --template node24-dev --network internet --label task=demo --wait

# 3. 预检并上传当前工作目录
./apsbx upload --src . --dry-run
./apsbx upload --sandbox <id> --src . --dest /work/workspace

# 4. 执行命令并等待完成（返回有限日志预览）
./apsbx exec --sandbox <id> --cwd /work/workspace --wait -- sh -lc 'go test ./... > /work/outputs/report.txt 2>&1'

# 5. 校验下载成果到本地独立目录
./apsbx download --sandbox <id> --remote outputs/report.txt --out ./sandbox-outputs/report.txt

# 6. 确认成果后显式释放
./apsbx delete --sandbox <id> --wait
```

完整设计与退出码/恢复协议见 [docs/design-m0.md](docs/design-m0.md)。
