---
id: core-013-knowledgebase-pull-and-win-ci
status: CLOSED
owner: worker
base_commit: eabce5f
platforms_required:
  - any
writable_paths:
  - internal/gitutil/**
  - internal/knowledgebase/**
  - cmd/exdevai/**
  - handoffs/active/core-013-knowledgebase-pull-and-win-ci.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

1. 为 `exdevai knowledgebase` 新增纯文本按 Git blob SHA 增量拉取命令 **`pull`** 与三层知识库模型（**本机个人库 > `pull` 远端共享缓存 > 二进制内置离线兜底**），彻底解耦高频经验卡更新与 Go 二进制重编；
2. 修复 GitHub Actions `windows-latest` 上的两处历史单测兼容问题（`TestVerifyExitCodes` 的 `cmd.exe` 分隔符与 `TestFindRoot` 的 Windows 8.3 短路径 `RUNNER~1`），确保三端 CI 全绿。

### 具体要求

1. **Windows CI 单测兼容修复**
   - `cmd/exdevai/main_test.go`（`TestVerifyExitCodes`）：`runtime.GOOS == "windows"` 时失败命令使用 `echo boom & exit /b 3`（兼容 `cmd /C`）。
   - `internal/gitutil/gitutil_test.go`（`TestFindRoot`）：对 `FindRoot(".")` 返回路径与 `repo.Root` 双侧执行 `filepath.EvalSymlinks` 后比较，兼容 Windows `RUNNER~1` 8.3 短路径。
2. **三层共享缓存与增量拉取（`internal/knowledgebase/pull.go`）**
   - 共享缓存目录优先级：`--shared-dir <path>` > 环境变量 `EXDEVAI_SHARED_CACHE_DIR` > `<home>/.exdevai/shared-knowledgebase`。
   - `ActiveSharedFS(sharedDir, fallback)`：当 `<sharedDir>/.pull.json` 存在时返回 `os.DirFS(sharedDir)` 完整接管共享层（使远端增、改、删即时生效，避免已删旧卡从二进制内置快照复活）；否则回退到 `fallback`（`BuiltinFS()`）作离线兜底。
   - `Pull(ctx, o, PullOptions)`（纯 Go 标准库 `net/http` + `crypto/sha1`）：
     - 请求 `GET /repos/<owner>/<repo>/contents/internal/knowledgebase/builtin?ref=<branch>` 获取远端 `*.md` 清单与 Git blob `sha`（严格过滤 `SafeID`）；
     - 凭据可选：优先尝试 `GITHUB_TOKEN` > `GH_TOKEN` > `gh auth token`；无凭据时直接匿名访问公开仓；若携带凭据返回 `HTTP 401`，自动降级匿名重试一次以兼容本机过期 token 访问公开仓；
     - 增量比对：本地缓存同文件已存在且 Git blob SHA（原样或 LF 规范化）一致则跳过零下载；若本地缓存缺失但 `BuiltinFS()` 中同名卡 SHA 一致，直接从内存内置快照落盘零下载；仅对新增或变更的卡调用同域 `GET /repos/<owner>/<repo>/git/blobs/<sha>` 下载并校验 blob SHA；
     - Windows 安全原子落盘：写入同目录临时文件后**先 `Close()` 再 `os.Rename()`**；清理远端已移除的本地旧 `*.md`，最后原子写入 `.pull.json`。
3. **CLI 接线与版本升级（`cmd/exdevai/cmd_knowledgebase.go`、`cmd/exdevai/main.go`）**
   - 新增 `exdevai knowledgebase pull [--repo <owner/name>] [--branch <name>] [--shared-dir <path>]`。
   - `finishKnowledgebase` 在未传 `--local-only` 时自动通过 `ActiveSharedFS` 选择共享缓存或内置快照（同时支持 `index` / `search` / `show` 可选 `--shared-dir <path>` 便于隔离测试与自定义目录）。
   - 拉取网络/API 失败返回 `exit 1`（`*PublishError` 统一或独立远端错误映射为 `[FAIL]` + `exit 1`），用法错误返回 `exit 2`；`Version` 升至 `0.4.3`。
4. **单元测试**
   - `internal/knowledgebase/pull_test.go` 与 `cmd/exdevai/v02_test.go` / `v021_test.go`：基于 `httptest.NewServer` 100% 离线验证首次同步复用 `BuiltinFS` 零重复下载、增量新增/更新/远端删卡同步移除、二次无变化零 blob 请求、无 token 匿名拉取与 401 过期 token 自动降级匿名成功、`pull` 后 `index`/`search`/`show` 三层优先级（本机个人 > `pull` 缓存 > 内置兜底）。

### 明确不做（Non-goals）

- 不引入任何外部 Go 依赖。
- 本单代码提交不修改 `AGENTS.md`、`spec/README.md`、`README.md`、`skills/`；文档与 Skill 同步在结单归档阶段落地。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` 与 `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-013-knowledgebase-pull-and-win-ci.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`73db7e1`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`（含 `windows/amd64`、`linux/amd64` 交叉编译） | `73db7e1` | `go vet` / `go test -count=1 ./...` / 双平台交叉编译 / `check` 6/6 / `scope` 全 `rc=0` | PASS |

- **写锁自检**：`go run ./cmd/exdevai scope handoffs/active/core-013-knowledgebase-pull-and-win-ci.md` → `rc=0`（10 个变更路径均落在写锁内）
- **待裁决 / 阻塞项**：无
- **建议上游同步的规则或 Spec 变更**：
  - 结单时同步更新 `spec/README.md` 四.7 节、`README.md` 与 `SKILL.md`（补充 `exdevai knowledgebase pull` 按 Git blob SHA 纯文本增量同步、`EXDEVAI_SHARED_CACHE_DIR` 与“本机个人库 > `pull` 共享缓存 > 二进制内置兜底”三层优先级）。
