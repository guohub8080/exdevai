---
id: core-005-presets-verify-os
status: READY_FOR_REVIEW
owner: worker
base_commit: 331d983
platforms_required:
  - any
writable_paths:
  - internal/**
  - cmd/**
  - handoffs/active/core-005-presets-verify-os.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

补齐跨平台多语言按需组合的两处便利性增强：
1. `[verify.<target>]` 步骤支持可选 `os` 字段按操作系统过滤执行；
2. `exdevai init --preset` 支持内置多语言原子预设按逗号自由组合（`go`、`rust`、`py`、`ts`）。

### 具体要求

1. **门禁步骤 `os` 过滤（`internal/config` + `internal/verify`）**
   - `config.Step` 新增 `OS []string` 与 `MatchesOS(goos string) bool`；`[verify.<target>].steps` 的内联表支持可选键 `os`。
   - `os` 可写单个字符串（`os = "windows"`）或非空字符串数组（`os = ["macos", "linux"]`）；合法值严格小写：`darwin`、`macos`（归一化为 `darwin`）、`linux`、`windows`。
   - 未知系统名、大小写不符、空串、空数组、非字符串元素或重复系统（含 `["macos", "darwin"]`）均按配置错误报带行号的错误（`exit 2`）。
   - `verify.Run` 依次检查每条步骤的 `step.MatchesOS(runtime.GOOS)`：
     - 命中或未配置 `os` 时正常执行；
     - 不命中时跳过 `stepDir` 校验与子进程启动，打印 `==> [<序号>. <cmd>] SKIPPED (os=<os列表>, current=<goos>)`，不视为失败、不影响后续步骤序号；全部步骤都被跳过时返回 `exit 0`。
2. **多语言组合预设（`internal/templates` + `cmd/exdevai`）**
   - `exdevai init --preset <list>` 支持逗号组合 `go`、`rust`、`py`、`ts`（如 `--preset ts`、`--preset rust,ts`、`--preset go,ts,py`），顺序按用户输入保留。
   - 校验严格：未知预设、空项（如 `"rust,"`、`",ts"`）、重复预设（如 `"ts,ts"`）一律报错 `exit 2` 且不写入任何文件。
   - 不传 `--preset` 时完全保持现有默认行为（`assets/exdevai.toml` 含 `go,docs` 且 `# rules` 注释）；传入 `--preset` 时：
     - `[guards].rules` 自动启用通用跨平台规则（`git-lf`、`no-tracked-bin`、`no-tmp-hardcode`）+ 所选语言的专属规则（`rust` → `rust-no-unwrap`，`py` → `py-utf8`，`ts` → 7 条 `ts-*`，`go` 无额外专属规则），去重保序。
     - `[verify.*]` 仅生成 `[verify.docs]` 与所选语言各自的 `[verify.<lang>]`（不再把无关的 `[verify.go]` 带进纯 TS/Rust 仓）。
     - 仅当所选预设包含 `ts` 时额外生成 `eslint.config.js`。
     - 已有 `exdevai.toml` / `eslint.config.js` 在未传 `--force` 时仍绝不覆盖，并在 stdout 提示需手动补充的 `rules` 行与 `[verify.*]` 块。
3. 单元测试与端到端测试覆盖全部新增解析、过滤、组合预设、错误处理与 `init --preset rust,ts` → `git commit` → `exdevai check` 通过闭环。

### 明确不做（Non-goals）

- 不修改根 `AGENTS.md`、`spec/` 与 `README.md`；需要同步的规格写在 `RECEIPT` 提议，由 Planner 结单时落地。
- 不做跨平台模板文件以外的语言工程初始化（如不生成 `Cargo.toml` / `pyproject.toml` / `go.mod`）。
- 不引入任何第三方 Go 依赖。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-005-presets-verify-os.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`27a99e7`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（交叉编译 `windows/amd64`、`linux/amd64` 通过） | `27a99e7` | `go vet` + `go test -count=1 ./...` rc=0；`check` rc=0 | PASS |

- **写锁自检**：`exdevai scope handoffs/active/core-005-presets-verify-os.md` → `rc=0`（11 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无。
- **建议上游同步的规则或 Spec 变更**：
  1. `spec/README.md` 与 `README.md` 的 `[verify.<target>]` 契约补充步骤可选 `os` 字段（单字符串或非空字符串数组，支持 `darwin` / `macos` / `linux` / `windows` 严格小写，`macos` 归一化为 `darwin`，不匹配平台打印 `SKIPPED` 并跳过执行）。
  2. `spec/README.md` 与 `README.md` 的 `init --preset` 说明更新为支持 `go,rust,py,ts` 按逗号自由组合（默认启用通用底座规则 + 所选语言规则，仅生成 `[verify.docs]` 与所选语言各自的 `[verify.<lang>]`，含 `ts` 时生成 `eslint.config.js`）。
