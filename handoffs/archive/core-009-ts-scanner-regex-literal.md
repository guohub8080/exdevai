---
id: core-009-ts-scanner-regex-literal
status: CLOSED
owner: go-worker
base_commit: e4bf29b
platforms_required:
  - macos
writable_paths:
  - internal/rules/**
  - cmd/exdevai/**
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - handoffs/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

修复 `songxml-engine` 真实接入时暴露的 `internal/rules/tsrules.go` `stripTS` 词法缺陷——识别 JS/TS 正则字面量，防止正则内包含反引号 / 引号 / `/*` 时破坏后续行扫描导致漏报或误报；同时将 `Version` 升至 `0.3.0`（为本轮 `dev/0.3.0` 发版收口）。

### 明确不做（Non-goals）

- **不引入任何外部 Go 依赖**，不引入完整 JS/TS AST 解析器（保持轻量词法扫描器，零外部依赖）。
- **不改现有 7 条 `ts-*` 规则的对外语义与报错格式**。
- **不修改 `AGENTS.md`、`spec/**`、`exdevai.toml`、`README.md`、`go.mod`**。
- **严禁 `git push`**；严禁往 `/tmp` 写持久文件。

### 具体规格

1. **修复 `internal/rules/tsrules.go` 的 `stripTS` 支持 JS/TS 正则字面量**：
   - **真实复现案例**（来自 `songxml-engine/tests/engine/docs-examples.test.ts:100-109`）：
     ```ts
     const m = /^```(.*)$/.exec(lines[i])
     // ...
     open = undefined
     ```
     此前 `stripTS` 不认正则字面量，将正则内的第 3 个反引号误判为打开模板字符串，吞掉了后面整段代码导致第 109 行 `= undefined` 漏报。
   - **要求实现的轻量正则字面量词法判定**：
     - 跟踪前一个有效非空白/非注释 token：在前导表达式位（行首/文件首、`=`、`(`、`[`、`{`、`,`、`;`、`:`、`?`、`!`、`&`、`|`、`^`、`~`、`+`、`-`、`*`、`%`、`<`、`>`、`=>`，以及 `return`/`throw`/`case`/`in`/`instanceof`/`typeof`/`void`/`delete`/`new`/`of`/`yield`/`await`/`else`/`do` 等关键字之后）遇到单个 `/`（非 `//` 与 `/*`）判定为**正则字面量起点**；在标识符、数字、字符串/模板字符串、`)`、`]`、`++`/`--` 之后判定为**除法运算符**。
     - 在正则字面量内部：正确处理 `\.` 转义与 `[...]` 字符类（字符类内的 `/` 不结束正则），直到未转义的闭合 `/`（及可选 flags `[a-zA-Z]*`）；遇换行符按容错中止正则状态（防未闭合 `/` 跨行污染）。
     - 视图语义：正则字面量在 `noComment` 中原样保留；在 `code` 视图中将其内容抹为空格（保留起止 `/` 或整段抹空格，确保其中的 `'`、`"`、`` ` ``、`/*`、`??`、`typeof`、`= undefined` 既不破坏状态机也不触发误报）。
   - **补齐详尽单元测试（`internal/rules/tsrules_test.go` 或 `rules_test.go`）**：
     - 回归用例 1：真实复现 `const m = /^```(.*)$/.exec(lines[i])` 之后紧跟 `open = undefined` / `!isNil(x)` / `a ?? b` 必须全部被检出；
     - 回归用例 2：正则含单/双引号 `/['"]/`、含 `/*` 如 `/\/\*[\s\S]*?\*\//`、含字符类内斜杠 `/[a/b]/` 与转义斜杠 `/a\/b/` 均不破坏后续扫描，且正则内部字面量不误报；
     - 回归用例 3：普通除法（如 `const ratio = a / b / c`、`const x = arr[0] / 2`、`const y = fn() / 2`）以及除法后出现字符串/正则（如 `const s = a / b + "x"`）不被误判为正则导致漏报后续违规；
     - 回归用例 4：`return /foo`bar/`、`case /"/:` 等关键字后正则正确识别。
2. **版本号升至 `0.3.0`**：
   - 将 `cmd/exdevai/main.go` 中 `Version` 从 `0.2.1` 升至 `0.3.0`，同步更新对应单测（如有断言版本号的用例）。

### 验收门禁（两步交卷：先提交代码，实跑全部门禁，再单独提交回填 RECEIPT）

1. `go vet ./...` → **rc=0**
2. `go test -count=1 ./...` → **rc=0**
3. 跨平台交叉编译（产物放 `dev_temp/`，验证后清理）：
   - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
   - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
4. 自举验收：
   - `go run ./cmd/exdevai check` → **rc=0**（6/6）
   - `go run ./cmd/exdevai verify go` → **rc=0**
   - `go run ./cmd/exdevai scope handoffs/active/core-009-ts-scanner-regex-literal.md` → **rc=0**
5. 两步提交到 `dev/0.3.0`：先提交代码（提交 A）→ 实跑上述门禁 → 单独提交回填 `RECEIPT` 与 `status: READY_FOR_REVIEW`（提交 B）→ 清理 `dev_temp/`，确认 `git status -sb` 干净、严禁 `git push`。

### 决策边界

- 若遇到 TS 类型语法里极罕见的 `/` 歧义（如复杂泛型后接除号），按“不影响常见业务代码与 `songxml-engine` 真实 TS 文件”的简单清晰边界处理并在 `RECEIPT` 注明即可，不要为了 0.01% 语法边角引入重型解析器。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`c57855b`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| macos | `darwin/arm64`（macOS 27.0.1，Go 1.27.3） | `c57855b` | `go vet` + `go test -count=1 ./...` rc=0；`verify go` rc=0；`check` 6/6 rc=0 | PASS |

- **交叉编译结果**：
  - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → `rc=0`
  - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → `rc=0`
- **自举验收与写锁自检**：
  - `go run ./cmd/exdevai check` → `rc=0`（6/6）
  - `go run ./cmd/exdevai verify go` → `rc=0`（`[env] os=darwin/arm64 git=c57855b`）
  - `go run ./cmd/exdevai scope handoffs/active/core-009-ts-scanner-regex-literal.md` → `rc=0`（5 个变更路径均落在写锁内）
  - `go run ./cmd/exdevai version` → `exdevai 0.3.0 darwin/arm64`
- **待裁决 / 阻塞项**：无。实现边界说明：`stripTS` 保持零依赖轻量词法扫描，仅在同行存在未转义闭合 `/`（支持 `[...]` 字符类与 `\.` 转义）时才消费正则字面量，遇换行容错中止；对极罕见的跨行 `/` 续行且同行含两个除号或复杂泛型后接除号等非典型写法不引入 AST 级消歧。
- **建议上游同步的规则或 Spec 变更**：无。
