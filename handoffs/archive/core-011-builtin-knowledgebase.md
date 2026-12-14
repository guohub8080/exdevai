---
id: core-011-builtin-knowledgebase
status: CLOSED
owner: worker
base_commit: 4a4724d
platforms_required:
  - any
writable_paths:
  - internal/knowledgebase/**
  - cmd/exdevai/**
  - handoffs/active/core-011-builtin-knowledgebase.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

为 `exdevai knowledgebase` 增加**内置共享经验卡（`//go:embed`）+ 本机增量覆盖**机制：将 18 张通用高信噪比工程经验卡直接内置进 `exdevai` 仓库与二进制，任意新机器装完即开箱可用（`index` / `search` / `show` 默认合并内置共享卡与本机 `~/.exdevai/knowledgebase`，同 `id` 以本机为准），并提供 `--local-only` 选项只查看本机目录。

### 具体要求

1. **内置共享卡资产（`internal/knowledgebase/builtin/` + `builtin.go`）**
   - 收录 18 张通用经验卡为 UTF-8 LF Markdown 文件（frontmatter 含 `id` / `title` / `tags` / `created`，文件名与 `id` 一致且满足 `ValidID`，脱敏 `@guohub8080` 为 `@your-scope`，零外部依赖，严禁 `kb` 简拼）。
   - 新增 `internal/knowledgebase/builtin.go`，通过 `//go:embed builtin/*.md` 导出 `BuiltinFS() fs.FS`。
2. **两层合并读取与覆盖（`internal/knowledgebase/knowledgebase.go`、`write.go`）**
   - `Options` 新增 `BuiltinFS fs.FS`（为 `nil` 时保持纯本机行为）。
   - 正式区 `Index(..., false)`、`Search`、`Show(..., false, ...)` 合并 `BuiltinFS` 与本机目录，同 `id` 本机覆盖内置；收件箱（`inbox=true`）与 `inbox list|approve|reject` 仅读本机 `inbox/`，不混入内置卡。
   - `Add` 仍只写本机目录；显式 `--id` 仅查本机重名（允许本机显式覆盖内置卡），自动生成 `id` 同步避开内置卡重名以防意外遮蔽。
3. **CLI 接线与版本升级（`cmd/exdevai/cmd_knowledgebase.go`、`cmd/exdevai/main.go`）**
   - `index`、`search`、`show` 新增布尔开关 `--local-only`；未传时默认传入 `knowledgebase.BuiltinFS()`，传入时 `BuiltinFS` 置 `nil`。
   - 更新 `usageText`、`commandUsage["knowledgebase"]` 与 `knowledgebaseSubUsage`，并将 `Version` 升至 `0.4.1`。
4. **单元测试与静态守卫**
   - `internal/knowledgebase/knowledgebase_test.go`：校验内置卡完整性（18 张、frontmatter/id/LF/可检索 `rust-multi-agent-build-tuning` 等）、合并排序、本机覆盖内置、收件箱隔离、`add` 自动 `id` 避撞与显式 `--id` 覆盖。
   - `cmd/exdevai/v02_test.go` 与 `v021_test.go`：更新 `TestKnowledgebaseCLI`（区分默认含内置与 `--local-only`）、新增默认空 `HOME` 开箱检索/阅读与本机覆盖 CLI 测试、扩展 `TestKnowledgebaseNeverAbbreviated` 覆盖 `internal/knowledgebase/builtin/`、同步 `Version == "0.4.1"`。

### 明确不做（Non-goals）

- 不引入任何外部 Go 依赖，不增加网络请求或自动同步后台服务。
- 本单代码提交不修改 `AGENTS.md`、`spec/README.md`、`README.md`、`skills/`；文档与 Skill 同步在结单归档阶段落地。
- 严禁执行 `git push` 或任何强推命令。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-011-builtin-knowledgebase.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`26ebf5d`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（含 `windows/amd64`、`linux/amd64` 交叉编译） | `26ebf5d` | `go vet` / `go test -count=1 ./...` / 双平台交叉编译 / `check` 6/6 / `scope` 全 `rc=0` | PASS |

- **写锁自检**：`go run ./cmd/exdevai scope handoffs/active/core-011-builtin-knowledgebase.md` → `rc=0`（27 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无
- **建议上游同步的规则或 Spec 变更**：
  - 结单时同步更新 `spec/README.md` 四.7 节 `knowledgebase` 规格（内置共享卡 + 本机覆盖 + `--local-only`）；
  - 同步更新 `README.md` 与 `SKILL.md`（含 `internal/templates/assets/skill/SKILL.md` 与 `skills/exdevai/SKILL.md` 逐字节一致），说明内置共享卡开箱即用与通用新坑晋升回内置库的路径。
