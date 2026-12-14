---
id: rules-001-no-tmp-hardcode-swift
status: CLOSED
owner: zcode
base_commit: 057b3cd
platforms_required:
  - any
writable_paths:
  - internal/rules/scan.go
  - internal/rules/rules_test.go
  - handoffs/**
readonly_specs:
  - AGENTS.md
  - spec/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

`no-tmp-hardcode` 的扫描扩展名补上 `.swift`：Swift 源码里硬编码 `/tmp/`、`/private/tmp/` 与其它语言同样报 `[FAIL]`
（行内 `exdevai:allow-tmp` 豁免不变）。

### 唯一施工依据

better-dock-explus（Swift 仓库）接入 exdevai 后的工单 `scaffold-001-exdevai` 在 `RECEIPT` 里建议上游同步：
「`no-tmp-hardcode` 只扫 go / py / ts / js / rs / sh，不扫 `.swift`……建议在 exdevai 的 `tmpHardcodeExts` 里补 `.swift`」
（该仓的 `BD_TEST_VOLUME` 自检截图当时写 `/tmp/volhud-test.png`，规则管不到）。用户在那个仓库的会话里答复
「都做」「exdevai 也是我的项目，肯定是以最新的为准」。ORDER 由执行会话按用户原话代写。

### 明确不做（Non-goals）

- 不新增排除项：Swift 的测试命名（`*Tests.swift` 等）不豁免——排除项仍严格照 spec，只有 `*_test.go`、`*.test.ts`
  与任意层级 `tests/`；确属必要用行内 `exdevai:allow-tmp`。
- 不改 `rules.go` 的规则描述、`spec/` 与 `README.md`：三处都没有逐一列扩展名，无需同步。
- 不 bump `Version`，不 `git push`。

### 验收门禁

- `exdevai verify go`（`go vet ./...` + `go test -count=1 ./...`）→ rc=0
- `GOOS=windows GOARCH=amd64` 与 `GOOS=linux GOARCH=amd64` 交叉编译 → rc=0
- `exdevai verify docs`（`go run ./cmd/exdevai check`）→ rc=0；`go run ./cmd/exdevai scope handoffs/active/rules-001-no-tmp-hardcode-swift.md` → rc=0
- 分支构建出的二进制：对「已跟踪、含 `/tmp/` 字面量的 `.swift`」报 `[FAIL] no-tmp-hardcode`；
  对已清掉 `/tmp` 的 better-dock-explus 仓库 `check` 通过

### 决策边界

- 本单在独立 worktree 分支 `rules-001-no-tmp-hardcode-swift` 上施工，不并入 `main`、不重装 `~/go/bin/exdevai`——
  合并与重装由用户验收后决定。
- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`f9fc4b5`（发单）、`df6258c`（规则 + 测试），均在分支 `rules-001-no-tmp-hardcode-swift` 上，未并入 `main`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `darwin/arm64`，go1.27.3 | `df6258c` | `exdevai verify go` rc=0；`GOOS=windows` / `GOOS=linux` 交叉编译 rc=0；`exdevai verify docs` 6/6；`scope` rc=0；`gofmt -l internal/rules` 无差异 | PASS |

- **写锁自检**：`exdevai scope` → `rc=0`（3 个变更路径均落在写锁内）
- **验证**：
  - 先红后绿：`TestTmpHardcode` 的扩展名清单加 `swift` 后、只改测试不改代码时 `src/8.swift` 不报 → FAIL；`tmpHardcodeExts` 补 `.swift` 后 PASS。
  - 夹具端到端（已跟踪的 `App/Shot.swift` 含 `/tmp/x.png`，`App/Ok.swift` 同行带 `exdevai:allow-tmp`）：
    现装二进制（main）`check` 通过 6/6——缺口属实；分支构建的二进制报 `[FAIL] no-tmp-hardcode: App/Shot.swift:1`，
    带行内豁免的那行不报。
  - 分支构建的二进制对 better-dock-explus（`/tmp` 已清掉的 `11f537c`）`check` 通过 6/6——扩规则不会让已接入的 Swift 仓库无故变红。
- **待裁决 / 阻塞项**：无。合并与重装留给用户：`git merge --ff-only rules-001-no-tmp-hardcode-swift`，再
  `go build -o ~/go/bin/exdevai ./cmd/exdevai`；合并前这张工单只在分支上，不参与 `main` 的写锁。
- **建议上游同步的规则或 Spec 变更**：无。
