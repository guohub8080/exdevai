---
id: core-008-rules-exclude-and-all-hits
status: CLOSED
owner: go-worker
base_commit: 22d1fd5
platforms_required:
  - macos
writable_paths:
  - cmd/**
  - internal/**
  - README.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - handoffs/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

响应 `songxml-engine` 真实接入 `exdevai` 暴露的两处工具缺口，按 `spec/README.md` 为内置局部硬约束补充：
1. **`[guards].rules_exclude = [...]`**：允许项目按 POSIX glob 排除已跟踪构建产物与历史探针目录（如 `["dist/**", "dist-playground/**", "spec/semantics/probes/**"]`），避免构建工具生成代码误卡 `ts-*` 等内置规则；
2. **`exdevai check --all-hits`**：取消每条规则默认 50 处打印截断，方便老项目一次性摸底全量分布。

### 明确不做（Non-goals）

- **不引入任何外部 Go 依赖**（`go.mod` 保持零 `require`，无 `go.sum`）。
- **严禁出现 `kb` 简拼**（保持 `TestKnowledgebaseNeverAbbreviated` 绿灯）。
- **不改现有默认排除列表的行为、不对 `git-lf` 应用 `rules_exclude`**（`rules_exclude` 未写或为 `[]` 时行为与现有完全一致）。
- **不修改 `AGENTS.md`、`spec/**`、`exdevai.toml`、`go.mod`、`handoffs/README.md`、`handoffs/TEMPLATE.md`**。
- **严禁 `git push`**；严禁往 `/tmp` 写持久文件。

### 具体规格（完整细则见 `spec/README.md` 第三节与第四节第 2 项）

1. **`internal/config` 扩展 `[guards].rules_exclude`**：
   - 在 `GuardsConfig` 新增可选字符串数组字段 `RulesExclude`（TOML 键 `rules_exclude`，缺省为 nil / 空）；
   - 配置加载阶段使用 `internal/glob.Compile` 校验每条模式合法性（非法 glob 如 `a/**b`、含 `..`、前导 `/` 等按配置错误报错 **`exit 2`** 并带明确信息）；
   - 去重或允许普通字符串数组均可，若为空数组行为等价于未配置。
2. **`internal/rules` 过滤与截断开关**：
   - 文件扫描类内置规则（除 `git-lf` 外的所有规则：`no-tracked-bin`、`py-utf8`、`no-tmp-hardcode`、`rust-no-unwrap` 与全部 7 条 `ts-*` 规则）在扫描已跟踪文件清单时，凡匹配 `rules_exclude` 中任一 glob 的 POSIX 相对路径一律跳过（**同样生效于 `hook pre-commit`**！）；
   - 保持默认每条规则最多打印 50 处命中并附 `共 N 处命中` 汇总；当调用方传入 `AllHits: true` 时打印全部命中不截断（仍可保留总数汇总）。
3. **`internal/governance` 与 `cmd/exdevai` 接线**：
   - `exdevai check` 新增 `--all-hits` 布尔选项（可与 `--no-strict-size` 任意组合；更新 `check --help` 文案）；
   - 在 `internal/templates/assets/exdevai.toml` 模板中以注释示例 `rules_exclude = []`（保持零打扰，不自动开启）；
   - 同步更新 `README.md` 的 `check` 选项与 `[guards]` 说明（保持精炼简洁）。
4. **补齐全面单元测试**：
   - `config_test.go`：`rules_exclude` 合法多行数组解析、空数组、非法 glob（如 `../x`、`a/**b`）报配置错；
   - `rules_test.go`：`rules_exclude = ["dist/**", "probes/**"]` 跳过命中目录内违规但仍检出源码违规、`git-lf` 不受 `rules_exclude` 影响、`AllHits: false` 超过 50 处截断 vs `AllHits: true` 完整输出全部 >50 处；
   - `governance_test.go` / `hooks_test.go` / `cmd/exdevai` CLI 测试：`exdevai check --all-hits` 与 `hook pre-commit` 同样尊重 `rules_exclude`。

### 验收门禁（两步交卷：先提交代码，实跑全部门禁，再单独提交回填 RECEIPT）

1. `go vet ./...` → **rc=0**
2. `go test -count=1 ./...` → **rc=0**
3. 跨平台交叉编译（产物放 `dev_temp/`，验证后清理）：
   - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
   - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
4. 自举验收：
   - `go run ./cmd/exdevai check` → **rc=0**（6/6）
   - `go run ./cmd/exdevai check --all-hits` → **rc=0**（6/6）
   - `go run ./cmd/exdevai verify go` → **rc=0**
   - `go run ./cmd/exdevai scope handoffs/active/core-008-rules-exclude-and-all-hits.md` → **rc=0**
5. 两步提交到 `dev/0.3.0`：先提交代码（提交 A）→ 在提交 A 上实跑上述门禁 → 单独提交回填 `RECEIPT` 与 `status: READY_FOR_REVIEW`（提交 B）→ 清理 `dev_temp/`，确认 `git status -sb` 干净、严禁 `git push`。

### 决策边界

- 若发现 `preset ts` 模板也需要顺带在注释里提示 `rules_exclude = ["dist/**"]`，可在 `internal/templates` 内顺手加注释并在 `RECEIPT` 注明；若涉及改只读文件或改变预设默认行为，先停手提议。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`b0e5c74`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| macos | `darwin/arm64`（macOS 27.0.1，Go 1.27.3） | `b0e5c74` | `go vet` + `go test -count=1 ./...` rc=0；`verify go` rc=0；`check` / `check --all-hits` 6/6 rc=0 | PASS |

- **交叉编译结果**：
  - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → `rc=0`
  - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → `rc=0`
- **自举验收与写锁自检**：
  - `go run ./cmd/exdevai check` → `rc=0`（6/6）
  - `go run ./cmd/exdevai check --all-hits` → `rc=0`（6/6）
  - `go run ./cmd/exdevai verify go` → `rc=0`（`[env] os=darwin/arm64 git=b0e5c74`）
  - `go run ./cmd/exdevai scope handoffs/active/core-008-rules-exclude-and-all-hits.md` → `rc=0`（13 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无。实现备注：按决策边界授权，除 `internal/templates/assets/exdevai.toml` 外，也在 `internal/templates/presets.go`（`TOMLForPreset`）的 `rules = [...]` 下方顺手附了一行注释形态的 `# rules_exclude = ["dist/**", "dist-playground/**"]` 提示，不改变任何预设默认行为。
- **建议上游同步的规则或 Spec 变更**：无（`spec/README.md` 已在发单前 `22d1fd5` 同步完成；本单已同步更新 `README.md`）。
