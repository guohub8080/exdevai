---
id: core-003-oss-github-onboarding
status: OPEN
owner: go-worker
base_commit: 7acc548
platforms_required:
  - macos
writable_paths:
  - cmd/**
  - internal/**
  - skills/**
  - .github/**
  - LICENSE
  - README.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - handoffs/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

将 `exdevai` 打磨为标准 GitHub 开源形态，彻底解决“陌生项目 / 陌生机器上的 AI 怎么第一时间发现并学会使用 `exdevai`”的问题：
1. 在仓库标准对外路径发布 `skills/exdevai/SKILL.md`（供 `npx skills add guohub8080/exdevai` 等外部安装器直接发现），并与内置 `SKILL.md` 机械守卫逐字节一致；
2. 增强 `exdevai init` 支持 `--skill`、`--agents`、`--all`（让任意接入项目 1 条命令自带项目级 Skill 与 `AGENTS.md` 骨架）；
3. 补齐开源标配：`LICENSE`（MIT）、`.github/workflows/ci.yml`（macOS / Linux / Windows 三端矩阵 CI），以及清晰易读的开源首页 `README.md`；将 `Version` 升至 `0.2.1`。

### 明确不做（Non-goals）

- **不引入任何外部 Go 依赖**（`go.mod` 保持零 `require`，无 `go.sum`）。
- **严禁出现 `kb` 简拼**（沿用全称 `knowledgebase` 与 `TestKnowledgebaseNeverAbbreviated` 守卫）。
- **不修改 `AGENTS.md`、`spec/**`、`exdevai.toml`、`go.mod`、`handoffs/README.md`、`handoffs/TEMPLATE.md`**。
- **严禁 `git push`**；严禁往 `/tmp` 写持久文件；单元测试隔离在 `t.TempDir()` 与假 `HOME`。

### 具体规格（完整细则见 `spec/README.md` 第四节第 1、9 项）

1. **标准开源对外 Skill：`skills/exdevai/SKILL.md`**
   - 将 `internal/templates/assets/skill/SKILL.md` 逐字节同步到仓库顶层 `skills/exdevai/SKILL.md`（`skills/exdevai/` 内**只放纯 Markdown，不放任何 `.go` 文件**，防止 `npx skills add` 把源码文件复制进用户 `~/.agents/skills/`）。
   - 在 `internal/templates/skill_test.go` 增加单元测试 `TestEmbeddedSkillMatchesPublishedSkill`：断言 `skills/exdevai/SKILL.md` 与内置 `SkillMD()` 逐字节完全一致（防止未来漂移）。
2. **增强 `exdevai init`：`--skill` / `--agents` / `--all`**
   - `--skill`：幂等将内置 `SKILL.md` 写入目标仓库的 `.agents/skills/exdevai/SKILL.md`（已存在且未传 `--force` 时跳过并打印 `[INFO]`）。
   - `--agents`：新增内置模板 `internal/templates/assets/AGENTS.md`（≤ 45 行通用极简骨架，说明核心红线、`handoffs/` 工单协议、`exdevai check/scope/verify/knowledgebase` 入口），幂等写入目标仓库根 `AGENTS.md`（已存在且未传 `--force` 时跳过，绝不覆盖老项目宪法）。
   - `--all`：等价于同时开启 `--hooks --skill --agents`（不自动修改 git config，激活钩子仍需显式 `--activate-hooks`）。
   - 补齐 `internal/templates/templates_test.go` 与 `cmd/exdevai` CLI 测试，验证 `--skill`、`--agents`、`--all`、幂等跳过、`--force` 覆盖，以及用生成的 `AGENTS.md` 跑 `exdevai check` 100% 通过！
3. **开源标准文件与三端 CI**
   - `LICENSE`：标准 MIT License（Copyright (c) 2026 guohub8080）。
   - `.github/workflows/ci.yml`：触发 `push`（`main` / `dev/**`）与 `pull_request`，`strategy.matrix.os: [ubuntu-latest, macos-latest, windows-latest]`，使用 `actions/checkout@v4` + `actions/setup-go@v5`（Go `1.23`），运行 `go vet ./...`、`go test -count=1 ./...`、`go run ./cmd/exdevai check`。
   - 更新 `README.md`（控制在 ≤ 150 行）：顶部清晰呈现「30 秒上手三步（装二进制 → 装 Skill：`exdevai skill install` 或 `npx skills add guohub8080/exdevai` → 任意项目接入：`exdevai init --all --activate-hooks`）」、解释三层 AI 自动发现机制（本机全局 Skill / 随仓 `.agents/skills/` + `AGENTS.md` / Git Hooks 硬兜底），并同步 `init` 新选项速查。
   - `cmd/exdevai/main.go` 中 `Version` 升至 `0.2.1`（更新对应测试）。

### 验收门禁（两步交卷：先提交代码，实跑全部门禁，再单独提交回填 RECEIPT）

1. `go vet ./...` → **rc=0**
2. `go test -count=1 ./...` → **rc=0**（含 `TestEmbeddedSkillMatchesPublishedSkill`、`TestKnowledgebaseNeverAbbreviated` 与新增 `init` 用例）
3. 跨平台交叉编译（产物放 `dev_temp/`，验证后清理）：
   - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
   - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
4. 自举验收：
   - `go run ./cmd/exdevai check` → **rc=0**（6/6）
   - `go run ./cmd/exdevai verify go` → **rc=0**
   - `go run ./cmd/exdevai scope handoffs/active/core-003-oss-github-onboarding.md` → **rc=0**
5. 显式 `git add` 提交代码（提交 A）→ 实跑上述门禁 → 回填 `RECEIPT` 与 `status: READY_FOR_REVIEW` 单独提交（提交 B）→ 清理 `dev_temp/`，确认 `git status -sb` 干净、严禁 `git push`。

### 决策边界

- 若发现 `skills/exdevai/SKILL.md` 或 `.github/workflows/ci.yml` 与现有内置规则（如 `no-tmp-hardcode`）产生意外误报，立即停手置 `status: BLOCKED` 或在 `RECEIPT` 说明原因；严禁私改只读文件或放宽规则。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| macos | | | | PENDING |

- **交叉编译结果**：
- **自举验收与写锁自检**：
- **待裁决 / 阻塞项**：
- **建议上游同步的规则或 Spec 变更**：
