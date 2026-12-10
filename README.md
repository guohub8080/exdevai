# exdevai

跨平台多 AI 工程协作与治理 CLI（单静态 Go 二进制，零外部依赖）：把软性的文字协作规则编译成**退出码级的机械硬约束**——`AGENTS.md` 尺寸上限、工单写锁白名单、禁 `git push`、禁 `/tmp` 持久写入、跨平台验收一致性、按需勾选的内置静态规则；并自带**个人填坑库**与**官方 Skill**。

## 安装

```sh
go install github.com/guohub8080/exdevai/cmd/exdevai@latest   # Go 1.23+
# 交叉编译（仅标准库，离线秒编）：
GOOS=linux   GOARCH=amd64 go build -o exdevai-linux  ./cmd/exdevai
GOOS=windows GOARCH=amd64 go build -o exdevai.exe    ./cmd/exdevai
GOOS=darwin  GOARCH=arm64 go build -o exdevai-darwin ./cmd/exdevai
```

## 接入已有项目

```sh
cd your-repo
exdevai init --hooks --activate-hooks   # 幂等：已存在的文件一律跳过，绝不覆盖
exdevai handoff new core-001-login --owner go-worker --platforms macos,windows --write "src/**,cmd/**"
exdevai handoff status
```

`init` 生成 `exdevai.toml`（约 20 行；未写的键使用内置默认值）、`handoffs/`（工单协议与模板）、`.gitattributes`，并在 `.gitignore` 追加 `dev_temp/`。

## Git Hooks

`init --hooks` 生成 `.githooks/pre-commit`（治理检查 + 暂存区写锁校验）与 `.githooks/pre-push`（拦断 AI 误推）；`--activate-hooks` 等价于 `git config core.hooksPath .githooks`。人类推送：`EXDEVAI_ALLOW_PUSH=1 git push`。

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

- **写文件类**（`path`、`file_path`、`Path`、`target_file`、`TargetFile`、apply_patch 补丁）：存在活跃写锁（唯一的 `IN_PROGRESS` 工单，或 `EXDEVAI_TICKET` 指定的工单）时，仓库内的目标路径必须落在其 `writable_paths` 内；只读工具（`Read*`、`Grep`、`Glob`、`LS` 等）不校验。
- **命令执行类**（`command`、`CommandLine`、`cmd`）：`git push` 一律拦截（忽略引号内字面量与注释，`sh -c` / `eval` 递归判断）；除纯读命令（`cat`、`ls`、`grep`、`find` 等）外，任何引用 `/tmp` 或 `/private/tmp` 的命令均拦截——临时文件请放仓库内已忽略的 `dev_temp/`。

## 子命令速查

| 命令 | 作用 |
|---|---|
| `exdevai init [--hooks] [--activate-hooks] [--force]` | 在仓库根幂等初始化治理脚手架与 Git Hooks |
| `exdevai check [--no-strict-size]` | 5 项机械检查：工单格式与状态、跨平台验收矩阵、活跃工单写锁不相交、`AGENTS.md` 行数与 LF 字节上限、`dev_temp/` 守卫；勾选 `guards.rules` 后追加第 6 项内置局部硬约束 |
| `exdevai scope [ticket] [--commits sha1,sha2]` | 校验改动集合（`base_commit..HEAD` ∪ 工作区，或指定提交）是否全部落在工单写锁内；省略工单时自动选中唯一的 `IN_PROGRESS` 工单 |
| `exdevai verify <target>` | 执行 `exdevai.toml` 中 `[verify.<target>]` 的步骤：首行打印 `[env] os=<GOOS>/<GOARCH> git=<sha>`，原样透传输出与真实退出码 |
| `exdevai handoff status \| new <id> [--owner] [--platforms] [--write] \| close <id-or-path>` | 工单状态机：列表、基于模板签发（`base_commit` 取 HEAD）、归档为 `CLOSED` |
| `exdevai hook pre-commit \| pre-push \| agent-guard` | 硬拦截钩子，供 Git Hooks 与 Agent `PreToolUse` 调用 |
| `exdevai rules list` | 表格打印全部内置局部硬约束（`name \| description`） |
| `exdevai knowledgebase index \| search \| show \| add \| inbox` | 柔性个人填坑库：目录、检索、阅读、投递提案、收件箱审阅（可在任意目录运行） |
| `exdevai skill print \| install [--dir <path>] [--force]` | 内置官方 Skill：原样输出 / 安装到 `~/.agents/skills/exdevai` |

## 内置局部硬约束（按需勾选）

在 `exdevai.toml` 的 `[guards]` 写 `rules = [...]` 即启用，接入 `check`（进而接入 `hook pre-commit`）成为第 6 项；不写或 `[]` 时零开销，`check` 保持 5 项。规则只扫描 `git ls-files` 已跟踪的普通文件，只做字面扫描、不做语义分析，命中输出 `[FAIL] <规则>: <文件>:<行>: …`（每条规则最多 50 处）；填未知规则名按严格配置报错（`exit 2`）并列出全部合法名。

```toml
[guards]
rules = ["git-lf", "no-tracked-bin", "no-tmp-hardcode"]
```

| 规则 | 拦截内容 | 排除 / 行内豁免 |
|---|---|---|
| `git-lf` | 根 `.gitattributes` 缺失，或没有非注释的 `eol=lf` 声明 | — |
| `no-tracked-bin` | 已跟踪文件头部是 Mach-O / ELF / Windows PE 二进制 | 符号链接、子模块 |
| `py-utf8` | `.py` 的内建 `open(...)`（含 `io.open`）未显式 `encoding=` | 二进制模式实参；`exdevai:allow-utf8` |
| `no-tmp-hardcode` | 代码与脚本硬编码 `/tmp/`、`/private/tmp/`（注释与字符串同样计入） | `*_test.go`、`*.test.ts`、任意层级 `tests/`；`exdevai:allow-tmp` |
| `rust-no-unwrap` | 非测试 `.rs` 中的 `.unwrap()` | `tests/`、`benches/`、`examples/`、`*_test.rs`、`#[cfg(test)]` 之后；`exdevai:allow-unwrap` |

## 个人填坑库 knowledgebase

纯文本经验卡（frontmatter `id` / `title` / `tags` / `created` + 短正文），默认存放于 `~/.exdevai/knowledgebase/`（环境变量 `EXDEVAI_KNOWLEDGEBASE_DIR` 或 `--dir` 覆盖），可自建 Git 仓跨平台同步；`tags` 只是检索线索，不做机械过滤。

```sh
exdevai knowledgebase index                                  # id | title | tags 目录，按 id 排序
exdevai knowledgebase search gbk windows                     # 关键词命中 id/title/tags 记 2 分、正文 1 分；得分降序、id 升序
exdevai knowledgebase show macos-node-watcher-case           # 打印全文；--inbox 查收件箱
exdevai knowledgebase add --title "…" --tags "go,windows" --body "现象 / 根因 / 避坑做法"   # 默认进 inbox/ 待人工审阅
exdevai knowledgebase inbox list | approve <id> | reject <id>                              # 审阅：入库或删除
# add 的 id 只允许 [a-z0-9_-]（杜绝路径穿越），省略时由标题生成 kebab-case（纯中文标题退回时间戳）；重名 exit 2
```

## 内置 Skill

```sh
exdevai skill print                                            # 输出内置 SKILL.md（≤ 60 行：教 AI 何时调用各命令、如何按需查阅与投递 knowledgebase）
exdevai skill install                                          # 安装到 ~/.agents/skills/exdevai/SKILL.md，已存在则跳过
exdevai skill install --dir .claude/skills/exdevai --force     # 自定义目录并覆盖
```

## 退出码

| 码 | 含义 |
|---|---|
| `0` | 全部通过 / 允许放行 |
| `1` | 检查不通过、越界写入、门禁步骤失败、Git Hook 拦截（`verify` 为失败步骤的真实退出码） |
| `2` | 用法错误、配置解析错误、文件缺失、无效 Git 引用，以及 `hook agent-guard` 的拦截 |

## 环境变量

- `EXDEVAI_TICKET=<id 或路径>`：写锁指向的工单；存在多张 `IN_PROGRESS` 工单时必须指定。
- `EXDEVAI_ALLOW_PUSH=1`：人类放行 `git push`（`pre-push` 与 `agent-guard` 共用）。
- `EXDEVAI_KNOWLEDGEBASE_DIR=<dir>`：个人填坑库根目录（默认 `~/.exdevai/knowledgebase`）。

全局参数 `--root <dir>` 可显式指定仓库根（默认沿当前目录向上查找最近的 `.git`，兼容 git worktree）。
