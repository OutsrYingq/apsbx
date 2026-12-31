# 实战场景剧本（Scenarios）

下面 5 个剧本覆盖 AP Sandbox 最常见的真实用法。每个剧本都标明了**自然语言入口**、**底层确定性命令**以及**容易踩的坑**。

---

## 场景 1：干净 Linux 装指定 Go 版本跑测并原场复测（最常用）

**你对本地 Agent 说的话**：
> “用 AP Sandbox 把当前 Go 项目放到干净的 Linux 临时环境，按 `go.mod` 装 Go 1.24.2 跑测试；如果失败就分析原因，传补丁在同一个沙箱里复测，把最终报告和补丁带回到 `./sandbox-outputs/`，不要改我现在的工作树。”

**实际执行链路（本地 Agent 驱动，不碰模型网关）**：

```powershell
# 1. 查能力与模板
apsbx doctor
apsbx templates

# 2. 创建联网现场（不传 --inject-gateway）
$sbx = (apsbx create --template node24-dev --network internet --label task=go-test --wait | ConvertFrom-Json).sandbox.id

# 3. 预检排秘范围并原子上传到 /work/workspace
apsbx upload --src . --dry-run
apsbx upload --sandbox $sbx --src . --dest /work/workspace

# 4. 零 sudo 安装 Go 到 /work/tools（下载包落 /work/cache/dl 后立刻删除）
apsbx exec --sandbox $sbx --cwd /work --timeout 300 --wait -- sh -lc '
  set -eu
  mkdir -p /work/tools /work/cache/dl /work/cache/go-build /work/cache/go
  curl -fsSL "https://go.dev/dl/go1.24.2.linux-amd64.tar.gz" -o /work/cache/dl/go.tgz
  tar -C /work/tools -xzf /work/cache/dl/go.tgz
  rm -f /work/cache/dl/go.tgz
  /work/tools/go/bin/go version
'

# 5. 首轮测试，完整日志写 /work/outputs/ 避免撑爆上下文
apsbx exec --sandbox $sbx --cwd /work/workspace `
  --env PATH=/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin `
  --env GOCACHE=/work/cache/go-build `
  --env GOPATH=/work/cache/go `
  --wait -- sh -lc 'go test -v ./... > /work/outputs/round-1.txt 2>&1'

# 6. 若失败，在 5 分钟闲置窗内传补丁原地复测（不重建沙箱）
apsbx upload --sandbox $sbx --file ./candidate.patch --dest /work/inputs/candidate.patch
apsbx exec --sandbox $sbx --cwd /work/workspace `
  --env PATH=/work/tools/go/bin:/usr/local/bin:/usr/bin:/bin `
  --env GOCACHE=/work/cache/go-build `
  --env GOPATH=/work/cache/go `
  --wait -- sh -lc 'git apply /work/inputs/candidate.patch && go test ./... > /work/outputs/round-2.txt 2>&1'

# 7. 校验下载成果，确认无误后再释放
apsbx download --sandbox $sbx --remote outputs/round-2.txt --out ./sandbox-outputs/round-2.txt
apsbx delete --sandbox $sbx --wait
```

**关键提醒**：`download --remote` 传相对 `/work` 的 `outputs/round-2.txt`（不加 `/work/` 前缀）；首次上传 `/work/workspace` 前不要手动 `mkdir`。

---

## 场景 2：严格离线（`none`）复验 PR 或第三方补丁

**你对本地 Agent 说的话**：
> “用 AP Sandbox 的离线模式（`none`）把当前仓库和 `./pr.patch` 放进去跑 `go test -mod=vendor ./...`，绝对不要联网，把测试报告带回来。”

**实际执行链路**：

```powershell
$sbx = (apsbx create --template go-offline --network none --label task=offline-verify --wait | ConvertFrom-Json).sandbox.id
apsbx upload --sandbox $sbx --src . --dest /work/workspace
apsbx upload --sandbox $sbx --file ./pr.patch --dest /work/inputs/pr.patch

apsbx exec --sandbox $sbx --cwd /work/workspace `
  --env GOPROXY=off --env GOCACHE=/work/cache/go-build `
  --wait -- sh -lc 'git apply /work/inputs/pr.patch && go test -mod=vendor ./... > /work/outputs/verify.txt 2>&1'

apsbx download --sandbox $sbx --remote outputs/verify.txt --out ./sandbox-outputs/verify.txt
apsbx delete --sandbox $sbx --wait
```

**关键提醒**：`none` 下 DNS 与所有出站全断。若项目没有 `vendor/`，需提前准备好离线依赖包上传到 `/work/inputs/`（Python wheelhouse / Go modcache / npm offline cache），绝不要静默升级为 `internet`。

---

## 场景 3：通用 `node24-dev` 上现装 `uv` + `go` + `bun` + `omp` 跑嵌套 Agent（已实测）

**你对本地 Agent 说的话**：
> “在 AP Sandbox 里用 `node24-dev` 开 `internet-gateway`，装好 `uv`、`go`、`bun 1.5.0` 和 `omp 19.8.9`，导入我的 `./omp-config/`（`config.yml` 和 `models.yml`），让沙箱里的 OMP 按 `./prompt.txt` 修复问题并输出补丁，把结果带回来。”

**核心注意事项（全部来自真实集群实测）**：
- 必须用 `--network internet-gateway`（`internet` 会拒绝 `--inject-gateway`，`none` 无法连网关）；
- `@oh-my-pi/pi-coding-agent@19.8.9` 要求 **Bun `>= 1.4.4`**（实测 `bun 1.5.0` 通过，`1.2.x` 直接报错）；
- `models.yml` 经 AP 网关在 `baseline-v2.72` 上需配置 `api: openai-responses`、`baseUrl: __AP_GATEWAY_URL__/v1`、`apiKey: AP_GATEWAY_TOKEN`（`openai-completions` 会返回 `403 protocol_not_allowed`）；
- 安装阶段**不加** `--inject-gateway`，执行 OMP 阶段再加 `--inject-gateway`，并用 `--stdin-file ./script.sh -- sh -s` 避免 PowerShell/bash 引号转义问题；
- 完整脚本见内嵌 Skill 参考 [skills/apsbx-remote-agent/references/omp.md](../skills/apsbx-remote-agent/references/omp.md)（Codex CLI 见 [codex.md](../skills/apsbx-remote-agent/references/codex.md)）。

---

## 场景 4：中途断网 / 终端意外关闭 / 返回退出码 `10` 时无损抢救

**你对本地 Agent 说的话**：
> “刚才跑 AP Sandbox 的命令断连了（或者返回了退出码 10），别重跑，先帮我查一下任务还在不在，把产物救回来。”

**实际执行链路**：

```powershell
# 1. 先查本地非敏感恢复日志（不依赖终端历史）
apsbx recover --list

# 2. 按原幂等键只读查回（绝不换新 key 重发 POST）
apsbx recover --sandbox $sbx --exec-key ex_2026...

# 3a. 若仍在 running：继续长轮询等待（不杀远端进程）
apsbx wait --sandbox $sbx --exec <execId>

# 3b. 若已结束且 contentAvailable=true：立刻抢救 /work/outputs
apsbx export --sandbox $sbx --path outputs --out-dir ./sandbox-outputs

# 4. 成果确认落盘后再清理
apsbx delete --sandbox $sbx --wait
```

---

## 场景 5：自动化脚本 / CI 批量追踪与清理

外部脚本或 CI 系统只需给每批现场打业务标签，按确定性 JSON 与退出码驱动：

```bash
# 创建时打最多 8 个精确匹配标签
ID=$(apsbx create --template node24-dev --network none \
  --label batch=nightly-01 --label repo=demo --wait | jq -r '.sandbox.id')

# 断线或另一进程按标签精确找回（多个 --label 为 AND 精确匹配）
apsbx list --state ready --label batch=nightly-01 --label repo=demo

# 导出完整日志到文件（逐片校验 SHA-256）
apsbx logs --sandbox "$ID" --exec "$EXEC_ID" --stream stdout --out ./ci-stdout.log
```
