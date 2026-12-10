# exdevai v0.2 设计规格：柔性 Knowledgebase + 内置局部硬约束 + 内置 Skill

> **状态：已验收落地（`core-002-knowledgebase-rules-skill`，`01ee72e`）**，现行权威规格已合并至 [`spec/README.md`](./README.md)，本文件留作 v0.2 设计原始档案。
> 核心哲学：**刚柔并济、绝不污染上下文**——
> - **刚（硬约束）**：协作底线 + 可按需勾选的内置局部静态检查（`guards.rules`），全部打进单二进制，平时占 **0 Token**，踩坑瞬间报错拦截；
> - **柔（填坑经验）**：不搞死板分类树或硬性标签匹配锁，只提供极简 `exdevai knowledgebase` 查询/提案接口，由 AI 自行检索目录并按上下文语义判断是否适用；
> - **自带说明书**：内置极简 `SKILL.md` 通过 `//go:embed` 打进二进制，新机器拷 1 个二进制跑 `exdevai skill install` 即刻全机就绪。

---

## 一、三大新增能力（零外部依赖，继续纯 Go 标准库）

### 1. 柔性个人填坑库：`exdevai knowledgebase`（严禁简拼为 `kb`）

- **存储位置**：默认 `~/.exdevai/knowledgebase/`，可通过环境变量 `EXDEVAI_KNOWLEDGEBASE_DIR` 或全局参数覆盖（测试必须通过环境变量指向 `t.TempDir()`，严禁污染宿主 `$HOME`）。
  - 正式经验卡：`~/.exdevai/knowledgebase/<id>.md`
  - 待审提案收件箱：`~/.exdevai/knowledgebase/inbox/<id>.md`
- **经验卡格式（纯文本 Markdown + 极简 YAML frontmatter，天然支持独立 Git 仓跨 macOS/Windows 同步）**：
  ```markdown
  ---
  id: macos-node-watcher-case
  title: macOS 本地 Node 文件监听踩大小写不敏感坑
  tags: [local, macos, node]
  created: 2026-12-10
  ---

  （3~8 行：现象、根因与避坑做法。tags 只是语义线索，不做死板机械过滤。）
  ```
- **5 个子命令**：
  1. `exdevai knowledgebase index [--inbox]`
     - 输出紧凑表格 `id | title | tags`（按 id 排序），供 AI 用极少 token 扫全库并自行判断相关性；为空时打印 `[INFO] 知识库为空` 并返回 `0`。
  2. `exdevai knowledgebase search <keyword...>`
     - 对所有正式卡的 `id`、`title`、`tags` 与正文做大小写不敏感匹配：每命中一个关键词计 1 分（`id`/`title`/`tags` 命中加权优先于正文），按得分降序、id 升序输出紧凑摘要行 `id | score | title | tags`；无命中时打印 `[INFO]` 并返回 `0`（不是错误）。
  3. `exdevai knowledgebase show <id...>`
     - 打印指定 1 个或多个经验卡全文（优先查正式区，加 `--inbox` 查收件箱）；任一 id 不存在时打印 `[ERROR]` 并返回 `2`。
  4. `exdevai knowledgebase add --title "<标题>" [--id "<slug>"] [--tags "a,b"] [--body "<正文>" | --body-file <path>] [--direct]`
     - 默认写入 `inbox/`（防 Worker 绕过审阅直写主库）；传 `--direct` 直接写入正式区；
     - 未传 `--id` 时从 title/时间戳生成安全 kebab-case id（仅允许 `[a-z0-9_-]`，拒绝路径穿越如 `../`）；id 已存在返回 `2`。
  5. `exdevai knowledgebase inbox <list|approve <id>|reject <id>>`
     - `list`：列出 `inbox/` 下待审提案（同 `index --inbox`）；
     - `approve <id>`：将 `inbox/<id>.md` 原子移入正式区 `<id>.md`（目标已存在报错 `2`）；
     - `reject <id>`：删除 `inbox/<id>.md`（不存在报错 `2`）。

### 2. 内置可按需勾选的局部硬约束：`guards.rules` + `exdevai rules list`

- **`exdevai.toml` 配置扩展**：在 `[guards]` 节新增可选字符串数组：
  ```toml
  [guards]
  require_dev_temp_ignore = true
  block_ai_push = true
  block_tmp_paths = true
  rules = ["no-tmp-hardcode", "py-utf8", "git-lf", "no-tracked-bin"]
  ```
  - 省略或空数组 `[]` 表示不启用任何局部硬约束（默认零打扰、零开销）；
  - 填写未知规则名时按严格配置原则返回 **`exit 2`** 并列出所有合法规则名。
- **`exdevai rules list`**：表格打印全部内置局部硬约束的 `name | description`。
- **接入 `exdevai check` 与 `exdevai hook pre-commit`**：当 `guards.rules` 非空时，`check` 增加第 6 项 `[6/6] 内置局部硬约束`（未配置 `rules` 时保持 `[5/5]` 不破坏旧输出，或明确打印 `0 条已启用`）。
- **v0.2 首批 5 条内置局部硬约束**（全部仅扫描 `git ls-files -z` 已跟踪文件，天然跳过未跟踪/忽略目录，速度毫秒级）：
  1. `git-lf`：要求仓库根存在 `.gitattributes` 且包含非注释的 `eol=lf` 声明（防 macOS ↔ Windows CRLF 风暴）。
  2. `no-tracked-bin`：检查已跟踪文件头部魔数——命中 Mach-O（`0xFEEDFACE`/`0xFEEDFACF`/`0xCEFAEDFE`/`0xCFFAEDFE`/`0xCAFEBABE`）、ELF（`\x7fELF`）或 Windows PE（`MZ` 且扩展名为 `.exe`/`.dll` 或含有效 `PE\0\0` 偏移签名）即 `[FAIL]`（防误提交编译二进制，如 `debug`/`midiimport`）。
  3. `py-utf8`：扫描已跟踪 `.py` 文件，检测 `open(` 调用（跳过整行注释、字符串字面量与二进制模式 `'rb'`/`"rb"`/`'wb'`/`"wb"`/`'ab'`/`"ab"`/`'r+b'`/`'w+b'`/`'xb'`）缺少 `encoding=` 关键字参数的行，报 `file:line`（防 Windows GBK 崩溃）。
  4. `no-tmp-hardcode`：扫描已跟踪代码与脚本文件（`.go`/`.py`/`.ts`/`.mts`/`.js`/`.mjs`/`.rs`/`.sh`，排除 `*_test.go`、`*.test.ts` 与 `tests/` 目录及行内注释标记 `exdevai:allow-tmp`），命中 `/tmp/` 或 `/private/tmp/` 即报 `file:line`。
  5. `rust-no-unwrap`：扫描已跟踪 `.rs` 文件（排除 `tests/`、`benches/`、`examples/`、`*_test.rs`，以及文件内 `#[cfg(test)]` 之后的部分，允许行内注释 `// exdevai:allow-unwrap`），命中 `.unwrap()` 即报 `file:line`。

### 3. 内置官方 Skill：`exdevai skill <print|install>`

- 在 `internal/templates/assets/skill/SKILL.md` 内置一份极简官方 Skill（**≤ 60 行**，含 YAML frontmatter `name: exdevai` 与 `description`），用 `//go:embed` 打入二进制：
  - 说明何时调用 `exdevai handoff status` / `exdevai verify` / `exdevai scope` / `exdevai check`；
  - 说明何时按需调用 `exdevai knowledgebase index` / `search` / `show` 自主查阅个人踩坑库并结合已装语言 Skill（如 `rust-best-practices`、`golang-*`）自行判断，踩到通用新坑时用 `exdevai knowledgebase add` 投递进 `inbox/`。
- **`exdevai skill print`**：将内置 `SKILL.md` 原样输出到 stdout。
- **`exdevai skill install [--dir <path>] [--force]`**：
  - 默认目标目录：`~/.agents/skills/exdevai`（写入 `SKILL.md`），可通过 `--dir` 指定自定义目录（如 `.claude/skills/exdevai` 或测试沙箱目录）；
  - 目标文件已存在且未传 `--force` 时打印 `[INFO] 已存在，跳过` 并返回 `0`（幂等安全）；传 `--force` 覆盖更新。

---

## 二、测试与验收要求

1. **零外部依赖**：继续纯 Go 标准库，`go.mod` 无 `require`、无 `go.sum`。
2. **全包单元测试**：新增 `internal/knowledgebase`、`internal/rules` 包（及 `internal/templates` 的 skill 资产与测试），全部在 `t.TempDir()` 与独立 `EXDEVAI_KNOWLEDGEBASE_DIR` 中跑通，严禁触碰宿主 `~/.exdevai` 或 `~/.agents`。
3. **跨平台验证**：`go vet ./...`、`go test -count=1 ./...`、`GOOS=windows GOARCH=amd64` 与 `GOOS=linux GOARCH=amd64` 交叉编译、以及本仓自举验收（并在 `exdevai.toml` 启用 `rules = ["git-lf", "no-tracked-bin", "no-tmp-hardcode"]` 实测 `check` 6/6 全绿！）。
