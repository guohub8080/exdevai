# AGENTS.md

## 1. 产品北极星

`exdevai` 是跨平台多 AI 工程协作与治理 CLI（单静态 Go 二进制），把软性的文字协作规则编译成**可复用的机械硬约束**（跨仓统一配置、提交拦截、Agent 工具拦截、跨系统接力验收）。

三条绝对约束：
1. **零外部依赖**：仅使用 Go 标准库，确保离线秒编译、`darwin`/`linux`/`windows` 交叉编译零摩擦。
2. **原生跨平台一致**：无 Bash 依赖；路径匹配一律 POSIX `/` 归一化；文件读写显式 UTF-8；字节上限按 LF 规范化统计。
3. **退出码绝对诚实**：`0` 通过、`1` 违规/失败、`2` 用法或环境错误（`hook agent-guard` 拦截固定 `2` 供 Agent 回读 stderr）；严禁吞掉子进程退出码。

## 2. 全局红线（所有 AI 强制遵守）

- **除非用户在当前对话中明确要求，否则严禁 `git push`** 或任何推送到远程仓库的操作。用户明确要求时，只推其指明的分支与远程，不得顺带推其他分支或强推；机械层（`pre-push` 与 `agent-guard`）仍会拦截，放行由用户自己带 `EXDEVAI_ALLOW_PUSH=1` 执行，AI 不得自行设置该变量或加 `--no-verify` 绕过。
- **严禁往 `/tmp` 写持久文件**：本地探针/缓存/日志/临时工作树统一放已忽略的 `dev_temp/{probes,cache,logs,worktrees}/`；单元测试临时目录一律用 `t.TempDir()`（自动清理）。
- **探针转正**：临时探针复现的任何真 bug 必须写成 `*_test.go` 正式测试入库；随时 `rm -rf dev_temp/` 后全量测试必须仍 100% 通过。
- **不越界提交**：只显式 `git add <职责路径>`，严禁 `git add -A`；开发在分支上进行（初始建仓后不直接污染 `main`）。

## 3. 多 AI 正交协作与 Handoff 写锁协议

- **角色与单写者**：Planner（规划/验收）只写工单 `ORDER`、`AGENTS.md`、`spec/` 并验收归档；Worker（执行）只在工单 `writable_paths` 内施工、只填 `RECEIPT`，**严禁直接修改根 `AGENTS.md` 或 `spec/`**（有建议写在 `RECEIPT` 提议）。
- **工单三段提交**：发单（`OPEN`）由 Planner 交；交卷/阻塞/部分验证由 Worker 交；结单归档（`CLOSED` → `handoffs/archive/`）由 Planner 交。
- **并行隔离**：多 Worker 并行必须使用 `dev_temp/worktrees/<id>` 独立分支；共用分支交错提交用 `--commits`。协议细则见 `handoffs/README.md`。

## 4. 唯一验证门禁

- 业务测试：`go vet ./... && go test -count=1 ./...`
- 跨平台编译：`GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai`
- 治理自检（MVP 完成后）：`go run ./cmd/exdevai check` 与 `go run ./cmd/exdevai scope handoffs/active/<id>.md`

## 5. 导航索引（按需阅读，不复述正文）

- 产品与架构设计大纲（唯一技术规格）：`spec/README.md`
- 工单状态机与命令：`handoffs/README.md`、`handoffs/TEMPLATE.md`
