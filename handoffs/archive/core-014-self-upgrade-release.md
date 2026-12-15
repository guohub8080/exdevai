---
id: core-014-self-upgrade-release
status: CLOSED
owner: worker
base_commit: 3fb085c
platforms_required:
  - any
writable_paths:
  - internal/upgrade/**
  - cmd/exdevai/**
  - .github/workflows/**
  - handoffs/active/core-014-self-upgrade-release.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

为 `exdevai` 接入基于 GitHub Releases 预编译产物的原生版本自检与自动升级闭环：包含显式子命令 `exdevai upgrade [--check] [--force] [--repo <owner/name>]`、常规工作流命令内置 6 小时冷却期无感自动升级（离线静默放行、`hook` 与 CI 绝对豁免、升级后无缝转调新二进制），以及 GitHub Actions 自动交叉编译发版工作流（`.github/workflows/release.yml`）。

### 具体要求

1. **自动发版流水线（`.github/workflows/release.yml`）**
   - 监听 `main` 分支推送、`v*` tag 推送与 `workflow_dispatch`（`permissions: contents: write`）。
   - 解析 `cmd/exdevai/main.go` 的 `Version`，若对应 `v<Version>` Release 已存在（如仅 `knowledgebase publish` 新增卡片未改版本号）则直接跳过；否则先跑 `go vet`、`go test -count=1 ./...`、`exdevai check`，通过后以 `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` 交叉编译 6 个平台包（`darwin`/`linux` × `amd64`/`arm64` 为 `.tar.gz`，`windows` × `amd64`/`arm64` 为 `.zip`）与 `checksums.txt`（SHA-256），自动调用 `gh release create` 发布。
2. **自升级核心包（`internal/upgrade/upgrade.go`，纯 Go 标准库）**
   - 严格整数语义版本比对 `CompareSemver`（如 `0.10.0 > 0.9.0`）。
   - 通过 GitHub Releases API 查询 `/repos/<repo>/releases/latest`（仓库优先级 `--repo` > `EXDEVAI_SHARED_REPO` > `guohub8080/exdevai`；公开仓支持免登录访问，携带过期 token 401 时自动降级匿名重试；尚无 Release 返回 404 时友好提示不报错）。
   - **强制 SHA-256 完整性校验**：必须先下载并解析 `checksums.txt`，校验对应平台压缩包（`exdevai_<ver>_<os>_<arch>.tar.gz|.zip`）的 SHA-256 完全匹配后，在标准库内存安全解压出 `exdevai` / `exdevai.exe`（限制大小、防路径穿越）。
   - **跨平台安全自替换**：
     - 启动或升级前静默尝试清理残留 `<exe>.old`；
     - 在目标二进制同目录写临时文件、`chmod 0755`、**先 `Close()`**；
     - Unix 直接原子 `os.Rename(tmp, exe)`（新 inode，避免 macOS Apple Silicon 覆盖写引发签名失效 `SIGKILL`）；
     - Windows 先 `os.Rename(exe, exe+".old")` 移走运行中句柄，再 `os.Rename(tmp, exe)` 落新文件（失败自动回滚）。
   - **升级后联动同步**：以 `EXDEVAI_NO_AUTO_UPGRADE=1` 调用新二进制按需刷新已安装的全局 `~/.agents/skills/exdevai/SKILL.md`（若已存在则 `skill install --force`）并执行 `knowledgebase pull`（最佳努力，失败不回滚已升好的二进制）。
   - **6 小时冷却自动检查（`MaybeAutoUpgrade`）**：
     - 状态文件：`EXDEVAI_VERSION_CHECK_FILE` > `<home>/.exdevai/version-check.json`（默认冷却 6 小时，**发起检查即刷新时间戳**，确保断网环境下不会每次命令都等待超时；自动检查网络超时 ≤ 3 秒，任何网络/权限异常一律静默放行，不污染 `stdout`）；
     - 跳过条件：`EXDEVAI_NO_AUTO_UPGRADE=1`、`CI` / `GITHUB_ACTIONS` 环境、`go-build` 或 `.test` 临时编译二进制；
     - 自动升级成功后向 `stderr` 打印单行升级提示，并以 `EXDEVAI_NO_AUTO_UPGRADE=1` 无缝转调新二进制执行原参数、透传真实退出码。
3. **CLI 接线与版本（`cmd/exdevai/cmd_upgrade.go`、`cmd/exdevai/main.go`）**
   - 新增免仓库子命令 `exdevai upgrade [--check] [--force] [--repo <owner/name>]`。
   - `main()` 对 `init` / `check` / `scope` / `verify` / `handoff` / `knowledgebase` / `rules` / `skill install` 启用冷却自动检查（`hook`、`upgrade`、`version`、`skill print` 与 `-h`/`--help` 绝对跳过）；单元测试 `run()` 默认不触发真实网络，保持 100% 离线确定性。
   - `Version` 升至 `0.5.0`。
4. **单元测试**
   - `internal/upgrade/upgrade_test.go` 与 `cmd/exdevai/v02_test.go` / `v021_test.go`：100% 离线（`httptest.NewServer`）覆盖语义版本比较、`.tar.gz` 与 `.zip` 解压替换、SHA-256 篡改拒绝、Windows `.old` 改名替换模拟、6 小时冷却命中跳过、断网静默放行并写冷却戳、`go-build` 临时二进制跳过、`hook`/`CI`/`EXDEVAI_NO_AUTO_UPGRADE=1` 豁免及 CLI 用法校验。

### 明确不做（Non-goals）

- 不引入任何外部 Go 依赖，严禁 `kb` 简拼与 `/tmp/` 硬编码。
- 本单代码提交不修改 `AGENTS.md`、`spec/README.md`、`README.md`、`skills/`；文档与 Skill 同步在结单归档阶段落地。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-014-self-upgrade-release.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`0b51bcf`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（含 `windows/amd64`、`linux/amd64` 交叉编译） | `0b51bcf` | `go vet` / `go test -count=1 ./...`（13/13 包） / 双平台交叉编译 / `check` 6/6 / `scope` 全 `rc=0` | PASS |

- **写锁自检**：`go run ./cmd/exdevai scope handoffs/active/core-014-self-upgrade-release.md` → `rc=0`（8 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无
- **建议上游同步的规则或 Spec 变更**：
  - 结单时同步更新 `spec/README.md`（补充 `exdevai upgrade`、6 小时冷却自动检查与 `.github/workflows/release.yml` 预编译发版规格）、`README.md`（新增二进制安装/自动升级说明、`upgrade` 速查与 `EXDEVAI_NO_AUTO_UPGRADE`）及 `SKILL.md`（将 `exdevai upgrade` 纳入开工流程）。
