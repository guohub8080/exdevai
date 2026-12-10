---
id: core-002-knowledgebase-rules-skill
status: CLOSED
owner: go-worker
base_commit: 47e8055
platforms_required:
  - macos
writable_paths:
  - cmd/**
  - internal/**
  - README.md
  - exdevai.toml
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - spec/roadmap-v0.2-evolution.md
  - handoffs/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

按 `spec/roadmap-v0.2-evolution.md` 实现 `exdevai` v0.2 三大核心能力（继续零外部依赖，纯 Go 标准库）：
1. **柔性个人填坑库 `exdevai knowledgebase`**（严禁使用 `kb` 简拼，全称 `knowledgebase`，环境变量 `EXDEVAI_KNOWLEDGEBASE_DIR`）；
2. **内置按需勾选的局部硬约束 `guards.rules` + `exdevai rules list`**（5 条内置静态检查，接入 `check` 与 `hook pre-commit`，未勾选时零开销）；
3. **二进制内置官方 Skill：`exdevai skill <print|install>`**（`//go:embed` 打入精简 `SKILL.md`）。

### 明确不做（Non-goals）

- **不引入任何外部 Go 依赖**（`go.mod` 保持零 `require`，无 `go.sum`）。
- **严禁使用 `kb` 简拼作为子命令、别名、环境变量或包名**（统一全称 `knowledgebase`）。
- **不做固定分类树 / 刚性标签子集过滤器**（`knowledgebase` 的 `tags` 仅作语义检索线索，由 AI 自行判断相关性）。
- **不修改 `AGENTS.md`、`spec/**`、`handoffs/README.md`、`handoffs/TEMPLATE.md`、`go.mod`**。
- **单元测试严禁触碰宿主 `$HOME`（`~/.exdevai` 或 `~/.agents`）**，一律隔离到 `t.TempDir()`。
- **严禁 `git push`**；严禁往 `/tmp` 写持久文件。

### 具体规格（完整细则以 `spec/roadmap-v0.2-evolution.md` 为唯一权威）

1. **`internal/knowledgebase` + `cmd/exdevai` 子命令 `knowledgebase`**：
   - 存储目录默认 `~/.exdevai/knowledgebase/`，支持环境变量 `EXDEVAI_KNOWLEDGEBASE_DIR` 覆盖（正式卡 `<dir>/<id>.md`，待审提案 `<dir>/inbox/<id>.md`）。
   - 子命令：
     - `exdevai knowledgebase index [--inbox]`
     - `exdevai knowledgebase search <keyword...>`（大小写不敏感，标题/id/tags 命中加权高于正文，按得分降序 + id 升序输出紧凑摘要）
     - `exdevai knowledgebase show [--inbox] <id...>`
     - `exdevai knowledgebase add --title "<标题>" [--id "<slug>"] [--tags "a,b"] [--body "<正文>" | --body-file <path>] [--direct]`（默认写 `inbox/`；安全校验 id 仅允许 `[a-z0-9_-]` 防路径穿越；重名 exit 2）
     - `exdevai knowledgebase inbox <list | approve <id> | reject <id>>`
2. **`internal/rules` + `internal/config` 扩展 + `exdevai rules list`**：
   - `exdevai.toml` 的 `[guards]` 节新增可选字符串数组 `rules = [...]`；出现未知规则名按严格配置报错 **exit 2** 并列出全部合法规则名。
   - 实现 5 条内置局部硬约束（均仅扫描 `git ls-files -z` 已跟踪文件）：
     - `git-lf`（根 `.gitattributes` 存在且含非注释 `eol=lf`）
     - `no-tracked-bin`（检测 Mach-O / ELF / PE 编译二进制魔数）
     - `py-utf8`（检测 `.py` 中非二进制模式的 `open(...)` 缺少 `encoding=`，跳过注释与纯字符串字面量）
     - `no-tmp-hardcode`（检测代码与脚本硬编码 `/tmp/` 或 `/private/tmp/`，排除 `*_test.go`、`*.test.ts`、`tests/` 及行内 `exdevai:allow-tmp`）
     - `rust-no-unwrap`（检测非测试 `.rs` 源码里的 `.unwrap()`，排除 `tests/`/`benches/`/`examples/`/`*_test.rs`、`#[cfg(test)]` 之后及行内 `// exdevai:allow-unwrap`）
   - 将已启用的 `guards.rules` 接入 `exdevai check`（同步生效于 `hook pre-commit`）；`rules` 为空时保持原 `[5/5]` 兼容，非空时展示 `[6/6]`。
   - 在本仓库 `exdevai.toml` 的 `[guards]` 启用 `rules = ["git-lf", "no-tracked-bin", "no-tmp-hardcode"]` 完成自举验证（注意如 `hooks/shellscan.go` 确有合法检测 `/tmp/` 的模式串，可在对应行标 `// exdevai:allow-tmp`，不要放宽规则本身）。
3. **`internal/templates` 内置 Skill + `exdevai skill <print|install>`**：
   - 新增 `internal/templates/assets/skill/SKILL.md`（≤ 60 行，含 `name: exdevai` 与 `description` frontmatter），教 AI 使用 `handoff` / `verify` / `scope` / `check` 及按需调用 `exdevai knowledgebase index|search|show|add` 并结合已装语言 Skill 自主判断。
   - 实现 `exdevai skill print` 与 `exdevai skill install [--dir <path>] [--force]`（默认安装到 `~/.agents/skills/exdevai/SKILL.md`，幂等跳过除非 `--force`）。
4. **同步更新 `README.md`**（补充 `knowledgebase`、`rules list`、`guards.rules`、`skill install` 速查，控制在 ≤ 120 行）并补齐全部新增包单元测试。

### 验收门禁（全部真实退出码，严禁接管道吞码；采用两步交卷：先提交代码，在代码提交上实跑门禁，再单独提交回填 RECEIPT）

1. `go vet ./...` → **rc=0**
2. `go test -count=1 ./...` → **rc=0**
3. 跨平台交叉编译（产物放 `dev_temp/`，验证退出码后清理）：
   - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
   - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
4. 自举验收（在代码提交上实跑）：
   - `go run ./cmd/exdevai check` → **rc=0**（6/6，含本仓启用的 3 条内置规则）
   - `go run ./cmd/exdevai rules list` → **rc=0**
   - `go run ./cmd/exdevai skill print` → **rc=0**
   - `EXDEVAI_KNOWLEDGEBASE_DIR=dev_temp/knowledgebase_smoke go run ./cmd/exdevai knowledgebase index` → **rc=0**（测完清理 `dev_temp/`）
   - `go run ./cmd/exdevai verify go` → **rc=0**
   - `go run ./cmd/exdevai scope handoffs/active/core-002-knowledgebase-rules-skill.md` → **rc=0**
5. 显式 `git add` 提交代码（提交 A）→ 实跑上述门禁 → 回填 `RECEIPT` 与 `status: READY_FOR_REVIEW` 单独提交（提交 B）→ 确认 `git status -sb` 干净、无 `dev_temp/` 残留、严禁 `git push`。

### 决策边界

- 若某条内置规则（如 `py-utf8` 或 `no-tmp-hardcode`）的边界判定存在明显歧义或误报风险，按“简单清晰、文档写明边界”落地并在 `RECEIPT` 列出供 Planner 确认；若发现 spec 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED`。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`01ee72e`（`feat(core-002-knowledgebase-rules-skill)`，仅含白名单 `cmd/**`、`internal/**`、`README.md`、`exdevai.toml` 共 31 个文件；`go.mod` 未动、无 `go.sum`，零 `require`）
  - 说明：沿用已批准的两步提交——先提交代码 `01ee72e`，在其上实跑验收，再用一个**仅含本工单文件**的提交回填本 RECEIPT。验收 commit 一律以 `01ee72e` 为准（回填提交不触碰任何代码）。
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| macos | `[env] os=darwin/arm64 git=01ee72e` | 01ee72e | rc=0（vet / test / 交叉编译 ×2 / check 6/6 / rules list / skill print / knowledgebase index / verify go / scope 共 10 项全 0） | PASS |

- **交叉编译结果**（产物放 `dev_temp/`，验证退出码后已清理）：
  - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
  - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
  - 附加（非门禁）：`windows/arm64`、`darwin/arm64`、`darwin/amd64`、`linux/arm64` 四个目标同为 rc=0；`GOOS=windows` 与 `GOOS=linux` 下 `go vet ./...` 均 rc=0（连测试一并做平台相关的编译检查）；`file` 确认产物为 `PE32+ executable (console) x86-64` 与静态链接的 `ELF 64-bit`
- **自举验收与写锁自检**（在 `01ee72e` 上针对本仓库实跑；每条命令的输出重定向到文件、以 `$?` 单独回显，未经管道吞码；门禁脚本为 `dev_temp/probes/gates.sh`，测完随 `dev_temp/` 清理）：
  - `go vet ./...` → **rc=0**
  - `go test -count=1 ./...` → **rc=0**（12 个包 `ok`，`gitutiltest` 无测试文件；全仓 143 个 `Test` 函数，本单新增 46 个；附加 `go test -race -count=1 ./...` 同样全绿）
  - `go run ./cmd/exdevai check` → **rc=0**（`[OK] exdevai check 通过 (6/6)`；第 6 项为 `已启用 3 条内置规则并全部通过: git-lf, no-tracked-bin, no-tmp-hardcode`）
  - `go run ./cmd/exdevai rules list` → **rc=0**（5 条规则表格 + `[INFO] 当前仓库已勾选 3 条`）
  - `go run ./cmd/exdevai skill print` → **rc=0**（34 行，与 `internal/templates/assets/skill/SKILL.md` 逐字节一致）
  - `EXDEVAI_KNOWLEDGEBASE_DIR=dev_temp/knowledgebase_smoke go run ./cmd/exdevai knowledgebase index` → **rc=0**（`[INFO] 知识库为空`；只读操作不创建该目录）
  - `go run ./cmd/exdevai verify go` → **rc=0**（`go vet ./...` + `go test -count=1 ./...`，印章 `git=01ee72e`）
  - `go run ./cmd/exdevai scope handoffs/active/core-002-knowledgebase-rules-skill.md` → **rc=0**（32 个变更路径 = 31 个白名单文件 + 本工单，均落在写锁内）
  - 置 `READY_FOR_REVIEW` 后复跑（此时第 2 项矩阵校验真正生效）：`check`、`scope` → 均 **rc=0**
  - 真实二进制探针（非门禁，仅佐证退出码诚实；沙箱全部在 `dev_temp/probes/` 与假 `HOME` 内，未触碰宿主 `~/.exdevai`、`~/.agents`）：`knowledgebase add` 默认写入 `inbox/` → `inbox approve` 原子入库 → `index` / `search` / `show` 全链路 rc=0；重名 id、`../evil`、大写 id、提案不存在、读提案未加 `--inbox` → 均 **rc=2**；`kb index` → **rc=2**（`未知子命令`，不存在简拼别名）；`skill install` 首装 rc=0 → 再装 `[INFO] 已存在，跳过` rc=0 → `--force` 覆盖 rc=0；既无 `HOME` 又无环境变量时 `knowledgebase add` / `skill install` → rc=2 并提示 `--dir`
- **待裁决 / 阻塞项**：无阻塞；未发现 spec 内部矛盾，也未改动任何白名单外文件。以下是 spec 未写明或有误报风险的边界，我按"简单清晰、文档写明"落地（面向使用者的部分已写进 `README.md`），请裁决是否写回 spec：

  **内置规则（`internal/rules`）**

  1. **`no-tmp-hardcode` 与 `rust-no-unwrap` 是纯字面扫描，注释与字符串同样计入**（spec 只为 `py-utf8` 写明跳过注释与字符串）。一行写着 `/tmp/` 的注释也会被报，需行内 `exdevai:allow-tmp` 豁免；换来的是零歧义、可预期。若希望注释免检，两处各加一个"整行注释跳过"即可。
  2. **`no-tmp-hardcode` 的排除项严格照 spec**：仅 `*_test.go`、`*.test.ts` 与**任意层级**的 `tests/` 目录；`*_test.py`、`test_*.py`、`*.spec.ts` 等其他测试命名**不排除**。扩展名匹配不区分大小写（`.SH` 也扫）。
  3. **`rust-no-unwrap` 只匹配字面量 `.unwrap()`**：`unwrap_or` / `expect` 不报，带空格的 `. unwrap ( )` 也不报。文件内**第一处** `#[cfg(test)]` 所在行及其后全部跳过，即使这处匹配落在注释里。
  4. **`py-utf8` 的判定边界**（spec 给了方向没给细则，是误报风险最高的一条）：
     - 只检查内建 `open(` 与其别名 `io.open(`；对象方法（`f.open`、`zipfile.open`、`Path.open`、`webbrowser.open`、`os.open`）与函数定义 `def open(` 不检查；
     - 二进制模式 = 第二个位置实参或 `mode=` 实参是含字母 `b` 的字符串字面量（覆盖 spec 列出的 `rb`/`wb`/`ab`/`r+b`/`w+b`/`xb` 及 `rb+` 等变体）；文件名恰为 `"rb"` 的 `open("rb")` 仍按文本模式报；
     - `encoding` 必须是 `open` 自身的顶层关键字实参，嵌套调用里的 `encoding=` 不算；空参数 `open()` 不报；
     - **新增了 spec 没有的行内豁免标记 `exdevai:allow-utf8`**（与另两条规则的 `allow-tmp` / `allow-unwrap` 对称）：`open(path, **kwargs)` 这类无法静态判断的写法没有它就无路可走。不认可的话删一个常量即可移除；
     - 已知局限：Python 3.12+ 在 f-string 花括号内嵌同类引号的写法会让轻量词法分析错位（可能漏报或误报），可用豁免标记兜底。
  5. **`no-tracked-bin`**：`CAFEBABE` 同时是 Java class 魔数，故已跟踪的 `.class` 文件也会被报（与规则目的一致）；PE 判定 = `MZ` 头且（扩展名 `.exe`/`.dll`，或 `e_lfanew` 偏移处 1 MiB 内存在有效 `PE\0\0`）；符号链接与子模块 gitlink 不算二进制。spec 未列的格式（`.wasm`、`.a` 归档等）不检测。
  6. **`git-lf` 取工作区文件而非已跟踪清单**：否则首次提交前 `.gitattributes` 尚未入库，启用该规则的仓库会被堵在第一个提交上。spec 的"全部仅扫描已跟踪文件"对这条规则并不适用——它检查的是一个根文件是否存在。
  7. **"仅扫描已跟踪文件"的实现口径**：清单取自 `git ls-files -z --stage`（据此排除符号链接与 gitlink），内容读工作区；已暂存未提交的文件**算已跟踪**（所以 `hook pre-commit` 能拦下本次提交新引入的违规）；工作区已删除的文件跳过；文本类规则跳过大于 16 MiB 的文件，避免生成文件拖慢 `check`。
  8. **输出与开销**：每条规则最多打印 50 处命中并附 `共 N 处命中` 汇总；规则按配置顺序执行；`rules` 为空时 `check` 输出与 v0.1 逐字节一致（没有额外打印"0 条已启用"）；`rules = []` 与省略等价；`rules` 里重复勾选同一规则按配置错误 exit 2。
  9. **本仓 6 行合法代码带 `exdevai:allow-tmp`**（均为检测器自身的模式串，或说明其行为的注释）：`internal/config/config.go:50`、`internal/hooks/shellscan.go:271`、`:305`、`:317`、`internal/rules/rules.go:40`、`internal/rules/scan.go:238`。规则本身未放宽。

  **knowledgebase**

  10. **检索权重**：spec 只说"id/title/tags 命中加权优先于正文"。实现为每个关键词命中 id/title/tags 记 **2 分**、仅命中正文记 **1 分**，同一关键词对同一张卡只计一次；`search` 只检索正式卡，不含收件箱。
  11. **id 规则比 spec 更严一点**：新建卡 `^[a-z0-9][a-z0-9_-]{0,63}$`——在"仅允许 `[a-z0-9_-]`"之上另要求以字母或数字开头（`-foo` 会被命令行当成选项）且最长 64。**查找**已有卡（`show` / `approve` / `reject`）则用宽松的安全文件名规则（非空、不以 `.` 开头、不含分隔符 / 冒号 / 控制字符），外部同步来的其他命名仍可用。
  12. **自动 id**：取标题中的 ASCII 字母数字转小写拼成 kebab-case；提取不出至少 2 个字符（如纯中文标题）时退回 `entry-<YYYYMMDD-HHMMSS>`。**自动 id 撞名时追加时间戳后缀**而不是报错；显式 `--id` 撞名才 exit 2（对应 spec 的"id 已存在返回 2"）。
  13. **重名检查覆盖两个区**：`add` 时正式区与收件箱任一已有同 id 都拒绝，否则提案要到 `approve` 才发现进不了主库。
  14. **入参约束**：标题与标签不能含控制字符，标题 ≤ 200 字符；`--tags` 只按英文逗号切分，标签内可含全角逗号 `，`；标签是自由文本，不做任何子集过滤。
  15. **收件箱为空时**打印 `[INFO] 收件箱为空`（spec 只规定了 `index` 的 `知识库为空`）；`index` / `search` 等只读操作不创建目录。

  **CLI / Skill / 其他**

  16. **"或全局参数覆盖"落地为各子命令的 `--dir <path>`**（`--root` 仍专指仓库根）：优先级 `--dir` > `EXDEVAI_KNOWLEDGEBASE_DIR` > `~/.exdevai/knowledgebase`；相对路径的环境变量基于当前目录解析（本单的冒烟门禁即用相对路径）。
  17. **三个新命令不依赖 Git 仓库**，在任意目录可运行。`rules list` 位于仓库内且配置可读时附一行 `[INFO] 当前仓库已勾选 N 条: …`；配置有错时不阻断清单（仍 rc=0，提示去看 `check`）。
  18. **错误分级**：入参缺失 / 格式非法（缺 `--title`、id 非法等）→ exit 2 并附用法提示；重名、不存在等状态错误 → exit 2 但不附整段用法；既无 `HOME` 又无环境变量 → exit 2 并提示两条出路，不会落到当前目录。
  19. **`Version` 由 `0.1.0` 升为 `0.2.0`**（工单未明示；`exdevai --version` 现报 `0.2.0`，不认可可一行改回）。
  20. **`init` 模板里 `rules` 以注释形式出现**：新项目默认零打扰，需手工取消注释才启用，不替用户做勾选决定。
- **建议上游同步的规则或 Spec 变更**：
  1. `spec/README.md` 的分包结构与"`check` 的 5 项检查"可同步 v0.2：新增 `internal/knowledgebase`、`internal/rules`，勾选 `guards.rules` 后为 6 项，配置契约的 `[guards]` 补 `rules`。目前 v0.2 细则只在 roadmap 里，v0.1 规格与实现已不一致。
  2. roadmap 建议写明"仅扫描已跟踪文件"的准确口径：清单取自 `git ls-files -z --stage`（排除符号链接与 gitlink）、内容读工作区、已暂存未提交的文件算已跟踪。
  3. roadmap 的 `py-utf8` 没有行内豁免标记，而另两条规则有。建议把 `exdevai:allow-utf8` 写进规格（见待裁决第 4 条），三条规则的豁免方式就齐了。
  4. roadmap 建议写明 search 的具体权重（2 / 1）、自动 id 的时间戳兜底与撞名策略、id 须以字母或数字开头且 ≤ 64——这些都是实现不得不定、而规格留白的点。
  5. roadmap 的"可通过环境变量或全局参数覆盖"建议明确为 `--dir <path>` 子命令选项，避免与全局 `--root` 混淆。
  6. 建议把"严禁 `kb` 简拼"的机械守卫写进规格：`cmd/exdevai/v02_test.go` 的 `TestKnowledgebaseNeverAbbreviated` 会扫描全部非测试源码、内置资产与 `README.md`，出现 `kb` 简拼标识符即测试失败（已做反向探针验证：种入 `kbDir` 即失败，清理后恢复通过）。
  7. `handoff` 包私有的 `yamlScalar` 已上提为 `frontmatter.Scalar` / `FlowScalar`（供 handoff 与 knowledgebase 共用，并补了"形似数字 / 布尔的取值加引号"）。spec 对 frontmatter 包的描述可加一句"标量安全写出"。
  8. 一条与本单实现无关的观察：本仓库当前没有 `.githooks/`，也未配置 `core.hooksPath`，所以 `hook pre-commit` 不会在 `git commit` 时自动触发——本单的提交只经过显式调用与门禁脚本把关。是否激活由你决定。
  9. 一条 v0.1 既有边界的观察（本单未改）：`check` 的矩阵校验只核对"必验平台齐全、结论为 PASS、各平台 commit 彼此一致"，不核对 SHA 是否等于实际交付提交——只有一个必验平台时，任意非空 SHA 都能通过（实测把矩阵 commit 改成 `901b23c` 仍是 6/6；而把结论改成 `PENDING` 会正确地 rc=1）。若希望机械防伪，可增加一条"矩阵 commit 须等于本 RECEIPT 的交付提交"的校验。
