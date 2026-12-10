---
id: core-001-mvp
status: CLOSED
owner: go-worker
base_commit: 4b8ebbf
platforms_required:
  - macos
writable_paths:
  - cmd/**
  - internal/**
  - README.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - exdevai.toml
  - handoffs/README.md
  - handoffs/TEMPLATE.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

按 `spec/README.md` 完整实现 `exdevai` v0.1 零依赖 Go CLI 及其全套单元测试，并用编译出的 `exdevai` 对本仓库自身完成自举验收（`check` / `scope` / `verify` / `handoff status` / 跨平台交叉编译）。

### 明确不做（Non-goals）

- **不引入任何外部 Go 依赖**（`go.mod` 保持零 `require`，不生成 `go.sum`）。
- **不修改 `AGENTS.md`、`spec/README.md`、`exdevai.toml`、`.gitignore`、`.gitattributes`、`handoffs/README.md`、`handoffs/TEMPLATE.md`**（有需要调整的规格细节记在 `RECEIPT` 提议）。
- **不做交互式 TUI、不做网络请求、不自动执行 `git push`**。
- **严禁 `git push`**；严禁在 `/tmp` 创建持久文件或工作树（单元测试用 `t.TempDir()`，交叉编译临时产物放 `dev_temp/` 并在交卷前清理干净）。

### 具体规格（全部细节以 `spec/README.md` 为唯一权威）

1. **按 `spec/README.md` 第二节落地清晰的分包结构**：
   - `cmd/exdevai/main.go`（支持全局 `--root <dir>`、`-v` / `--version`、子命令帮助与准确退出码 `0 / 1 / 2`）
   - `internal/config`（零依赖 `exdevai.toml` 子集解析器 + 缺失文件默认值 + 语法错误明确报错）
   - `internal/frontmatter`（工单 YAML frontmatter 子集解析、必填键校验、保留正文的 `status` 原地更新）
   - `internal/glob`（POSIX `/` 严格 glob：`*` 不跨 `/`、`?` 不跨 `/`、`**/` 匹配 0+ 段、`/**` 匹配后代，以及两份 `writable_paths` 写锁相交判定）
   - `internal/gitutil`（纯 `os/exec` 封装 `git -C <root>`，解析 `-z` / `--no-renames` / `-uall` 与重命名双路径，统一 POSIX `/` 输出）
   - `internal/governance`（实现 `check` 全部 5 项机械守卫：工单格式与状态、跨平台验收矩阵一致性、活跃工单写锁不相交、`AGENTS.md` 行数与 LF 字节上限、`dev_temp/` 守卫；实现 `scope` 的 `base..HEAD`、`--commits` 与单 `IN_PROGRESS` 自动发现）
   - `internal/verify`（打印 `[env] os=<GOOS>/<GOARCH> git=<short-sha>`，按 `exdevai.toml` 顺序执行步骤，原样透传 stdout/stderr 与真实非零退出码）
   - `internal/handoff`（`status` / `new` / `close`）
   - `internal/hooks`（`pre-commit` 暂存区写锁拦截、`pre-push` 物理拦断 AI 误推、`agent-guard` PreToolUse stdin JSON 拦截与 `exit 2`）
   - `internal/templates`（`//go:embed` 内置脚手架模板，支撑 `exdevai init [--hooks] [--activate-hooks] [--force]`）
2. **编写简洁的根目录 `README.md`**（≤ 100 行）：安装与交叉编译命令、6 个子命令速查、接入已有项目示例（含 Git Hooks 与 Agent `PreToolUse` Hook 配置示例）。
3. **补齐全面单元测试（`*_test.go`）**：覆盖 `spec/README.md` 第五节列出的全部核心与跨平台场景（含 `t.TempDir()` 真实 Git 沙箱测试、CRLF 字节计数、Windows `\` 路径归一化、`PARTIAL_VERIFIED` vs `READY_FOR_REVIEW` 同 SHA 校验、`hook pre-commit` / `pre-push` / `agent-guard` 拦截与放行测试）。

### 验收门禁（全部真实退出码，严禁接管道吞码）

1. `go vet ./...` → **rc=0**
2. `go test -count=1 ./...` → **rc=0**
3. 跨平台交叉编译（产物放 `dev_temp/`，验证退出码后清理）：
   - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
   - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
4. **自举验收**（在提交完代码与 RECEIPT 后，针对本仓库实跑）：
   - `go run ./cmd/exdevai check` → **rc=0**
   - `go run ./cmd/exdevai verify go` → **rc=0**
   - `go run ./cmd/exdevai verify docs` → **rc=0**
   - `go run ./cmd/exdevai handoff status` → **rc=0**
   - `go run ./cmd/exdevai scope handoffs/active/core-001-mvp.md` → **rc=0**
5. 显式 `git add` 本单白名单文件及更新为 `status: READY_FOR_REVIEW` 的本工单文件并提交到 `dev/0.1.0`（确认 `git status -sb` 干净、未残留 `dev_temp/` 编译产物、严禁 `git push`）。

### 决策边界

- 若发现 `spec/README.md` 内部规格矛盾、或必须改白名单外文件（如 `go.mod` / `exdevai.toml` / `AGENTS.md`）：立即停手置 `status: BLOCKED`，在下方 `RECEIPT` 说明后等 Planner 裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`60f64ae`（`feat(core-001-mvp)`，仅含白名单 `cmd/**`、`internal/**`、`README.md` 共 33 个文件；`go.mod` 未动、无 `go.sum`）
  - 说明：SHA 无法写进它自己的提交，故拆为两步——先提交代码 `60f64ae`，在其上实跑验收，再用一个**仅含本工单文件**的提交回填本 RECEIPT。验收 commit 一律以 `60f64ae` 为准（回填提交不触碰任何代码）。
- **跨平台验收矩阵**：

| 平台 | 运行环境（由 `verify` 打印） | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| macos | `[env] os=darwin/arm64 git=60f64ae` | 60f64ae | rc=0（vet / test / 交叉编译 / check / verify go / verify docs / handoff status / scope 共 9 项全 0） | PASS |

- **交叉编译结果**（产物放 `dev_temp/`，验证退出码后已清理）：
  - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
  - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
  - 附加（非门禁）：darwin/arm64、darwin/amd64、linux/arm64、windows/arm64 四个目标同为 rc=0；`GOOS=windows` 与 `GOOS=linux` 下 `go vet ./...` 均 rc=0；`file` 确认产物为 PE32+ x86-64 与静态链接 ELF x86-64
- **自举验收与写锁自检**（在 `60f64ae` 上针对本仓库实跑，逐条以 `$?` 回显真实退出码，未经管道吞码）：
  - `go vet ./...` → **rc=0**
  - `go test -count=1 ./...` → **rc=0**（10 个包 `ok`，`gitutiltest` 无测试文件；附加 `go test -race -count=2 ./...` 全绿）
  - `go run ./cmd/exdevai check` → **rc=0**（`[OK] exdevai check 通过 (5/5)`）
  - `go run ./cmd/exdevai verify go` → **rc=0**（`go vet ./...` + `go test -count=1 ./...`，印章 `git=60f64ae`）
  - `go run ./cmd/exdevai verify docs` → **rc=0**
  - `go run ./cmd/exdevai handoff status` → **rc=0**
  - `go run ./cmd/exdevai scope handoffs/active/core-001-mvp.md` → **rc=0**（34 个变更路径 = 33 个白名单文件 + 本工单，均落在写锁内）
  - 提交前自检：`go run ./cmd/exdevai hook pre-commit` → **rc=0**（治理检查 5/5 + 暂存区 33 个路径在写锁内）
  - 置 `READY_FOR_REVIEW` 后复跑（此时第 2 项矩阵校验真正生效）：`check`、`scope` → 均 **rc=0**
  - 真实二进制探针（非门禁，仅佐证退出码诚实）：`hook agent-guard` 对"写 `AGENTS.md`"、"`go test ./... && git push`"、"`> /tmp/t.log`" 均 **rc=2** 且 stderr 为 `[BLOCKED]`；写锁内写文件与 `Read` → rc=0 静默；空 stdin → rc=2 `[ERROR]`；`hook pre-push` → rc=1；`verify nope` → rc=2 并列出可用 targets
- **待裁决 / 阻塞项**：无阻塞；未发现 spec 内部矛盾，也未改动任何白名单外文件。以下 6 处是 spec 未写明的细节，我按"宁严勿松"落地，请裁决是否写回 spec：
  1. **配置未知节/键**（如 `[guards] block_push` 拼写错误）按用法错误 exit 2 并报行号，而不是静默忽略——spec 的 TOML 子集只约束了语法。代价是前向兼容：v0.2 新增 `packs` 之类的键时，旧二进制会直接报错。
  2. **`/tmp` 守卫是 fail-closed**：除纯读命令（`cat`、`ls`、`grep`、`find`、`sed -n` 等）外，任何引用 `/tmp`、`/tmp/…`、`/private/tmp` 的命令一律拦截。因此 `cp /tmp/a .`、`git diff --no-index /tmp/a /tmp/b` 这类"只读 /tmp"也会被拦。
  3. **多工单同分支时 `scope` 只放行"被选中的工单自身"**：其他工单文件若在 `base_commit` 之后有改动会被判越界。这是 spec"放行工单文件自身"的字面结果；它意味着同一分支上的**其他**工单必须先于本单的 `base_commit` 入库（本单是唯一活跃工单，不受影响）。
  4. **glob 细则**：`**` 必须独占一段（`a/**b` 报错而非降级为 `*`）；`a/**` 不含 `a` 自身；前导 `/`、尾部 `/`、`.`/`..` 段均报错 exit 2；连续 `**` 折叠。
  5. **`AGENTS.md` 行数取 `wc -l` 语义**（末尾换行不计为空行）；本仓库根文件实测 34 行 / 2703 字节。
  6. **写锁相交是精确判定**（把两个 glob 编译成 NFA 做积构造可达性搜索），而非仅比较"静态目录前缀"：`a/*` 与 `a/b/**` 判定为不相交，`*.md` 与 `README.md` 判定为相交。已做穷举交叉验证：`{a, b, /, *, ?, **}` 上长度 ≤ 3 的全部 103 个合法模式两两组合（10609 对）× `{a, b, /}` 上长度 ≤ 7 的全部 3279 条路径，`Intersect` 与"是否存在同时命中两者的路径"逐一一致。
- **建议上游同步的规则或 Spec 变更**：
  1. spec 第二节分包结构可补一行 `internal/gitutil/gitutiltest`：仅供测试使用的真实 Git 沙箱助手（`t.TempDir()` 内 `git init`、隔离宿主 `GIT_*` 环境），不进二进制。这是我为避免 6 个测试包各抄一遍沙箱代码而加的，属白名单内、spec 列表之外。
  2. spec 的两个标题正则含负向先行 `(?![A-Za-z])`，Go 标准 `regexp` 不支持。实现等价为"标题词后不能紧跟 ASCII 字母"（`RECEIPT_EXTRA` 仍算命中，与原正则一致）。建议 spec 注明，以免后来者为"照抄正则"引入第三方库、破坏零依赖。
  3. `handoffs/TEMPLATE.md` 的矩阵表头是"运行环境"，本单是"运行环境（由 `verify` 打印）"。实现按前缀匹配两者兼容，建议模板统一成一种。
  4. spec 可补充：`EXDEVAI_TICKET` 与 `scope` 的位置参数都接受**工单 id 或路径**；`hook agent-guard` 会读取事件 JSON 的 `cwd`（Claude Code 等会带）作为相对路径基准。
  5. spec 可补充只读工具豁免与 `apply_patch` 类自由文本补丁的路径提取——`Read`、`Grep` 等带 `path` 参数但不落盘，若按"出现路径键即校验写锁"的字面实现，会把读 `AGENTS.md` 也拦掉。
  6. 步骤进程被信号终止时没有退出码，`verify` 打印 `rc=signal` 并以 1 退出（spec 只约定了非零退出码的情形）。
