---
id: core-010-init-spec-scaffold
status: CLOSED
owner: worker
base_commit: 1570ba7
platforms_required:
  - any
writable_paths:
  - internal/templates/**
  - cmd/exdevai/**
  - handoffs/active/core-010-init-spec-scaffold.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

为 `exdevai init` 新增可选 `--spec` 脚手架开关（并纳入 `--all`），幂等生成极简 `spec/README.md` 技术规格大纲骨架，使新项目开箱与工单模板默认的 `readonly_specs: [AGENTS.md, spec/README.md]` 对齐，同时保持裸 `exdevai init` 不强行生成 `spec/`。

### 具体要求

1. **内置 `spec/README.md` 骨架与 `internal/templates` 扩展**
   - 新增 `internal/templates/assets/spec/README.md`（≤ 30 行、LF 行尾、无 `kb` 简拼），阐明其为唯一权威技术规格（Worker 只读）以及与 `AGENTS.md` / `docs/` / `handoffs/` 的职责边界，提供精简章节骨架。
   - `internal/templates/templates.go` 新增常量 `SpecRel = "spec/README.md"`、导出函数 `SpecREADME() []byte`，并在 `InitOptions` 新增 `Spec bool`。
   - `Init` 仅在 `opt.Spec == true` 时写入 `spec/README.md`；已存在且未传 `--force` 一律跳过不覆盖，传 `--force` 覆盖。
2. **CLI 接线（`cmd/exdevai/main.go`）**
   - `exdevai init` 新增布尔选项 `--spec`。
   - `--all` 等价于 `--hooks --skill --agents --spec`（仍不隐含 `--activate-hooks`）。
   - 更新 `usageText` 与 `commandUsage["init"]`。
3. **单元测试补齐**
   - `internal/templates/templates_test.go`：验证 `SpecREADME()` 行数 ≤ 30、LF 行尾及关键边界说明；验证 `Init` 未传 `Spec` 不创建、传 `Spec` 幂等跳过与 `--force` 覆盖、不触碰 `git config`。
   - `cmd/exdevai/v021_test.go`：同步 `--spec` 与 `--all` 等价性（`--hooks --skill --agents --spec`）、不覆盖已有 `spec/README.md` 与帮助文本断言。

### 明确不做（Non-goals）

- 裸 `exdevai init` 不默认生成 `spec/`（避免强行改动无需 `spec/` 的小型或存量仓库）。
- 不引入任何外部 Go 依赖，不改动 `Version`。
- 本单代码提交不改 `AGENTS.md`、`spec/README.md` 与 `README.md`；文档同步在结单归档阶段落地。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-010-init-spec-scaffold.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`f7a3e06`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（含 `windows/amd64`、`linux/amd64` 交叉编译） | `f7a3e06` | `go vet` / `go test -count=1 ./...` / 双平台交叉编译 / `check` 6/6 / `scope` 全 `rc=0` | PASS |

- **写锁自检**：`go run ./cmd/exdevai scope handoffs/active/core-010-init-spec-scaffold.md` → `rc=0`（6 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无
- **建议上游同步的规则或 Spec 变更**：
  - 结单时同步更新 `spec/README.md` 四.1 节 `exdevai init` 签名与 `--spec` / `--all` 说明；
  - 结单时同步更新 `README.md`「30 秒上手」与「子命令速查」表格中的 `--spec`、`--all` 及 `spec/README.md` 骨架说明。
