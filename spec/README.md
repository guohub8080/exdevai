# exdevai 设计大纲（v0.2 规格蓝图）

> 本文档是给人看、给规划 AI 审阅的**唯一设计大纲**。不记录实时跑分或施工流水账；架构演进记录归 `docs/decisions/`。

---

## 一、定位与核心价值

多 AI 工程协作中，单靠 Markdown 写的规则属于“软约束”，且每个项目手工复制一份几百行的 Python/Bash 检查脚本难以维护。`exdevai` 将整套正交协作协议封装成**一个零外部依赖、跨平台（macOS / Linux / Windows）的 Go 静态二进制 CLI**：

- **引擎与配置分离**：各项目不再复制治理脚本，只需放一份 ~20 行 `exdevai.toml`。
- **软约束硬化**：通过 `check`、`scope`、`verify` 与 `hook`（Git `pre-commit` / `pre-push` + Agent `PreToolUse`），将“宪法上限、写锁白名单、禁 `git push`、禁 `/tmp`、跨系统验收一致性”变成退出码级物理拦截。
- **自举（Dogfooding）**：`exdevai` 仓库本身即使用 `exdevai.toml` 与 `handoffs/` 协议开发和自检。

---

## 二、目录结构（模块划分）

```text
cmd/exdevai/main.go        # 薄入口：参数解析与子命令分派，映射退出码 0 / 1 / 2
internal/
├── config/                # exdevai.toml 零依赖子集解析器 + 默认值模型
├── frontmatter/           # 工单 / 经验卡 YAML frontmatter 解析、状态改写与标量安全写出（Scalar/FlowScalar）
├── glob/                  # POSIX 风格 glob（* 不跨 /，** 独占一段）+ NFA 积构造精确写锁相交判定
├── gitutil/               # 纯 os/exec 封装 git -C <root>（-z / --no-renames / -uall，返回 POSIX /）
│   └── gitutiltest/       # 仅测试用：t.TempDir() 真实 Git 沙箱助手（不进最终二进制）
├── governance/            # 全部治理检查（check）与写锁越界检查（scope）
├── verify/                # 跨平台门禁执行器（打印 [env] 印章、透传输出与真实退出码）
├── handoff/               # 工单状态机命令（status / new / close）
├── hooks/                 # 硬拦截实现（pre-commit / pre-push / agent-guard PreToolUse）
├── knowledgebase/         # 柔性个人填坑库（index / search / show / add / inbox；严禁简拼）
├── rules/                 # 内置按需勾选的局部硬约束（git-lf / no-tracked-bin / py-utf8 / no-tmp-hardcode / rust-no-unwrap / ts-*）
└── templates/             # //go:embed 内置脚手架模板与官方 SKILL.md
```

---

## 三、配置文件契约：`exdevai.toml`

放在仓库根目录下；若不存在则使用内置默认值（使 `exdevai check` 在未配 `exdevai.toml` 的仓库也能开箱运行）。

### 1. 默认值与完整字段
```toml
[project]
# conventions = ["ts-pkg", "verdaccio-local"]   # 可选：项目显式声明采纳的软规范标签（check / rules list 展示）

[agents]
check_size = true          # 可选：设为 false 关闭 AGENTS.md 行数与字节上限检查
root_max_lines = 180       # 根 AGENTS.md 行数上限
root_max_bytes = 16384     # 根 AGENTS.md LF 规范化字节上限
sub_max_lines = 100        # 子目录 AGENTS.md 行数上限
sub_max_bytes = 8192       # 子目录 AGENTS.md LF 规范化字节上限
skip_dirs = ["node_modules", "dev_temp", "target", "dist", "dist-playground", ".git", "__pycache__", ".venv", "vendor"]

[guards]
require_dev_temp_ignore = true   # 校验 .gitignore 含 dev_temp/ 且 git 未跟踪 dev_temp 任何文件
block_ai_push = true             # hook pre-push / agent-guard 拦截 git push
block_tmp_paths = true           # hook agent-guard 拦截持久 /tmp/ 与 /private/tmp/ 写入
rules = []                       # 可选勾选内置局部硬约束（未知或重复规则名 exit 2）
rules_exclude = []               # 可选 POSIX glob 数组：文件扫描类内置规则跳过匹配路径（如 ["dist/**", "spec/semantics/probes/**"]）；非法 glob 报错 exit 2

# [rules.<rule-name>]            # 可选：为单条内置规则指定独立作用目录或参数
# include = ["packages/**"]      # 仅扫描命中这些 glob 的路径（省略 = 全仓）
# exclude = ["packages/*/template/**"]
# url = "http://127.0.0.1:4873"  # 仅 ts-pkg-verdaccio-probe 支持，自定义本地 Verdaccio 地址

[verify.<target>]                # 可定义任意多个目标，如 [verify.docs]、[verify.go]、[verify.rust]、[verify.gpu]
# 以下六项资源与环境配置全部可选，不写零开销、不绑死：
# lock = "rust-build"            # 跨进程内核互斥锁（~/.exdevai/locks/<name>.lock，崩溃自动释放）
# lock_timeout = "5m"            # 等锁超时（仅在配置 lock 时有效；超时退出码 124）
# low_priority = true            # 低优先级调度（Unix PRIO_PGRP +10 / Windows BELOW_NORMAL），防桌面与 GPU 卡死
# timeout = "10m"                # 单步默认超时（超时杀整棵子进程树并返回 exit 124）
# prepend_path = ["./scripts/bin"] # 可选前置加入 PATH 的目录列表（按顺序前置；机器私有路径建议写进未入库的 dev_temp/exdevai.local.toml）
# env = { CARGO_BUILD_JOBS = "4", RUST_TEST_THREADS = "2" }
steps = [
  { cmd = "go vet ./...", dir = "", inputs = ["go.mod", "go.sum", "**/*.go"] }, # inputs 可选：非空 POSIX glob 数组，开启跨 worktree SHA-256 指纹跳过缓存
  { cmd = "go test ./...", full_cmd = "go test -count=1 ./...", dir = "", os = ["macos", "linux"], inputs = ["go.mod", "go.sum", "**/*.go", "**/testdata/**"] },
  # { cmd = "npx vitest run", changed_cmd = "npx vitest run --changed {{base_commit}} --passWithNoTests", inputs = ["package.json", "tsconfig*.json", "**/*.ts"] },
]
```

### 2. 零依赖 TOML 子集约束（`internal/config`）
无需引入第三方库，明确支持以下干净子集（遇到非法语法返回明确错误并 exit 2）：
- 注释（`#` 整行与引号外行内注释）、空行；
- 节头 `[section]` 与两段节头 `[verify.<target>]`；
- 标量键值：整数（`180`）、布尔（`true`/`false`）、字符串（双引号/单引号）；
- 字符串数组：`key = ["a", "b"]`（支持跨多行，允许尾逗号）；
- 内联表与内联表数组：`env = { KEY = "VAL" }` 与 `steps = [ { cmd = "...", changed_cmd = "...", full_cmd = "...", inputs = ["..."], dir = "...", os = "macos", timeout = "5m" }, ... ]`（支持跨多行，允许尾逗号，`changed_cmd`/`full_cmd`/`inputs`/`dir`/`os`/`timeout` 可省略；`os` 支持单字符串或非空字符串数组；`inputs` 须为非空合法 POSIX glob 字符串数组；`cmd` 与 `full_cmd` 禁止含 `{{base_commit}}` 占位符，仅 `changed_cmd` 允许使用）；
- 重复键、未知节/未知键、或未闭合引号/括号均按配置错误明确报错（exit 2，宁严勿松，防止拼写错误静默放过）。

---

## 四、CLI 子命令与退出码契约

### 通用规则
- **仓库根定位**：沿当前目录向上查找最近含 `.git`（目录或文件，兼容 git worktree！）的目录作为仓库根；支持全局参数 `--root <dir>` 显式指定（方便单元测试与外部调用）。
- **退出码**：
  - `0`：全部通过 / 允许放行；
  - `1`：检查不通过 / 越界写入 / 门禁步骤失败 / Git Hook 拦截；
  - `2`：用法错误 / 配置解析错误 / 文件缺失 / 无效 Git 引用 / **`hook agent-guard` 拦截**（对齐 Claude Code / Antigravity `PreToolUse` 规范：exit 2 拦截工具并将 stderr 反馈给模型）。
- **输出前缀**：单行清晰前缀 `[OK]` / `[INFO]` / `[FAIL]` / `[ERROR]` / `[BLOCKED]`。

### 1. `exdevai init [--hooks] [--activate-hooks] [--skill] [--agents] [--spec] [--all] [--preset go|rust|py|ts|ts-pkg[,...]] [--force]`
- 在仓库根幂等初始化：`exdevai.toml`、`handoffs/README.md`、`handoffs/TEMPLATE.md`、`handoffs/active/.gitkeep`、`handoffs/archive/.gitkeep`、`.gitattributes`（`* text=auto eol=lf`，`.bat/.cmd/.ps1` 用 `crlf`）。
- 若文件已存在且未传 `--force`：**跳过并打印 `[INFO] 已存在，跳过: <path>`，绝不静默覆盖已有文件**。
- 检查 `.gitignore`：若尚无 `dev_temp/` 行则追加一行 `dev_temp/`。
- 传入 `--hooks` 时：生成 `.githooks/pre-commit` 与 `.githooks/pre-push`（带可执行位 `0755`，内容调用 `exdevai hook pre-commit` / `exdevai hook pre-push`），并提示执行 `git config core.hooksPath .githooks`（传入 `--activate-hooks` 时直接写入本仓 git config）。
- 传入 `--skill` 时：将内置官方 `SKILL.md` 幂等写入目标仓库的 `.agents/skills/exdevai/SKILL.md`，让克隆该仓库的陌生机器 / AI 打开即可发现并学会使用 `exdevai`。
- 传入 `--agents` 时：在仓库根幂等生成极简通用 `AGENTS.md` 骨架（≤45 行，含 `exdevai check / scope / verify / handoff / knowledgebase` 入口），供新项目冷启动（同时受本仓 `check` 子目录上限约束）。
- 传入 `--spec` 时：在仓库根幂等生成极简通用 `spec/README.md` 骨架（≤30 行，阐明其与 `AGENTS.md` / `docs/` / `handoffs/` 的职责边界，供新项目对齐工单默认 `readonly_specs`；已有文件未传 `--force` 不覆盖）。
- 传入 `--all` 时：等价于同时开启 `--hooks --skill --agents --spec`（不自动修改 git config，需激活钩子时显式加 `--activate-hooks`）。
- 传入 `--preset <go|rust|py|ts|ts-pkg[,...]>` 时：支持逗号自由组合多语言原子预设（如 `--preset rust,ts`、`--preset go,py`）；其中 `ts` 面向 Web / WebView / 前端应用，`ts-pkg` 仅面向发布的 TypeScript npm 包（在 `ts` 基础上追加 `ts-pkg-verdaccio` 与 `[verify.pack]`，不可与 `ts` 同时指定）；新建 `exdevai.toml` 自动启用通用底座规则（`git-lf`、`no-tracked-bin`、`no-tmp-hardcode`）+ 所选语言规则，仅生成 `[verify.docs]` 与所选语言各自的 `[verify.<lang>]`（各语言门禁默认声明 `inputs` 跨 worktree 指纹缓存，Go 默认走原生 `GOCACHE` 包级缓存 `go test ./...` + `full_cmd = "go test -count=1 ./..."`，TS 附开箱可取消注释的 Vitest `--changed {{base_commit}}` 增量单测模板，Rust 附 `cargo nextest` 提示；含 `ts` 或 `ts-pkg` 时额外生成 `eslint.config.js`）；若 `exdevai.toml` 或 `eslint.config.js` 已存在且未传 `--force`，保持不覆盖并提示需手动补充的配置；未知、重复、重叠或含空项的预设报错 `exit 2` 且不写入文件。

### 1.5 `exdevai sync [--hooks] [--activate-hooks] [--skill] [--template] [--all]`
- 专为老仓库升级 `exdevai` 后的脚手架刷新设计：只同步托管文件（`.githooks/*`、`.agents/skills/exdevai/SKILL.md`、`handoffs/TEMPLATE.md`、`handoffs/README.md`），**绝不改动** `exdevai.toml`、`AGENTS.md`、`spec/`、`.gitignore` 与活跃工单；内容与权限均已是最新时跳过。
- 省略全部目标标志时，仅自动刷新仓库内已存在的托管文件；传 `--all` 等价于 `--hooks --skill --template`（激活钩子仍需显式 `--activate-hooks`）。
- 同步保护：`exdevai init --force` 若搭配选择性标志（`--hooks`/`--skill`/`--agents`/`--spec`）且未指定 `--preset`，保留已有 `exdevai.toml` 不覆盖并提示改用 `exdevai sync`。

### 2. `exdevai check [--no-strict-size] [--all-hits]`
依次执行 **5 项基础检查**（当 `guards.rules` 非空时追加第 **6 项**内置局部硬约束；任一项失败汇总输出全部 `[FAIL]` 后返回 `exit 1`）：
1. **工单格式与状态检查**：
   - 检查 `handoffs/TEMPLATE.md`（存在时）与 `handoffs/active/*.md`（跳过 `.` 开头文件）；
   - frontmatter 必填键：`id`、`status`、`owner`、`base_commit`、`writable_paths`（`platforms_required` 可选，缺省视为 `["any"]`）；
   - `status` 枚举：`DRAFT | OPEN | IN_PROGRESS | BLOCKED | PARTIAL_VERIFIED | READY_FOR_REVIEW | CLOSED`；`handoffs/active/` 下禁止 `CLOSED`；
   - 正文必须含 `## 1. ORDER` 与 `## 2. RECEIPT`（标题词后不能紧跟 ASCII 字母；Go 标准 `regexp` 无负向先行，用等价边界匹配，不引入第三方库）。
2. **交付验收与跨平台矩阵一致性检查**：
   - 对全部非模板的 `status == READY_FOR_REVIEW` 活跃工单生效（包含 `platforms_required: ["any"]`）：
   - 检查 `## 1. ORDER` 不得残留未勾选的 Markdown 任务清单 `- [ ]`（忽略围栏代码块）；
   - 检查 `## 2. RECEIPT` 不得残留模板占位符（`rc=?`、`<sha>`、`<os>/<arch>`、`PENDING`），若填写了「交付提交」须为合法且真实存在于当前 Git 仓库的 commit SHA；
   - 解析 `## 2. RECEIPT` 验收矩阵（`| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |`）：明确必验平台须逐行存在、`any` 平台至少有一行且全部行均须 `PASS`、验收 commit 非空、彼此一致且真实存在于当前 Git 仓库；否则 `[FAIL]`。
3. **活跃工单写锁不相交检查**：
   - 扫描 `handoffs/active/*.md` 中 `status ∈ {OPEN, IN_PROGRESS, PARTIAL_VERIFIED}` 的工单；
   - 将两份 `writable_paths` 的 glob 编译为 NFA 做积构造可达性精确判定（`**` 必须独占一段，`a/**` 不含 `a` 自身，前导/尾部 `/` 与 `.`/`..` 段报错 exit 2）；存在共同可达路径时输出 `[FAIL]` 列出冲突工单与规则对。
4. **`AGENTS.md` 尺寸硬上限检查**：
   - 行数 = `wc -l` 语义（末尾换行不计为空行）；字节数 = **LF 规范化后的 UTF-8 字节数**（先将 `\r\n` 替换为 `\n` 再算 `len([]byte)`）；
   - 检查根 `AGENTS.md`（若存在）与深度 ≤ 3 的子目录 `AGENTS.md`（跳过 `skip_dirs` 与 `.` 开头目录）；默认超限即 `[FAIL]`（传 `--no-strict-size` 仅打 `[INFO]`）。
5. **`dev_temp/` 守卫**（当 `guards.require_dev_temp_ignore == true`）：
   - 检查根 `.gitignore` 包含 `dev_temp` 或 `dev_temp/` 有效规则（忽略注释行）；
   - 执行 `git ls-files dev_temp` 必须为空，否则 `[FAIL]` 列出被误跟踪路径。
6. **内置局部硬约束**（仅在 `guards.rules` 非空时执行，同步生效于 `hook pre-commit`）：
   - 清单取自 `git ls-files -z --stage`（排除符号链接与 gitlink，已暂存未提交算已跟踪，文本类跳过 >16 MiB）；命中 `guards.rules_exclude` 任一 glob 的路径不参与文件扫描类规则（`git-lf` 直接检查根 `.gitattributes` 工作区文件，不受 `rules_exclude` 影响）。
   - 默认每条规则最多打印 50 处命中并附 `共 N 处命中` 汇总；传入 `--all-hits` 时输出全部命中不截断（便于存量摸底与清扫）。
   - 24 条内置规则（每条均可独立勾选，并支持通过 `[rules.<name>]` 为单条规则配置 `include` / `exclude` 或探测 `url`）：
     - 通用 / 语言基础（7 条）：`git-lf`、`no-tracked-bin`、`py-utf8`（行内 `exdevai:allow-utf8`）、`no-tmp-hardcode`（纯字面含注释，行内 `exdevai:allow-tmp`）、`rust-no-unwrap`（纯字面，`#[cfg(test)]` 之后跳过，行内 `exdevai:allow-unwrap`）、`no-unfinished-stub`（禁未实现占位：Rust `todo!()`/`unimplemented!()`、Go `panic("TODO/not implemented")`、Python `raise NotImplementedError`、TS/JS `throw new Error("TODO/not implemented")`；跳过注释、字符串、测试文件与 Rust `#[cfg(test)]` 之后，行内 `exdevai:allow-stub` 豁免）、`rust-sccache-probe`（Rust 多 worktree 编译缓存强制推荐探针，`--preset rust` 默认启用：校验本机已安装 `sccache` 且 Cargo 经环境变量或 `.cargo/config(.toml)` / `$CARGO_HOME` / `~/.cargo` 启用 `rustc-wrapper = "sccache"`，`CI=true`/`GITHUB_ACTIONS=true` 自动跳过）。
     - TypeScript / JavaScript 代码约束（7 条，扫描 `.ts/.tsx/.mts/.cts/.js/.jsx/.mjs/.cjs`，行级扫描前剔除注释与字符串内容，行内 `exdevai:allow-<规则名>` 豁免）：`ts-no-lodash`（禁 lodash / lodash-es / underscore）、`ts-no-typeof`（禁 `typeof x ===` 类型判断）、`ts-no-not-isnil`（禁 `!isNil(`，改用 `isNotNil`）、`ts-no-nullish`（禁 `??` / `??=`，改用 `defaultTo`）、`ts-no-nil-compare`（禁与 `undefined` / `null` 比较）、`ts-no-undefined-assign`（禁 `= undefined`，改写 `void 0`）、`ts-es-toolkit-import`（禁根 `'es-toolkit'` 导入及经 `es-toolkit/compat` 导入 `es-toolkit/predicate` 已有谓词）。
     - TypeScript 包发包规范与可选本地 Verdaccio 探测（5 条，**仅用于 TypeScript npm 包开发，WebView / Web 应用不启用**）：
       - 3 条原子静态规则可按需单选：`ts-pkg-no-publish-registry`（禁非 private `package.json` 写死 `publishConfig.registry`）、`ts-pkg-no-npmrc-registry`（禁仓库 `.npmrc` 提交凭据或写死私有/本地源）、`ts-pkg-no-link`（禁 `package.json` / `pnpm-workspace.yaml` / `pnpm-lock.yaml` 提交跨仓 `link:` 依赖）；
       - 1 条组合静态规则：`ts-pkg-verdaccio`（一键等价以上 3 条，`--preset ts-pkg` 默认启用）；
       - 1 条实时探测规则：`ts-pkg-verdaccio-probe`（按项目自选；本机实测 `GET <url>/-/ping` 与 `~/.npmrc` 路由/认证，默认 `http://127.0.0.1:4873`，`CI=true`/`GITHUB_ACTIONS=true` 自动跳过）。
     - 禁手拼宿主文件路径规则族（5 条，仅检查宿主文件系统 I/O 调用点的路径实参，跳过注释与非路径参数，行内 `exdevai:allow-path` 豁免，全部支持 `[rules.<name>]` `include`/`exclude`）：
       - 4 条语言原子规则（各语言 `--preset` 新建模板时自动勾选）：`go-path-stdlib`（`.go` `os.*` / `filepath.{Walk,WalkDir}`，改用 `filepath.Join` / `path.Join`）、`py-path-stdlib`（`.py` `open` / `os.*`，改用 `pathlib.Path` / `os.path.join`）、`rust-path-stdlib`（`.rs` `fs::*` / `File::{open,create}`，改用 `Path::new(...).join(...)` / `PathBuf`）、`ts-path-stdlib`（`.ts/.tsx/.js/.mjs/.cjs` 等 `fs.*` / `fsPromises.*`，改用 `path.join` / `path.resolve`）；
       - 1 条聚合规则：`no-manual-path-concat`（一键等价以上 4 条原子规则）。

### 3. `exdevai scope [ticket-id-or-path] [--commits sha1,sha2]`
- 目标工单解析优先级：`1. 显式位置参数（仅 scope）` > `2. EXDEVAI_TICKET 环境变量` > `3. 当前 git-dir/exdevai_ticket 绑定文件（校验对应活跃工单存在且处于 IN_PROGRESS / PARTIAL_VERIFIED）` > `4. 仓库内唯一一张 IN_PROGRESS 工单`。均无命中时打印 `[INFO]` 并返回 `0`；多于 1 张且未通过前三级指定时返回 `2`。
- 读取工单 `base_commit` 与 `writable_paths`（全部按 POSIX `/` 编译 glob）：
  - 未传 `--commits`：改动集合 = `git diff --name-only -z --no-renames <base_commit>..HEAD` ∪ `git status --porcelain=v1 -z -uall`（重命名/复制记录两侧路径均纳入）；
  - 传入 `--commits`：逐个验证 commit 存在后用 `git diff-tree --no-commit-id --name-only -r -m --root -z <sha>` 汇总 ∪ `git status --porcelain=v1 -z -uall`。
- 仅放行被选中的工单文件自身（统一 POSIX 相对路径比对）；默认 `base_commit..HEAD` 模式下，来自历史提交的其他工单文件（`handoffs/active/*.md`、`handoffs/archive/*.md`）自动忽略并打 `[INFO]` 提示，避免 Planner 同批次签发或归档工单造成基线误报（工作区改动与显式 `--commits` 仍严格拦检非本单文件），其余任何路径不匹配 `writable_paths` 则打印全部越界路径并返回 `1`。

### 4. `exdevai verify <target> [--full] [--dir <subdir>] [-- <cmd> [args...]]`
- 从 `exdevai.toml` 读取 `[verify.<target>]`（含可选字段 `lock`、`lock_timeout`、`low_priority`、`timeout`、`prepend_path`、`env`；`lock_timeout` 未配 `lock` 按配置错误 `exit 2`）与 `steps`（单步可选 `changed_cmd`、`full_cmd`、`inputs`、`dir`、`os`、`timeout`），并在仓库内存在 `dev_temp/exdevai.local.toml`（已被 `.gitignore` 忽略、不入库）时自动叠加本机 `[verify]` / `[verify.<target>]` 环境覆盖（禁止在本地覆盖文件里修改 `[guards]` / `[agents]` 等治理节）；未定义该 target 时列出可用 targets 并返回 `2`。
- **全量开关与基线注入**：
  - 传入 `--full` 或环境变量 `EXDEVAI_VERIFY_FULL=1`（或 `true`）时进入全量模式：跳过读取步骤输入指纹缓存、忽略 `changed_cmd`、优先选用单步 `full_cmd`（未配则用 `cmd`）、向子进程注入 `EXDEVAI_VERIFY_FULL=1`，且配置了 `inputs` 的步骤在全量执行通过（`rc=0`）后刷新跨 worktree 共享缓存基线。
  - 自动解析当前活跃工单的 `base_commit`（优先级：`[verify.<target>].env.EXDEVAI_BASE_COMMIT` > 宿主 `EXDEVAI_BASE_COMMIT` > `EXDEVAI_TICKET` > 当前 `<git-dir>/exdevai_ticket` 绑定的活跃工单 > 仓库唯一 `IN_PROGRESS` 工单；均须通过 `IsValidSHA` 且在当前仓库 `CommitExists`，无命中或多单歧义时静默降级为空而不报错）：命中时自动向步骤子进程注入 `EXDEVAI_BASE_COMMIT=<sha>`，并在非 `--full` 且单步配置了 `changed_cmd` 时将 `{{base_commit}}` 替换为该 SHA 执行增量命令（无活跃基线时自动回退执行 `cmd`，保证主干与 CI 无需维护两套 target）。
- **跨 worktree 增量步骤指纹缓存（`inputs`）**：
  - 缓存文件默认存于 `git rev-parse --git-common-dir` 下的 `<common-git-dir>/exdevai/verify-cache.json`（可通过 `EXDEVAI_VERIFY_CACHE_DIR` 覆盖目录）：位于 `.git/` 内不污染工作区或 `scope`，且主仓与全部 `git worktree` 天然共享同一份已绿账本。
  - 候选文件集每次 `verify` 调用仅通过 `git ls-files -z --cached --others --exclude-standard` 采集一次（覆盖已跟踪文件与未被 `.gitignore` 忽略的新增未跟踪文件，自动排除 `target/`、`node_modules/` 等忽略产物）；对配置了 `inputs` 的步骤按 POSIX glob 过滤候选文件，联合平台 `GOOS/GOARCH`、`step.Dir`、target `env`/`prepend_path`、`inputs` 模式串以及全部命中文件的状态与内容 SHA-256（普通文件流式哈希、符号链接目标文本、已跟踪但在工作区被删文件记缺失标记）计算确定性指纹。
  - **非对称完备性**：全量命令（`cmd` / `full_cmd`）通过后写入全量键 `fullKey`；增量命令（`changed_cmd`）通过后写入绑定该 `base_commit` 的增量键 `incKey`。非 `--full` 执行时，`cmd` 仅认 `fullKey`；`changed_cmd` 同时认 `fullKey` 或同基线的 `incKey`（主干全量跑绿后新拉出的 worktree 首跑即可 0ms 命中 `CACHED`，而增量通过绝不冒充主干全量通过）。任何非 0 退出码、超时或中断均不写入缓存；缓存文件读写通过内核文件锁 + 同目录临时文件原子改名并发保护、按最近更新时间自动裁剪上限（512 条），损坏或不可读时静默降级为未命中。
- 传入 `-- <cmd> [args...]` 时：复用该 target 的全部资源保护，在 `--dir`（缺省为仓库根；未传 `--` 时使用 `--dir` 报 `exit 2`）直接以参数数组执行单条临时命令（不经 shell 二次拆词；全局 `--root` 与 `-h`/`--help` 在 `--` 处停止扫描，避免误吞子命令选项）。
- 首行固定打印跨平台环境印章：`[env] os=<runtime.GOOS>/<runtime.GOARCH> git=<short-sha>`；若启用了任一资源保护项，次行打印 `[INFO] 资源保护: ...`（`env` 仅打印键名不回显值）。
- 若配置了 `lock`：通过内核级文件锁（Unix `flock` / Windows `LockFileEx`，路径 `EXDEVAI_LOCKS_DIR` 或 `~/.exdevai/locks/<name>.lock`，进程崩溃由 OS 自动释放）跨会话排他排队，被占用时打印持锁者信息并可中断轮询等待；触发 `lock_timeout` 返回 **`124`**，被中断信号打断返回 **`1`**。
- 依次执行每条 `step`（或 `--` 后的单条命令）：
  - 若配置了 `os` 且当前 `runtime.GOOS` 不命中（`macos` 归一化为 `darwin`）：打印 `==> [序号. cmd] SKIPPED (os=..., current=...)`，跳过目录校验与命令执行（不视为失败，保持步骤序号）；
  - 若未开启 `--full`、配置了 `inputs` 且指纹命中共享缓存：打印 `==> [序号. effective_cmd] CACHED (<耗时>)`，跳过命令执行（保持步骤序号）；
  - 否则打印 `==> [序号. effective_cmd]`；
  - 在 `dir`（空为仓库根）中执行命令（steps 模式 macOS/Linux 用 `sh -c`，Windows 用 `cmd /C` 或优先解析常规参数；按需注入 `env` / `EXDEVAI_BASE_COMMIT` / `EXDEVAI_VERIFY_FULL`、Unix 统一建独立进程组并按 `PRIO_PGRP` 降权、Windows 优先绑定 `KILL_ON_JOB_CLOSE` Job Object；统一直接继承 `os.Stdout` / `os.Stderr` 不缓冲）；
  - 若触发 `timeout`（单步优先于 target 默认）：强杀整棵子进程树（Unix 进程组 `SIGKILL` / Windows Job Object + `taskkill /T /F`）并回收后再释放锁，向 stderr 打印 `==> [序号] rc=timeout FAILED (Ns, limit=...)` 并以 **`124`** 退出；
  - 捕获 `SIGINT`/`SIGTERM`：立即强杀整棵子进程树并完成 `Wait` 回收后再释放资源锁（杜绝锁释放而孤儿编译仍在后台跑），向 stderr 打印 `==> [序号] rc=signal FAILED (Ns)` 并以 **`1`** 退出；
  - 记录耗时；若退出码非 0，立即向 stderr 打印 `==> [序号] rc=<真实码> FAILED (Ns)` 并以**相同退出码**退出（进程被信号终止时打印 `rc=signal` 并以 `1` 退出），不跑后续步骤；若退出码为 0 且配置了 `inputs`，将对应指纹写入共享缓存。
- 诚实边界：`verify` 无法在驱动层硬切 GPU 算力百分比或控制内存 OOM，也无法接管绕过 `verify` 的裸命令或 IDE 后台语言服务器（如 `rust-analyzer`），这类宿主配置由 `SKILL.md` 指引 AI 结合 `knowledgebase` 提示用户按需设置。

### 5. `exdevai handoff <status|next|new|claim|doctor|abort|close|sync-base>`
- `exdevai handoff status [--stale <dur>] [--json]`：展示 `handoffs/active/*.md` 的实时状态（自动叠加关联 worktree 的最新工单状态、领先提交数、脏状态与 `STALE` 告警；无 worktree/告警时保持原 5/6 列紧凑表格）；`--json` 输出含 `tickets`、`orphan_worktrees`、`orphan_branches` 的机读 JSON。
- `exdevai handoff next [--json]`：基于 `depends_on` 与 NFA 写锁相交判定，计算当前可无冲突并行派发的最大 `OPEN` 就绪工单集（自动避开已在 worktree 中认领/进行中的工单及其写锁），同时列出等待依赖、写锁冲突与可解锁 `DRAFT` 清单。
- `exdevai handoff new <id> [--owner <name>] [--platforms any|macos,windows] [--write <glob,...>] [--depends <id1,id2>]`：基于内置模板在 `handoffs/active/<id>.md` 生成新工单（自动填入当前 `HEAD` 短 SHA 为 `base_commit`，`status: OPEN`，可选写入 `depends_on`）；若已存在返回 `2`。
- `exdevai handoff claim <id-or-path> [--owner <name>] [--worktree [<dir>]] [--branch <name>] [--commit]`：校验工单处于 `OPEN`（`DRAFT` 报错提示先置 `OPEN`）且 `depends_on` 已就绪；带 `--worktree` 时默认在 `dev_temp/worktrees/<id>` 建分支 `work/<id>`（可自定义目录与 `--branch`）；将目标工作树私有 `git-dir/exdevai_ticket` 绑定为该工单 `id`，原地更新 frontmatter（`status: IN_PROGRESS`、可选 `owner`、`base_commit` 刷新为认领前 `HEAD` 短 SHA，严禁触碰 `## 1. ORDER` 正文）；带 `--commit` 时仅暂存该工单并生成规范认领提交。
- `exdevai handoff doctor [--stale <dur>] [--json]`：全仓体检跑路/僵死（`STALE`，默认 `2h`）、脏交付（`DIRTY_READY`）、假交卷（`UNCHECKED_ORDER`/`RECEIPT_INCOMPLETE`/`INVALID_COMMIT`/`EMPTY_DELIVERY`）、新增 diff 含未实现占位（`STUB_IN_DIFF`，仅扫新增行不报存量旧债，支持 `exdevai:allow-stub`）、孤儿/残缺 worktree（`ORPHAN_WORKTREE`/`PRUNABLE_WORKTREE`）、孤儿 `work/*` 分支（`ORPHAN_BRANCH`）与失效绑定（`ORPHAN_BINDING`）；全部健康返回 `0`，检出任一异常返回 `1`，用法或环境错误返回 `2`。
- `exdevai handoff abort (<id-or-path> | --orphans) [--delete-branch] [--force] [--dry-run]`：安全止损回收——单单模式将停滞/异常工单退回 `OPEN`、`owner: unassigned`、刷新 `base_commit` 为主干 `HEAD`（绝不触碰正文）、移除关联 worktree 与绑定并可选删分支；`--orphans` 模式批量清理孤儿/残缺 worktree、失效绑定与（配合 `--delete-branch`）孤儿 `work/*` 分支；默认保护脏 worktree 与未合入分支（命中安全护栏返回 `1`，仅在显式 `--force` 时强制销毁；`--dry-run` 仅预演不落盘）。
- `exdevai handoff close <id-or-path> [--refresh-dependents] [--unlock-dependents]`：校验工单存在于 `handoffs/active/`，将 frontmatter 的 `status` 改为 `CLOSED`，移动到 `handoffs/archive/<basename>`（保留全部 ORDER 与 RECEIPT 正文）；若当前 `git-dir/exdevai_ticket` 指向该已结工单则顺带清理绑定文件；传入 `--unlock-dependents` 时将所有前置依赖已归档且写锁不与当前活跃工单冲突的下游 `DRAFT` 工单自动翻为 `OPEN` 并刷新 `base_commit`；传入 `--refresh-dependents` 时同步刷新其余依赖本单的 `OPEN`/`DRAFT` 下游 `base_commit`。
- `exdevai handoff sync-base [<id-or-path> | --all]`：将指定活跃工单（或 `--all` 时全部 `OPEN`/`DRAFT` 活跃工单）的 `base_commit` 原地刷新为当前 `HEAD` 短 SHA，其余字节逐字节保留。

### 6. `exdevai hook <pre-commit|pre-push|agent-guard>`
- `hook pre-commit`：
  1. 运行 `exdevai check`（不通过直接 `exit 1`）；
  2. 按优先级（`EXDEVAI_TICKET` > `git-dir/exdevai_ticket` 绑定 > 唯一 `IN_PROGRESS` 活跃工单）解析目标工单；若命中，仅校验**已暂存文件**（`git diff --cached --name-only -z --no-renames`）是否全部落在 `writable_paths`（+ 工单自身）内，越界则打印 `[BLOCKED]` 并 `exit 1`！（注：`check` 第 3 项对 `OPEN`/`IN_PROGRESS`/`PARTIAL_VERIFIED` 均做写锁不相交检查以防发单撞车，而 `pre-commit` 仅在工单进入 `IN_PROGRESS` 后锁暂存区，允许 Planner 在仅有 `OPEN` 单时做非施工提交。）
- `hook pre-push`：
  - 当 `guards.block_ai_push == true` 且环境变量 `EXDEVAI_ALLOW_PUSH != "1"` 时，向 stderr 打印 `[BLOCKED] 禁止 AI 执行 git push（人类推送请设置 EXDEVAI_ALLOW_PUSH=1 或加 --no-verify）` 并 `exit 1`；否则 `exit 0`。
- `hook agent-guard`（面向 AI Agent `PreToolUse`）：
  - 从 stdin 读取 JSON（宽容解析，兼容多种 Agent 字段形态；若事件 JSON 自带 `cwd`，以其作为相对路径基准）：
    - 提取 `tool_name`（或 `tool`）与 `tool_input`（或 `input` / `arguments`）；
    - **只读工具豁免**：`Read` / `ReadFile` / `Grep` / `Glob` / `LS` / `NotebookRead` 等只读工具不落盘，不触发写锁与 `/tmp` 拦截；
    - **写文件类工具**（递归提取常见路径键：`file_path`、`filepath`、`path`、`Path`、`target_file`、`TargetFile`、`notebook_path`、`destination`，以及 `apply_patch` 类自由文本补丁中的目标路径）：
      - 若 `guards.block_tmp_paths` 开启，路径归一化（展开 `/tmp` ↔ `/private/tmp` 与 `$TMPDIR` 系统临时目录，排除当前仓库 `dev_temp/` 内合法路径）后命中系统临时目录 → stderr 打印 `[BLOCKED]`（提示改写仓库内 `dev_temp/`）并 **`exit 2`**；
      - 当存在活跃写锁（`EXDEVAI_TICKET` > `git-dir/exdevai_ticket` 绑定 > 唯一 `IN_PROGRESS` 工单）时，将目标路径转为相对仓库根的 POSIX 路径（仓库内路径若不在 `writable_paths` 且不是工单自身 → stderr 打印 `[BLOCKED] 路径越过工单写锁: <path>` 并 **`exit 2`**）；
    - **命令执行类工具**（识别常见命令键：`command`、`CommandLine`、`cmd`）：
      - 若 `guards.block_ai_push` 开启且命中 `git push`（忽略引号内字面量与注释，递归解析 `sh -c`/`eval`）且 `EXDEVAI_ALLOW_PUSH != "1"` → stderr `[BLOCKED]` + **`exit 2`**；
      - 若 `guards.block_tmp_paths` 开启，采用 fail-closed：除 `cat`/`ls`/`grep`/`find` 等纯读命令外，任何引用 `/tmp` 或 `/private/tmp` 的命令一律拦截 → stderr `[BLOCKED]` + **`exit 2`**；
  - 合法或非拦截工具直接 `exit 0`；stdin 为空或非 JSON 时报错 `exit 2`（防静默放过坏配置）。

### 7. `exdevai knowledgebase <index|search|show|add|inbox|publish|pull>`（严禁简拼）
- 可在 Git 仓库外运行；采用**本机个人库 > `pull` 远端共享缓存 > 二进制内置兜底快照（`//go:embed`：`internal/knowledgebase/builtin/*.md`）**三层模型，解耦高频纯文本经验卡同步与低频二进制编译。
- 目录优先级：本机个人目录 `--dir <path>` > `EXDEVAI_KNOWLEDGEBASE_DIR` > `~/.exdevai/knowledgebase`（正式卡在根目录，待审提案在 `inbox/`）；远端共享缓存目录 `--shared-dir <path>` > `EXDEVAI_SHARED_CACHE_DIR` > `~/.exdevai/shared-knowledgebase`；`tags` 仅作语义检索线索，不做机械过滤。
- 正式区读取（`index` / `search` / `show`，不含 `--inbox`）：当共享缓存目录含 `.pull.json` 同步标记时，以共享缓存完整接管共享层（使远端增、改、删即时生效，不复活已删内置卡），否则回退到二进制内置快照作离线兜底；再叠加本机个人目录（同 `id` 本机覆盖共享层）；传入 `--local-only` 时仅读取本机个人目录；`inbox` 视图与 `inbox list|approve|reject` 严格隔离为仅读本机 `inbox/`。
- `index [--inbox] [--local-only] [--shared-dir <path>]` 输出 `id | title | tags`；`search <keyword...> [--local-only] [--shared-dir <path>]` 仅搜正式卡（元数据命中记 2 分、正文记 1 分，得分降序 + id 升序）；`show [--inbox] [--local-only] [--shared-dir <path>] <id...>` 打印全文；`add` 默认入本机 `inbox/`（新建 id 满足 `^[a-z0-9][a-z0-9_-]{0,63}$`，省略时由标题生成且避开本机双区与当前生效共享层重名，显式 `--id` 仅查本机重名以允许本机覆盖共享卡）。
- `publish [--inbox] [--repo <owner/name>] [--branch <name>] [--pr] [--dry-run] [--dir <path>] <id>`：无需本地克隆 `exdevai` 仓库，先执行本地结构校验与防泄密安检（禁止简拼、密钥/token、本机绝对用户路径；命中阻断返回 `exit 1`），通过后通过 Go 标准库直调 GitHub REST API（凭据优先 `GITHUB_TOKEN` > `GH_TOKEN` > `gh auth token`，目标仓优先 `--repo` > `EXDEVAI_SHARED_REPO` > `guohub8080/exdevai`）将经验卡幂等发布到 `internal/knowledgebase/builtin/<id>.md`（默认直推基分支，`--pr` 走分支 `knowledgebase/<id>` 提 PR，`--dry-run` 仅安检不联网）。
- `pull [--repo <owner/name>] [--branch <name>] [--shared-dir <path>]`：无需重编二进制或整仓 `git clone`，通过 GitHub REST API 获取远端 `internal/knowledgebase/builtin/*.md` 的 Git blob SHA 清单（公开仓支持免登录访问，携带旧凭据 401 时自动降级匿名重试），与本地共享缓存（及首次同步时的内置快照）按 blob SHA 增量比对——仅下载新增或变更的 `.md` blob、同步清理远端已移除的旧卡并原子写入 `.pull.json`。
- 回归测试 `TestKnowledgebaseNeverAbbreviated` 机械守卫全仓非测试源码、内置资产（含内置共享卡）与 README 不出现简拼标识符。

### 8. `exdevai rules list`
- 可在任意目录运行；打印全部内置局部硬约束 `name | description`，位于可读配置的仓库内时附当前已勾选条数。

### 9. `exdevai skill <print|install>` 与 GitHub 标准 Skill 分发
- 可在任意目录运行；内置 ≤60 行 `SKILL.md`（`//go:embed`）；`print` 原样输出，`install [--dir <path>] [--force]` 默认幂等安装至 `~/.agents/skills/exdevai/SKILL.md`。
- 仓库标准对外路径 `skills/exdevai/SKILL.md`（供 `npx skills add -g guohub8080/exdevai` 全局安装或去掉 `-g` 项目级安装，免交互加 `-y`）必须与 `internal/templates/assets/skill/SKILL.md` 保持逐字节一致，由单元测试机械守卫。

### 10. `exdevai upgrade [--check] [--force] [--repo <owner/name>] [--proxy <url|direct|env>] [--no-proxy]` 与 6 小时冷却自动升级
- 可在任意目录运行；基于 GitHub Releases 预编译包（`exdevai_<ver>_<os>_<arch>.tar.gz|.zip`）与 `checksums.txt`（SHA-256 强制校验）实现纯标准库自检与安全自升级。
- **网络超时与独立代理控制**：不设易误杀国内慢速直连的整包 `Client.Timeout`，改为分阶段超时（`DialTimeout=15s`、`TLSHandshakeTimeout=15s`、`ResponseHeaderTimeout=30s` + 流式下载空闲读超时 `BodyIdleTimeout=45s`）；支持独立代理优先级 `--no-proxy` / `--proxy` > `EXDEVAI_PROXY` > 系统 `HTTPS_PROXY`/`HTTP_PROXY`/`NO_PROXY`（支持 `http://`、`https://`、`socks5://`、`socks5h://`、`direct`/`none`/`off`/`0`、`env`/`auto`；冲突或非法协议返回 `exit 2`）。
- 跨平台原子替换：Unix 在同目录写临时文件后原子 `Rename`（新 inode 防 macOS Apple Silicon 覆盖写触发签名 `SIGKILL`）；Windows 先将运行中 `.exe` 改名为 `.old` 再落新文件（下次启动自动清理残留 `.old`）；升级成功后联动刷新已安装的全局 `SKILL.md` 并执行 `knowledgebase pull`。
- 冷却自动升级：执行 `init` / `check` / `scope` / `verify` / `handoff` / `knowledgebase` / `rules` / `skill install` 时，按 `~/.exdevai/version-check.json` 每 6 小时最多静默检查 1 次（遵循 `EXDEVAI_PROXY`；发起即刷新时间戳，断网/超时一律静默放行；`hook`、`upgrade`、`version`、`skill print`、CI 环境、`EXDEVAI_NO_AUTO_UPGRADE=1` 与 `go-build` 临时二进制一律豁免）；自动升级后向 `stderr` 打印单行提示并以 `EXDEVAI_NO_AUTO_UPGRADE=1` 无缝转调新二进制执行原参数、透传真实退出码。

---

## 五、质量与测试红线

1. **全包单元测试**：所有 `internal/*` 与 `cmd/exdevai` 必须各有完备 `*_test.go`，所有涉及 Git / 知识库 / Skill 安装的测试一律隔离在 `t.TempDir()` 与假 `HOME` 中执行（零污染主仓库与宿主目录）；POSIX 权限位断言与依赖 POSIX shell 语法的步骤测试在 Windows 上显式跳过。
2. **跨平台必测用例**：Windows 风格 `\` 路径归一化、CRLF 文件字节计数不误报、`*` 不跨 `/` 与 `**/` 零段匹配、多工单写锁重叠判定、`PARTIAL_VERIFIED` vs `READY_FOR_REVIEW` 不同 SHA 拦截、`hook pre-commit` 暂存区越界拦截、`hook agent-guard` JSON 输入拦截与放行。
3. **CI 与自动预编译发版**：GitHub Actions（`.github/workflows/ci.yml`）在 `ubuntu-latest` / `macos-latest` / `windows-latest` 三端跑 `go vet`、`go test -count=1 ./...` 与 `exdevai check`；`.github/workflows/release.yml` 在 `main` 版本号升版（或推 `v*` tag）且门禁通过后自动交叉编译 6 平台预编译包（`darwin`/`linux`/`windows` × `amd64`/`arm64`）与 `checksums.txt` 发布 GitHub Release。
