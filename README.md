# exdevai

跨平台多 AI 工程协作与治理 CLI（单静态 Go 二进制，零外部依赖）：把软性的文字协作规则编译成**退出码级的机械硬约束**——`AGENTS.md` 尺寸上限、工单写锁白名单、禁 `git push`、禁 `/tmp` 持久写入、跨平台验收一致性、按需勾选的内置静态规则；并自带**个人填坑库**与**官方 Skill**。

## 30 秒上手

```sh
# 1. 装二进制：直接从 GitHub Releases 下载三端预编译包（无需装 Go），或用 Go 离线秒编
# Releases: https://github.com/guohub8080/exdevai/releases
go install github.com/guohub8080/exdevai/cmd/exdevai@latest
# 装好后日常命令每 6 小时自动静默检查并从 Releases 无感自升级，也可随时手动 exdevai upgrade

# 2. 装 Skill：让 AI 助手认识 exdevai（二选一）
exdevai skill install                  # 全局：~/.agents/skills/exdevai/SKILL.md
npx skills add -g guohub8080/exdevai  # 也可以用外部安装器全局安装（去掉 -g 只装进当前项目；免交互加 -y）

# 3. 任意项目接入：脚手架 + 项目级 Skill + AGENTS.md / spec/README.md 骨架 + Git Hooks
cd your-repo && exdevai init --all --activate-hooks
# 提交脚手架：全新仓库必须先有首个提交，handoff new 才能取到 HEAD 作为工单的 base_commit
git add exdevai.toml handoffs .gitattributes .gitignore .agents AGENTS.md spec .githooks && git commit -m "chore: 接入 exdevai"
exdevai handoff new core-001-login --owner go-worker --write "src/**,cmd/**"
```

`init` 生成 `exdevai.toml`（未写的键使用内置默认值）、`handoffs/`（工单协议与模板）、`.gitattributes`、`.githooks/`、项目级 Skill 与 `AGENTS.md` / `spec/README.md` 骨架，并在 `.gitignore` 追加 `dev_temp/`；已存在的文件一律跳过，绝不覆盖。老仓库的工作区若有其他未提交改动，提交脚手架时只 `git add` 上面列出的路径。其他平台自行交叉编译：`GOOS=windows GOARCH=amd64 go build -o exdevai.exe ./cmd/exdevai`（`linux/amd64`、`darwin/arm64` 同理）。CI 在 ubuntu / macos / windows 三端运行 `go vet`、`go test` 与 `exdevai check`（[.github/workflows/ci.yml](.github/workflows/ci.yml)）；开源协议 [MIT](LICENSE)。

## AI 如何自动发现并学会 exdevai（三层，层层兜底）

| 层 | 载体 | 何时起作用 |
|---|---|---|
| **本机全局 Skill** | `~/.agents/skills/exdevai/SKILL.md`（`exdevai skill install`） | 在任何项目里打开 AI 助手，它都知道何时调用 `handoff` / `scope` / `check` / `verify` 与 `knowledgebase` |
| **随仓分发** | `.agents/skills/exdevai/SKILL.md` + 根 `AGENTS.md`（`exdevai init --all` 写入，随 Git 提交） | 仓库被克隆到陌生机器：AI 打开即可读到项目宪法与 Skill，不依赖本机是否装过 |
| **硬兜底** | `.githooks/pre-commit` / `pre-push` 与 Agent `PreToolUse` | AI 没读说明也无妨：越界写入与 `git push` 被物理拦截 |

内置 `SKILL.md`（≤ 60 行）由 `exdevai skill print` 原样输出；它与仓库对外的 `skills/exdevai/SKILL.md` 由单元测试保证逐字节一致。

## Git Hooks

`init --hooks` 生成 `.githooks/pre-commit`（治理检查 + 暂存区写锁校验）与 `.githooks/pre-push`（拦断 AI 误推）；`--activate-hooks` 等价于 `git config core.hooksPath .githooks`。老项目接入时建议先跑一次 `exdevai check` 再激活：已有的 `AGENTS.md` 若超出 `exdevai.toml` 中 `[agents]` 的上限，激活后每次提交都会被拦下（瘦身宪法或调大上限后再提交）。人类推送：`EXDEVAI_ALLOW_PUSH=1 git push`。

## Agent PreToolUse Hook

以 Claude Code 的 `.claude/settings.json` 为例（其他 Agent 同理，命令均为 `exdevai hook agent-guard`）：

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Write|Edit|MultiEdit|NotebookEdit|Bash|apply_patch|write_to_file|replace_file_content",
        "hooks": [{ "type": "command", "command": "exdevai hook agent-guard", "timeout": 10 }]
      }
    ]
  }
}
```

钩子从 stdin 读取工具调用 JSON（兼容 `tool_name` / `tool`、`tool_input` / `input` / `arguments` 等字段形态），放行时静默退出 `0`，拦截时向 stderr 打印 `[BLOCKED]` 并退出 `2`：

- **写文件类**（递归提取 `file_path`、`filepath`、`path`、`Path`、`target_file`、`TargetFile`、`notebook_path`、`destination` 及 `apply_patch` 补丁目标路径）：
  - 当 `guards.block_tmp_paths` 开启时，路径归一化（展开 `/tmp` ↔ `/private/tmp` 与 `$TMPDIR` 软链前缀，排除仓库内 `dev_temp/`）后命中系统临时目录立即拦截（`exit 2`）；
  - 当存在活跃写锁（优先级：`EXDEVAI_TICKET` > 当前 `git-dir/exdevai_ticket` 绑定 > 唯一 `IN_PROGRESS` 工单）时，仓库内的目标路径必须落在其 `writable_paths` 内；只读工具（`Read*`、`Grep`、`Glob`、`LS`、`NotebookRead` 等）不校验。
- **命令执行类**（`command`、`CommandLine`、`cmd`）：`git push` 一律拦截（忽略引号内字面量与注释，`sh -c` / `eval` 递归判断）；除纯读命令（`cat`、`ls`、`grep`、`find` 等）外，任何引用 `/tmp` 或 `/private/tmp` 的命令均拦截——临时文件请放仓库内已忽略的 `dev_temp/`。

## 子命令速查

| 命令 | 作用 |
|---|---|
| `exdevai init [--hooks] [--activate-hooks] [--skill] [--agents] [--spec] [--all] [--preset go\|rust\|py\|ts\|ts-pkg[,...]] [--force]` | 幂等初始化治理脚手架与 Git Hooks；`--skill` 随仓写入项目级 Skill，`--agents` 生成 `AGENTS.md` 骨架，`--spec` 生成 `spec/README.md` 骨架，`--all` = `--hooks --skill --agents --spec`（激活钩子仍需 `--activate-hooks`），`--preset` 支持 `go/rust/py/ts/ts-pkg` 逗号组合（`ts` 面向 Web/WebView 应用，如 `rust,ts`；`ts-pkg` 仅面向 TypeScript npm 包仓并追加 `ts-pkg-verdaccio` 与 `[verify.pack]`；含 `ts`/`ts-pkg` 时追加 `eslint.config.js`） |
| `exdevai sync [--hooks] [--activate-hooks] [--skill] [--template] [--all]` | 升级 `exdevai` 后安全刷新仓库内托管脚手架（`.githooks/*`、项目级 Skill、`handoffs` 模板），**绝不改动** `exdevai.toml` / `AGENTS.md` / `spec/`；省略目标标志时自动刷新已存在的托管文件 |
| `exdevai check [--no-strict-size] [--all-hits]` | 5 项机械检查：工单格式与状态、`READY_FOR_REVIEW` 交付验收矩阵（含 `any` 平台、ORDER 未勾选任务项与真实 Git commit 校验）、活跃工单写锁不相交、`AGENTS.md` 行数与 LF 字节上限、`dev_temp/` 守卫；勾选 `guards.rules` 后追加第 6 项内置局部硬约束（`--all-hits` 输出全部命中不截断） |
| `exdevai scope [ticket] [--commits sha1,sha2]` | 校验改动集合（`base_commit..HEAD` ∪ 工作区，或指定提交）是否全部落在工单写锁内；目标工单解析优先级：显式参数 > `EXDEVAI_TICKET` > 当前 `git-dir/exdevai_ticket` 绑定 > 唯一 `IN_PROGRESS` 工单（默认模式下自动忽略来自历史提交的其他工单文件，避免批次发单基线误报） |
| `exdevai verify <target> [--full] [--dir <subdir>] [-- <cmd> [args...]]` | 执行 `exdevai.toml` 中 `[verify.<target>]` 的步骤（自动叠加未入库的 `dev_temp/exdevai.local.toml` 本机 `prepend_path`/`env` 等覆盖；或 `--` 后单条临时命令借用该目标的资源保护）：首行打印 `[env]` 印章，支持 `dir` / `os` 过滤、跨 worktree 步骤输入指纹缓存（`inputs` 写入 `<git-common-dir>/exdevai/verify-cache.json`，非对称 `fullKey`/`incKey` 完备性）、活跃工单 `base_commit` 增量命令切换（`changed_cmd` + `{{base_commit}}`，自动注入 `EXDEVAI_BASE_COMMIT`）、`--full`（或 `EXDEVAI_VERIFY_FULL=1` 跳过缓存、优先执行 `full_cmd` 并刷新缓存）与可选资源保护（`lock`、`lock_timeout`、`low_priority`、`timeout`、`prepend_path`、`env`），中断/超时先回收子进程树再释放锁，原样透传输出与真实退出码（超时返回 `124`） |
| `exdevai handoff status [--stale <dur>] [--json] \| next [--json] \| new <id> [...] \| claim <id-or-path> [...] \| doctor [--stale <dur>] [--json] \| abort (<id> \| --orphans) [--delete-branch] [--force] [--dry-run] \| close <id> [--refresh-dependents] [--unlock-dependents] \| sync-base [<id> \| --all]` | 工单状态机与并行协调：`status` 实时查看依赖就绪度/关联 worktree/僵死告警（支持 `--json`）；`next` 计算当前可无冲突并行派发的最大就绪集；`new`/`claim` 签发与 worktree 绑定；`doctor` 体检僵死跑路（`STALE`）、假交卷、新增 diff 未实现占位（`STUB_IN_DIFF`）与孤儿 worktree/分支（异常返回 `1`）；`abort` 安全止损回收（脏工作区或未合入分支默认拦截 `exit 1`，加 `--force` 强清）；`close` 归档解绑并支持 `--unlock-dependents` 自动解锁依赖已清零且写锁无冲突的下游 `DRAFT` 工单 |
| `exdevai hook pre-commit \| pre-push \| agent-guard` | 硬拦截钩子，供 Git Hooks 与 Agent `PreToolUse` 调用 |
| `exdevai rules list` | 表格打印全部内置局部硬约束（`name \| description`） |
| `exdevai knowledgebase index \| search \| show \| add \| inbox \| publish \| pull` | 柔性填坑库（本机个人卡 > `pull` 共享缓存 > 二进制离线快照）：支持目录、检索、阅读、投递、审阅、`publish` 安检上传与 `pull` 纯文本增量同步（无需重编二进制，可在任意目录运行） |
| `exdevai skill print \| install [--dir <path>] [--force]` | 内置官方 Skill：原样输出 / 安装到 `~/.agents/skills/exdevai` |
| `exdevai upgrade [--check] [--force] [--repo <owner/name>] [--proxy <url\|direct\|env>] [--no-proxy]` | 从 GitHub Releases 检查并自动下载升级预编译二进制（强校验 `checksums.txt` SHA-256；连接/响应头超时 + 流式空闲超时不误杀国内慢速直连；支持 `--proxy` / `--no-proxy` 与 `EXDEVAI_PROXY` 独立代理控制，联动刷新全局 Skill 与 `knowledgebase pull`；日常治理命令内置 6 小时冷却自动升级，`hook` 与 CI 豁免） |

## 内置局部硬约束（按需勾选）

在 `exdevai.toml` 的 `[guards]` 写 `rules = [...]` 即启用，接入 `check`（进而接入 `hook pre-commit`）成为第 6 项；不写或 `[]` 时零开销，`check` 保持 5 项。规则只扫描 `git ls-files` 已跟踪的普通文件，只做字面扫描、不做语义分析，默认每条规则最多打印 50 处（传 `exdevai check --all-hits` 打印全部命中）；可选 `rules_exclude = [...]` 用 POSIX glob 排除已跟踪构建产物或历史探针路径（对 `git-lf` 不生效，同步生效于 `hook pre-commit`）；填未知规则名或非法 glob 按严格配置报错（`exit 2`）。

```toml
[project]
conventions = ["ts-pkg", "verdaccio-local"]   # 可选：项目显式声明采纳的规范标签

[agents]
check_size = true                              # 可选：设为 false 关闭 AGENTS.md 尺寸上限检查

[guards]
rules = ["git-lf", "no-tracked-bin", "no-tmp-hardcode", "ts-pkg-verdaccio"]
# rules_exclude = ["dist/**", "dist-playground/**", "spec/semantics/probes/**"]

# 按单条规则自定义目录作用域或探测地址（可选）
# [rules.ts-pkg-verdaccio]
# include = ["packages/**"]
# exclude = ["packages/*/template/**"]
#
# [rules.ts-pkg-verdaccio-probe]
# url = "http://127.0.0.1:4873"
```

| 规则 | 拦截内容 | 排除 / 行内豁免 |
|---|---|---|
| `git-lf` | 根 `.gitattributes` 缺失，或没有非注释的 `eol=lf` 声明 | — |
| `no-tracked-bin` | 已跟踪文件头部是 Mach-O / ELF / Windows PE 二进制 | 符号链接、子模块 |
| `py-utf8` | `.py` 的内建 `open(...)`（含 `io.open`）未显式 `encoding=` | 二进制模式实参；`exdevai:allow-utf8` |
| `no-tmp-hardcode` | 代码与脚本硬编码 `/tmp/`、`/private/tmp/`（注释与字符串同样计入） | `*_test.go`、`*.test.ts`、任意层级 `tests/`；`exdevai:allow-tmp` |
| `rust-no-unwrap` | 非测试 `.rs` 中的 `.unwrap()` | `tests/`、`benches/`、`examples/`、`*_test.rs`、`#[cfg(test)]` 之后；`exdevai:allow-unwrap` |
| `ts-no-lodash` | TS/JS 导入或 require `lodash` / `lodash/*` / `lodash-es` / `underscore` | 剔除注释；`exdevai:allow-ts-no-lodash` |
| `ts-no-typeof` | TS/JS 用 `typeof x ===` 做类型判断（类型位置 `typeof foo` 不报） | 剔除注释与字符串；`exdevai:allow-ts-no-typeof` |
| `ts-no-not-isnil` | TS/JS 写 `!isNil(...)`（改用 `isNotNil`） | 剔除注释与字符串；`exdevai:allow-ts-no-not-isnil` |
| `ts-no-nullish` | TS/JS 写 `??` / `??=`（改用 `defaultTo`） | 剔除注释与字符串；`exdevai:allow-ts-no-nullish` |
| `ts-no-nil-compare` | TS/JS 与 `undefined` / `null` 做 `==` / `===` / `!=` / `!==` 比较 | 剔除注释与字符串；`exdevai:allow-ts-no-nil-compare` |
| `ts-no-undefined-assign` | TS/JS 写 `= undefined` 赋空值（改写 `void 0`；类型 `\| undefined` 不报） | 剔除注释与字符串；`exdevai:allow-ts-no-undefined-assign` |
| `ts-es-toolkit-import` | TS/JS 从根 `'es-toolkit'` 导入，或经 `es-toolkit/compat` 导入 predicate 已有谓词 | 剔除注释；`exdevai:allow-ts-es-toolkit-import` |
| `ts-pkg-no-publish-registry` | **TS 包原子规则**：禁非 private `package.json` 写死 `publishConfig.registry` | `private: true` 自动跳过；支持 `[rules.<name>]` |
| `ts-pkg-no-npmrc-registry` | **TS 包原子规则**：禁仓库 `.npmrc` 提交凭据或写死私有作用域源 / 本地 Verdaccio 地址 | `exdevai:allow-ts-pkg-verdaccio`；支持 `[rules.<name>]` |
| `ts-pkg-no-link` | **TS 包原子规则**：禁 `package.json` / `pnpm-workspace.yaml` / `pnpm-lock.yaml` 提交跨仓 `link:` | `exdevai:allow-ts-pkg-verdaccio`；支持 `[rules.<name>]` |
| `ts-pkg-verdaccio` | **TS 包静态全集（WebView/Web 应用勿启用）**：一键等价以上 3 条原子规则 | 同上；支持 `[rules.ts-pkg-verdaccio]` 限定目录 |
| `ts-pkg-verdaccio-probe` | **按项目自选探测**：实测本地 Verdaccio `/-/ping` 与本机 `~/.npmrc` 路由/认证（默认 `http://127.0.0.1:4873`） | `CI=true` / `GITHUB_ACTIONS=true` 自动跳过；`[rules.ts-pkg-verdaccio-probe]` 可改 `url` |
| `go-path-stdlib` | **禁手拼宿主路径（Go）**：`os.{Open,OpenFile,ReadFile,WriteFile,Create,Stat,Lstat,ReadDir,Mkdir,MkdirAll,Remove,RemoveAll,Chdir}` 与 `filepath.{Walk,WalkDir}` 路径参数禁多段字面量、`+` 斜杠拼接与 `fmt.Sprintf` 含斜杠格式串（改用 `filepath.Join` / `path.Join`） | 外层已是 `filepath.Join` / `path.Join` 自动放行；`exdevai:allow-path`；支持 `[rules.<name>]` |
| `py-path-stdlib` | **禁手拼宿主路径（Python）**：内建 `open` 与 `os.{listdir,makedirs,mkdir,remove,unlink,stat}` 首参禁 `+ "/"`、`+ "\\"`、`f".../{...}/..."`、`".../...".format(...)` 与 `"%s/%s" % ...`（改用 `pathlib.Path` 或 `os.path.join`） | 仅检查 I/O 首参；`exdevai:allow-path`；支持 `[rules.<name>]` |
| `rust-path-stdlib` | **禁手拼宿主路径（Rust）**：`fs::{read,read_to_string,write,read_dir,create_dir,create_dir_all,remove_file,remove_dir_all,metadata}` 与 `File::{open,create}` 首参禁 `format!` 含 `/` / `\\` 与 `+ "/"`（改用 `Path::new(...).join(...)` / `PathBuf`） | 仅检查 I/O 首参；`exdevai:allow-path`；支持 `[rules.<name>]` |
| `ts-path-stdlib` | **禁手拼宿主路径（TS/JS）**：`fs.*` / `fsPromises.*`（`readFile*`、`writeFile*`、`appendFile*`、`readdir*`、`mkdir*`、`rm*`、`unlink*`、`stat*`、`existsSync`、`createReadStream`、`createWriteStream`）首参禁含 `/` / `\\` 的模板字符串拼接与 `+ '/'`（改用 `path.join` / `path.resolve`） | 仅检查 I/O 首参；`exdevai:allow-path`；支持 `[rules.<name>]` |
| `no-manual-path-concat` | **禁手拼宿主路径聚合规则**：勾选一条等价启用以上 4 条原子规则（`go/py/rust/ts-path-stdlib`） | `exdevai:allow-path`；支持 `[rules.no-manual-path-concat]` 限定目录 |
| `no-unfinished-stub` | **禁未实现代码占位（防烂尾）**：拦截非测试代码中的 Rust `todo!()`/`unimplemented!()`、Go `panic("TODO/not implemented/未实现")`、Python `raise NotImplementedError`、TS/JS `throw new Error("TODO/not implemented")` | 跳过注释/字符串/测试文件及 Rust `#[cfg(test)]` 之后；`exdevai:allow-stub`；支持 `[rules.no-unfinished-stub]` |
| `rust-sccache-probe` | **Rust 编译缓存强制推荐探针（`--preset rust` 默认启用）**：校验本机已安装 `sccache` 且 Cargo 已启用 `rustc-wrapper = "sccache"`（兼容 `RUSTC_WRAPPER`、`CARGO_BUILD_RUSTC_WRAPPER`、`.cargo/config.toml`、`$CARGO_HOME/config.toml`、`~/.cargo/config.toml`） | `CI=true` / `GITHUB_ACTIONS=true` 自动跳过 |

## 填坑库 knowledgebase（三层解耦：本机个人 > pull 共享缓存 > 二进制离线兜底）

经验卡属于高频更新的纯文本，无需为增改卡片反复重编 Go 二进制：正式区读取按 **本机个人目录 `~/.exdevai/knowledgebase/` > `pull` 同步的远端共享缓存 `~/.exdevai/shared-knowledgebase/` > 二进制 `//go:embed` 离线基线快照** 叠加（同 `id` 本机优先，且一旦执行过 `pull` 即以远端最新共享集接管内置快照，增改删即时生效；`--local-only` 只查本机个人目录）。`tags` 只是检索线索，不做机械过滤。

```sh
exdevai knowledgebase pull [--repo owner/name] [--branch main]               # 按 Git blob SHA 秒级增量拉取最新共享卡（无需重编二进制，公开仓免登录）
exdevai knowledgebase index                                                  # id | title | tags 目录（共享 + 本机，加 --local-only 只看本机）
exdevai knowledgebase search rust sccache                                    # 关键词命中 id/title/tags 记 2 分、正文 1 分；得分降序、id 升序
exdevai knowledgebase show rust-multi-agent-build-tuning                     # 打印全文；--inbox 查本机收件箱，--local-only 只查本机
exdevai knowledgebase add --title "…" --tags "go,windows" --body "现象 / 根因 / 避坑做法"   # 默认进本机 inbox/ 待人工审阅
exdevai knowledgebase inbox list | approve <id> | reject <id>                              # 审阅：入本机正式区或删除
exdevai knowledgebase publish [--inbox] [--dry-run] [--pr] [--repo owner/name] <id>        # 一键安检并上传到远程共享库（复用 GITHUB_TOKEN 或 gh auth token）
```

## 退出码

| 码 | 含义 |
|---|---|
| `0` | 全部通过 / 允许放行 |
| `1` | 检查不通过、越界写入、门禁步骤失败、`handoff doctor` 检出异常、`handoff abort` 命中安全阻断、Git Hook 拦截（`verify` 为失败步骤的真实退出码，超时固定返回 `124`） |
| `2` | 用法错误、配置解析错误、文件缺失、无效 Git 引用，以及 `hook agent-guard` 的拦截 |

## 环境变量

- `EXDEVAI_TICKET=<id 或路径>`：写锁指向的工单（优先于当前 worktree 的 `git-dir/exdevai_ticket` 绑定；未绑定且存在多张 `IN_PROGRESS` 工单时必须指定）。
- `EXDEVAI_ALLOW_PUSH=1`：人类放行 `git push`（`pre-push` 与 `agent-guard` 共用）。
- `EXDEVAI_KNOWLEDGEBASE_DIR=<dir>`：个人填坑库根目录（默认 `~/.exdevai/knowledgebase`）。
- `EXDEVAI_SHARED_REPO=<owner/name>`：`knowledgebase publish / pull` 默认目标共享仓库（默认 `guohub8080/exdevai`）。
- `EXDEVAI_SHARED_CACHE_DIR=<dir>`：`knowledgebase pull` 远端共享卡本地缓存目录（默认 `~/.exdevai/shared-knowledgebase`）。
- `EXDEVAI_NO_AUTO_UPGRADE=1`：禁用常规命令的 6 小时冷却期自动版本检查与无感自升级。
- `EXDEVAI_PROXY=<url|direct|env>`：独立控制 `exdevai` 升级请求的代理策略（支持 `http://`、`https://`、`socks5://`、`socks5h://` 代理地址，`direct`/`none`/`off`/`0` 强制直连，或 `env`/`auto` 跟随系统代理；`--no-proxy` / `--proxy` 优先级高于环境变量）。
- `EXDEVAI_LOCKS_DIR=<dir>`：`verify` 跨进程资源锁目录（默认 `~/.exdevai/locks`）。
- `EXDEVAI_VERIFY_FULL=1`：`verify` 强制全量模式（等价于 `--full`：跳过步骤输入指纹缓存读取、忽略 `changed_cmd`、优先执行 `full_cmd` 并在通过后刷新共享缓存）。
- `EXDEVAI_BASE_COMMIT=<sha>`：`verify` 显式覆盖增量命令 `changed_cmd` 的 `{{base_commit}}` 基线提交（优先级高于活跃工单自动解析）。
- `EXDEVAI_VERIFY_CACHE_DIR=<dir>`：`verify` 跨 worktree 步骤输入指纹缓存目录（默认 `<git-common-dir>/exdevai`）。

全局参数 `--root <dir>` 可显式指定仓库根（默认沿当前目录向上查找最近的 `.git`，兼容 git worktree）。
