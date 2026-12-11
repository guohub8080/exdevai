---
id: core-007-verify-guard-hardening
status: READY_FOR_REVIEW
owner: worker
base_commit: a96b00d
platforms_required:
  - any
writable_paths:
  - internal/config/**
  - internal/verify/**
  - internal/templates/**
  - cmd/exdevai/**
  - skills/exdevai/**
  - handoffs/active/core-007-verify-guard-hardening.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

加固 `exdevai verify` 资源保护机制（信号透传防孤儿进程、Unix 进程组级无竞态降权、`lock_timeout` 等锁超时），并支持通过 `exdevai verify <target> [--dir <subdir>] -- <cmd...>` 复用目标资源保护执行单条临时调试命令，使 AI 无需绕开 `verify` 跑裸 `cargo`。

### 具体要求

1. **配置契约（`internal/config`）**
   - `[verify.<target>]` 新增可选键 `lock_timeout = "<duration>"`（正时长字符串，语义同 `timeout`）。
   - 严格校验：配置了 `lock_timeout` 但未配置 `lock` 时，按配置错误返回带行号的错误（`exit 2`），防止无效配置静默放过。
2. **信号透传与子进程树清理（`internal/verify`）**
   - Unix（`!windows`）：`verify` 启动步骤时统一开启 `Setpgid: true` 建立独立进程组；在 `Run`/`RunExec` 期间监听 `SIGINT`、`SIGTERM`。
   - 收到中断信号时：若正在等锁立即中止并返回非 0；若正在执行步骤立即 `killProcessTree` 并 `cmd.Wait()` 回收整棵子进程树，再 `defer unlock()` 释放文件锁，杜绝“锁已释放、后台孤儿进程仍在跑”；向 stderr 打印 `==> [<序号>] rc=signal FAILED (<耗时>)` 并返回退出码 `1`。
   - Windows：在纯 `kernel32.dll` 零依赖前提下，优先为步骤子进程绑定带 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Win32 Job Object（受限环境失败时优雅回退 `taskkill /T /F` 兜底），并监听中断信号回收子进程树后再释放锁。
3. **Unix `low_priority` 进程组级降权（`internal/verify/proc_unix.go`）**
   - 配合统一 `Setpgid: true`，将 `applyLowPriority` 改为 `syscall.Setpriority(syscall.PRIO_PGRP, cmd.Process.Pid, 10)`，覆盖 `sh` 及已派生/将派生的子进程组，纯标准库且不污染子进程 stderr。
4. **等锁超时与可中断等待（`internal/verify/lock.go`）**
   - `acquireLock` 接受 `ctx`（绑定中断信号与可选 `lock_timeout`）：首次 `tryFileLock` 未命中打印持锁者信息，随后短退避轮询重试并响应 `ctx.Done()`。
   - 触发 `lock_timeout` 时向 stderr 打印 `[FAIL] 等待资源锁 <name> 超时（limit=<时长>...）` 并返回退出码 `124`；锁目录创建失败时明确提示设置 `EXDEVAI_LOCKS_DIR`。
5. **借用 target 资源保护执行单条临时命令（`cmd/exdevai` + `internal/verify`）**
   - 扩展用法：`exdevai verify <target> [--dir <subdir>] [-- <cmd> [args...]]`。
   - 不传 `--` 时行为不变（`--dir` 仅与 `-- <cmd...>` 联用，否则 `exit 2`）；传入 `-- <cmd> [args...]` 时复用该 target 的 `lock`/`lock_timeout`/`low_priority`/`timeout`/`env`，直接以 `exec.Command(argv[0], argv[1:]...)` 执行，不经 shell 二次拆词；`extractRoot` 与 `wantsHelp` 在 `--` 处停止扫描避免误吞子命令选项。
6. **预设、帮助与内置 Skill 同步（`internal/templates` + `skills/exdevai/SKILL.md` + `cmd/exdevai`）**
   - `PresetRust` 注释示例补充 `# lock_timeout = "5m"`。
   - `internal/templates/assets/skill/SKILL.md` 与 `skills/exdevai/SKILL.md`（逐字节一致、≤60 行）补充借锁命令与 `knowledgebase search rust` 引导。
   - 更新 `exdevai verify` 帮助文本。
7. **单元测试与端到端测试覆盖**
   - `lock_timeout` 解析/报错、等锁超时返回 `124`、中断信号回收子进程树后再释放锁、`verify <target> -- <cmd...>`（含 `--dir` 与子命令自有 `--`/`--help`/`--root` 参数）、`PRIO_PGRP` 降权及三端交叉编译。

### 明确不做（Non-goals）

- 本单不在 `agent-guard` 增加拦截裸 `cargo` 命令的规则。
- 不修改根 `AGENTS.md`、`spec/` 与 `README.md`；同步建议写在 `RECEIPT` 由结单归档阶段落地。
- 不引入任何第三方 Go 依赖。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-007-verify-guard-hardening.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`21cefc2`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（交叉编译 `windows/amd64`、`linux/amd64` 通过） | `21cefc2` | `go vet` + `go test -count=1 ./...` rc=0；`check` rc=0 | PASS |

- **写锁自检**：`exdevai scope handoffs/active/core-007-verify-guard-hardening.md` → `rc=0`（16 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无。
- **建议上游同步的规则或 Spec 变更**：
  1. `spec/README.md` 与 `README.md` 补充 `[verify.<target>]` 的 `lock_timeout`、信号中断回收子进程树后再释放锁（Unix `Setpgid` + `PRIO_PGRP`、Windows Job Object `KILL_ON_JOB_CLOSE`）、以及借锁单步执行用法 `exdevai verify <target> [--dir <subdir>] [-- <cmd> [args...]]`。
