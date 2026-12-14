---
id: core-012-knowledgebase-publish
status: CLOSED
owner: worker
base_commit: ef70117
platforms_required:
  - any
writable_paths:
  - internal/knowledgebase/**
  - cmd/exdevai/**
  - handoffs/active/core-012-knowledgebase-publish.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

为 `exdevai knowledgebase` 新增原生一键上传子命令 `publish`，支持在任意项目目录、任意平台（macOS / Linux / Windows，无需本地克隆 `exdevai` 仓库）将本机经验卡经过本地格式与防泄密安检后，直接发布到远程共享库 `internal/knowledgebase/builtin/<id>.md`（默认直推 `main`，可选 `--pr` 提 PR、`--dry-run` 仅安检预览）。

### 具体要求

1. **上传与安检核心（`internal/knowledgebase/publish.go`）**
   - 零外部依赖：仅用 Go 标准库 `net/http`、`encoding/json`、`encoding/base64`、`os/exec` 实现。
   - **本地结构与安检门（`ValidateForPublish`）**：
     - 校验 `ValidID(id)`、合法 UTF-8、LF 行尾规范化、frontmatter 必填字段（`id == 文件名`、`title`、`tags`、`created`）及非空正文；
     - 扫描禁止上传到公开共享库的内容：简拼标识符（与 `TestKnowledgebaseNeverAbbreviated` 同源正则）、常见密钥/token（`ghp_` / `gho_` / `ghu_` / `ghs_` / `github_pat_` / `AKIA...` / `sk-...` / `PRIVATE KEY` 块 / 非占位符 `_authToken=`）、本机绝对用户路径（`/Users/<name>/`、`C:\Users\<name>\`、`C:/Users/<name>/`，放行通用占位符如 `<user>` / `someone`）；命中即阻断并打印行号与原因（映射为 `exit 1`）。
   - **目标仓库与凭据解析**：
     - 仓库优先级：`--repo <owner/name>` > 环境变量 `EXDEVAI_SHARED_REPO` > 默认 `guohub8080/exdevai`；严格校验 `owner/repo` 格式；默认基分支 `main`（支持 `--branch`）。
     - 凭据优先级：`GITHUB_TOKEN` > `GH_TOKEN` > 自动执行 `gh auth token`；`--dry-run` 不需要凭据、不发起网络请求。
   - **GitHub Contents / PR API 发布**：
     - 幂等检测：先查远端同名文件，若内容（LF 规范化后）完全一致则打印 `[INFO]` 跳过不重复提交；否则新增或携带 `sha` 更新；
     - `--pr` 模式：基于目标基分支创建/复用分支 `knowledgebase/<id>`，写入文件后创建（或复用已有）Pull Request 并打印 URL。
2. **CLI 接线与版本（`cmd/exdevai/cmd_knowledgebase.go`、`cmd/exdevai/main.go`）**
   - 新增 `exdevai knowledgebase publish [--inbox] [--repo <owner/name>] [--branch <name>] [--pr] [--dry-run] [--dir <path>] <id>`。
   - 安检阻断或远端发布失败返回 `exit 1`；用法错误、缺卡或缺少凭据返回 `exit 2`。
   - 更新 `usageText`、`commandUsage["knowledgebase"]` 与 `knowledgebaseSubUsage`，`Version` 升至 `0.4.2`。
3. **测试与 CI 兼容**
   - 放宽 `TestBuiltinKnowledgebaseCardsValid` 的卡片数量断言（`!= 18` → `< 18`），确保今后仅上传新 `.md` 即可直接通过三端 CI，无需改 Go 代码。
   - `internal/knowledgebase/publish_test.go` 与 `cmd/exdevai/v02_test.go` / `v021_test.go`：基于 `httptest.NewServer` 100% 离线测试直推新建、更新、内容一致幂等跳过、`--pr` 新建与复用已有 PR、安检拦截（密钥/个人路径/简拼/缺字段）、`--dry-run` 零请求、`--inbox`、非法 `--repo` 与凭据回退逻辑；严禁触碰真实 GitHub。

### 明确不做（Non-goals）

- 不引入任何外部 Go 依赖。
- 本单代码提交不修改 `AGENTS.md`、`spec/README.md`、`README.md`、`skills/`；文档与 Skill 同步在结单归档阶段落地。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-012-knowledgebase-publish.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`4e7746d`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（含 `windows/amd64`、`linux/amd64` 交叉编译） | `4e7746d` | `go vet` / `go test -count=1 ./...` / 双平台交叉编译 / `check` 6/6 / `scope` 全 `rc=0` | PASS |

- **写锁自检**：`go run ./cmd/exdevai scope handoffs/active/core-012-knowledgebase-publish.md` → `rc=0`（8 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无
- **建议上游同步的规则或 Spec 变更**：
  - 结单时同步更新 `spec/README.md` 四.7 节、`README.md` 与 `SKILL.md`（写明 `knowledgebase publish` 用法、防泄密安检与“仅人类手动执行、AI 严禁擅自发布公开共享库”的边界）。
