---
id: core-006-verify-resource-guard
status: READY_FOR_REVIEW
owner: worker
base_commit: f2f4ffe
platforms_required:
  - any
writable_paths:
  - internal/**
  - cmd/**
  - skills/**
  - handoffs/active/core-006-verify-resource-guard.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

为 `exdevai verify` 增加可选、不绑死的跨平台资源保护机制（`lock`、`low_priority`、`timeout`、`env`），并在 `rust` 预设与官方 `SKILL.md` 中清晰标明能力边界（做不到的提示给 AI/用户另行配置），彻底缓解 Rust/GPU 等重负载任务在多 AI 并行时的资源抢占与锁死问题。

### 具体要求

1. **配置契约（`internal/config`）**
   - `[verify.<target>]` 新增 4 个可选键（全部省略时行为零变更、零开销）：
     - `lock = "<name>"`：合法名匹配 `^[a-z0-9][a-z0-9._-]{0,63}$`（防路径穿越）。
     - `low_priority = true|false`：布尔值，默认为 `false`。
     - `timeout = "<duration>"`：正时长字符串（`time.ParseDuration`，须 `> 0`，如 `"30s"`、`"10m"`）。
     - `env = { KEY = "VAL", ... }`：字符串内联表，键非空且不含 `=`，保留键定义顺序。
   - 单条 `step` 内联表同样支持可选 `timeout = "<duration>"`（覆盖 target 默认 `timeout`）。
   - 所有非法类型、非法锁名、非法或非正时长、未知键一律按配置错误报带行号的错误（`exit 2`）。
2. **执行器实现（`internal/verify`，零外部依赖，纯 Go 标准库）**
   - **跨进程内核互斥锁（`lock`）**：
     - 锁目录：`EXDEVAI_LOCKS_DIR`（若设置）优先，否则 `~/.exdevai/locks`，锁文件 `<dir>/<name>.lock`。
     - Unix（`!windows`）用 `syscall.Flock`，Windows 用 `kernel32.dll` 的 `LockFileEx` / `UnlockFileEx`（锁高位字节偏移避免阻断元数据读取）；进程异常崩溃由内核自动释放，无残留死锁风险。
     - 先非阻塞尝试加锁；已被占用时读取持锁者元数据并打印 `[INFO] 等待资源锁 <name>（已被 ... 占用）...` 再阻塞等待；拿到锁后写入 `pid=<pid> target=<target> root=<root>` 并打印 `[INFO] 已获取资源锁 <name>`，结束 `defer` 释放。
   - **低优先级调度（`low_priority = true`）**：
     - Unix：优先通过 `nice -n 10` 包装命令启动（不需 root，子进程自动继承）；若 `nice` 不在 PATH 则打印 `[INFO]` 提示后按原命令执行，不崩溃。
     - Windows：`syscall.SysProcAttr{CreationFlags: 0x00004000}`（`BELOW_NORMAL_PRIORITY_CLASS`）。
   - **步骤超时熔断（`timeout`）**：
     - 超时后杀掉整棵子进程树（Unix 用独立进程组 `Setpgid: true` + `syscall.Kill(-pid, syscall.SIGKILL)`；Windows 用 `taskkill /T /F /PID <pid>` + `Process.Kill` 兜底）并回收子进程。
     - 向 stderr 打印 `==> [<序号>] rc=timeout FAILED (<耗时>, limit=<超时>)` 并返回退出码 `124`。
   - **环境变量注入（`env`）**：
     - 继承当前进程环境并按定义顺序覆盖/追加 `target.Env`（Windows 键名大小写不敏感覆盖）；日志 `[INFO] 资源保护: ...` 仅打印注入的 `env` 键名，不回显值（防泄露敏感信息）。
3. **预设与 Skill 边界提示（`internal/templates` + `skills/exdevai/SKILL.md` + `cmd/exdevai`）**
   - `PresetRust` 的 `[verify.rust]` 模板附带注释形态的资源保护示例（不强行默认开启，避免绑死）。
   - `internal/templates/assets/skill/SKILL.md` 与 `skills/exdevai/SKILL.md`（保持逐字节一致、≤60 行、现有三节标题不变）补充资源保护入口与诚实边界：说明 `exdevai` 做不到驱动层 GPU 算力百分比硬切，也管不到裸 `cargo` 与 IDE 后台 `rust-analyzer`，遇抢占时由 AI 提示用户在 `~/.cargo/config.toml` 限 `jobs`、独立 `rust-analyzer` target 目录，并用 `lock = "gpu"` + `RUST_TEST_THREADS = "1"` 串行化 GPU 任务。
   - `cmd/exdevai` 帮助文本补充 `EXDEVAI_LOCKS_DIR` 环境变量说明。
4. 单元测试与端到端测试覆盖：配置解析/报错、跨进程锁阻塞排队与释放、`low_priority`、`timeout` 杀子进程树与退出码 `124`、`env` 覆盖注入（含不泄露值）及三端交叉编译。

### 明确不做（Non-goals）

- 不修改根 `AGENTS.md`、`spec/` 与 `README.md`；需要同步的规格写在 `RECEIPT` 提议，由 Planner 结单时落地。
- 不做驱动层 GPU 百分比硬限额，不自动改写用户宿主 `~/.cargo/config.toml` 或 IDE 配置。
- 不引入任何第三方 Go 依赖（包括不引入 `golang.org/x/sys`）。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-006-verify-resource-guard.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`ee0e13f`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（交叉编译 `windows/amd64`、`linux/amd64` 通过） | `ee0e13f` | `go vet` + `go test -count=1 ./...` rc=0；`check` rc=0 | PASS |

- **写锁自检**：`exdevai scope handoffs/active/core-006-verify-resource-guard.md` → `rc=0`（15 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无。实现备注：Unix 侧 `low_priority` 改用纯 Go 标准库 `syscall.Setpriority(PRIO_PROCESS, pid, 10)`（替代外部 `nice`），在受限沙箱被内核拒绝时打印 `[INFO]` 提示并优雅继续，零外部命令依赖且不污染子进程 stderr。
- **建议上游同步的规则或 Spec 变更**：
  1. `spec/README.md` 与 `README.md` 补充 `[verify.<target>]` 可选资源保护键 `lock`、`low_priority`、`timeout`、`env` 与单步 `timeout`、超时退出码 `124`、环境变量 `EXDEVAI_LOCKS_DIR` 及诚实边界说明。
