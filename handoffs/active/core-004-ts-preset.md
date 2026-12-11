---
id: core-004-ts-preset
status: READY_FOR_REVIEW
owner: worker
base_commit: 6e688d5
platforms_required:
  - any
writable_paths:
  - internal/**
  - cmd/**
  - templates/**
  - handoffs/active/core-004-ts-preset.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

为 TypeScript 仓库提供内置约束默认值：新增 7 条 `ts-*` 内置规则，并新增 `exdevai init --preset ts` 生成 ESLint 配置与 `[verify.ts]` 步骤。

### 具体要求

约束来源：用户 `museason`、`music12/typescript`、`expub-tool`、`songxml` 四个仓库 AGENTS.md 中一致的 es-toolkit 规范；用户裁决「这些是所有 TypeScript 工程都要认的」，故全部作为内置默认。

1. **内置行级规则**（注册到 `internal/rules` 的 `registry`，字面/正则逐行匹配，不做语法分析；仅扫描 git 已跟踪的 `.ts/.tsx/.mts/.cts/.js/.jsx/.mjs/.cjs`；均支持 `exdevai:allow-<规则名>` 行豁免；报错信息给出正确写法）：

| 规则名 | 禁止 | 应改为 |
|---|---|---|
| `ts-no-lodash` | import/require `lodash`、`lodash/*`、`lodash-es`、`underscore` | es-toolkit |
| `ts-no-typeof` | `typeof x ===/!==/==/!=`（类型判断）。作为类型查询的 `typeof foo`（如 `: typeof foo`、`keyof typeof`）不报 | `es-toolkit/predicate` 的 `isXxx` |
| `ts-no-not-isnil` | `!isNil(` | `isNotNil` |
| `ts-no-nullish` | `??`、`??=` | `defaultTo`（`es-toolkit/compat`） |
| `ts-no-nil-compare` | `===/!==/==/!=` 与 `undefined`/`null` 比较 | `isNil` / `isNotNil` |
| `ts-no-undefined-assign` | 赋值/初始化写 `= undefined`（类型标注里的 `\| undefined` 不报） | `void 0` |
| `ts-es-toolkit-import` | 从根 `'es-toolkit'` 导入；从 `es-toolkit/compat` 导入 predicate 已有的 `isXxx`（如 `isString`、`isNil`、`isNotNil`） | `isXxx` 从 `es-toolkit/predicate`；仅 `isArray`、`isObject`、`defaultTo`、`has` 等 predicate 没有的用 compat |

   - 注释与字符串字面量内的命中允许误报，由行豁免兜底；Worker 应尽量剔除明显的整行 `//` 注释以降低噪声，并在测试中固化行为。
   - `||` 兜底、`in` 运算符无法可靠地行级匹配，交给 ESLint（见下）。

2. **`exdevai init --preset ts`**
   - 模板放 `templates/ts/`，用 `embed` 内嵌，零外部依赖。
   - 生成 `eslint.config.js`（flat config），包含：
     - `@typescript-eslint/naming-convention`：boolean 类型的变量/参数/属性须带 `is|has|can|should` 前缀。
     - `max-params: ["error", 1]`：多于一个参数须用对象。
     - `no-restricted-imports`：禁 `lodash`、`lodash-es`、`underscore`、根 `es-toolkit`。
     - `no-restricted-syntax`：
       - `UnaryExpression[operator='typeof']`（排除类型位置）→ 用 `isXxx`；
       - `LogicalExpression[operator='??']` → 用 `defaultTo`；
       - `VariableDeclarator > LogicalExpression[operator='||']`、`AssignmentExpression > LogicalExpression[operator='||']`（`||` 做赋值兜底）→ 用 `defaultTo`；
       - `BinaryExpression[operator='in']` → 用 `has`（`es-toolkit/compat`）。
   - 在 `exdevai.toml` 的 `[guards] rules` 中启用上表全部 7 条规则，并写入 `[verify.ts]`：`eslint .` 与 `tsc --noEmit`。
   - 已存在文件不得覆盖，沿用 `init` 现有约定（`--force` 或非 0 退出码并提示）。
3. 单元测试：每条规则覆盖「命中 / 行豁免 / 正确写法不报 / 非 TS 文件不扫描」，以及 preset 生成（`t.TempDir()`）。
4. 路径匹配一律 POSIX `/` 归一化，文件读写显式 UTF-8。

### 明确不做（Non-goals）

- 不修改根 `AGENTS.md` 与 `spec/`；对 spec 的补充写在 RECEIPT「建议上游同步」，由 Planner 落地。
- 不做 Biome 支持。
- 不为 `isXX` 命名、参数个数、`||` 兜底、`in` 运算符做 Go 侧检查（交给 ESLint）。
- 不涉及打包配置（如 `external` 正则），那是具体仓库的事。
- 不引入任何第三方 Go 依赖，不执行 `npm install`。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-004-ts-preset.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾、`init` 现有约定与本单冲突，或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`c552d55`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（交叉编译 windows/amd64、linux/amd64 通过） | `c552d55` | `go vet` + `go test -count=1 ./...` rc=0；`check` rc=0 | PASS |

- **写锁自检**：`exdevai scope` → `rc=0`（11 个变更路径均在写锁内）
- **待裁决 / 阻塞项**：无。偏差说明：
  1. 模板放在 `internal/templates/assets/ts/`（`//go:embed` 只能嵌入包目录内的文件），而非工单字面的 `templates/ts/`，仍在 `internal/**` 白名单内。
  2. `[verify.ts]` 的命令写成 `npx eslint .` 与 `npx tsc --noEmit`（裸 `eslint` 通常不在 PATH）。
  3. 已存在的 `exdevai.toml` 不被改写（无 `--force` 时仅打印需手动加入的 `rules` 行与 `[verify.ts]` 块）；`--force` 会整体覆盖为预设版本。
  4. ts-* 规则用极小扫描器剔除注释与字符串内容；模板字符串 `${}` 内代码不扫描；`import` 类规则保留字符串内容，所以多行字符串里恰好写出 `from 'lodash'` 仍会误报，用行豁免。
- **建议上游同步的规则或 Spec 变更**：`spec/README.md` 的规则清单加入 7 条 `ts-*` 规则；`init` 增加 `--preset ts` 说明（生成 `eslint.config.js`、启用规则、追加 `[verify.ts]`，已有文件不覆盖）；`usageText` 已同步更新。
