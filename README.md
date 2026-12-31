# apsbx

`apsbx` 是面向 AI Agent（Codex、OMP、Pi 等）与工程自动化的 **AP Sandbox** 单二进制 CLI 与内嵌 Skill 套装。它只消费 AgentPlatform 控制面公开 HTTP API（基于 `baseline-v2.72`），不依赖 Kubernetes、集群内网或 AP 内部包。

## 核心特点

- **AI-Native 确定性输出**：`stdout` 始终输出单条稳定 JSON，`stderr` 输出进度与诊断；远端进程退出码、AP 状态、传输完整性与业务结果严格分离。
- **默认安全与幂等恢复**：不接受命令行明文 Token、拒绝跨站重定向、支持自托管 CA；写操作前先本地原子落盘幂等键，断连或 `SANDBOX_OPERATION_UNKNOWN` 时返回精确 `apsbx recover` 指令，绝不盲目重放。
- **受保护的文件传输**：目录上传默认遵守 `.gitignore` 并排除常见密钥与依赖缓存，支持 `--dry-run`；下载与导出逐字节校验 SHA-256、长度、`multipart/mixed` 结束边界与符号链接图，原子落盘且默认拒绝覆盖已有本地文件；校验失败绝不自动删除远端现场。
- **内嵌 Skill 同步分发**：单一静态二进制自带匹配的 `SKILL.md` 与场景参考文档，一条命令安装到宿主 Agent。

## 构建与快速开始

```powershell
# 构建单二进制
go build -o apsbx.exe ./cmd/apsbx   # Windows
# go build -o apsbx ./cmd/apsbx     # Linux / macOS

# 安装内嵌 Skill 到默认 ~/.agents/skills/apsbx
./apsbx skill install

# 配置平台地址与受限 Caller Key（不放命令行参数）
$env:AP_BASE_URL = "https://ap.example.internal"
$env:AP_SANDBOX_TOKEN = "<your-caller-key>"
# 自托管私有 CA 时可选：
# $env:AP_CA_FILE = "C:\path\to\ca.pem"

# 1. 检查权限、网络模式与可用模板
./apsbx doctor
./apsbx templates

# 2. 创建现场并等待就绪
./apsbx create --template linux-dev --network internet --label task=demo --wait

# 3. 预检并上传当前工作目录
./apsbx upload --sandbox <id> --src . --dest /work/workspace --dry-run
./apsbx upload --sandbox <id> --src . --dest /work/workspace

# 4. 执行命令并等待完成（返回有限日志预览）
./apsbx exec --sandbox <id> --cwd /work/workspace --wait -- sh -lc 'go test ./... > /work/outputs/report.txt 2>&1'

# 5. 校验下载成果到本地独立目录
./apsbx download --sandbox <id> --remote outputs/report.txt --out ./sandbox-outputs/report.txt

# 6. 确认成果后显式释放
./apsbx delete --sandbox <id> --wait
```

完整设计与退出码/恢复协议见 [docs/design-m0.md](docs/design-m0.md)。
