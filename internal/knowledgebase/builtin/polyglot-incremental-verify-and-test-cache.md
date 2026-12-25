---
id: polyglot-incremental-verify-and-test-cache
title: 多语言增量门禁与测试缓存实践（Go / Vitest / Rust / exdevai verify）
tags: [verify, cache, worktree, go, vitest, rust, incremental, exdevai]
created: 2026-12-25
---

现象：多 worktree 并行开发或反复提交前跑全量测试套件时，即使只改动极少数文件，各语言门禁仍每次从头重跑全部测试，耗时动辄数分钟且白白消耗 CPU。

各语言常见踩坑与根因：
1. **Go 默认在门禁里写死 `go test -count=1 ./...`**：`-count=1` 会显式绕过 Go 内置的 `GOCACHE` 包级测试结果缓存，导致未改动的包也每次重跑单测。
2. **TypeScript / Vitest 开了 `--changed`，却依然每次全量跑所有测试**：常见元凶是 `vitest.config.*` 中的全局 `setupFiles` 统一 `import` 了全量注册入口或根 barrel（`index.ts`），导致任意文件变动都会经依赖图污染所有测试文件。
3. **Rust 配了 `sccache` 但 `cargo test` 仍慢**：`sccache`（`rustc-wrapper = "sccache"`）只缓存跨 worktree 的**编译产物**，不缓存单测二进制的**执行本身**，且默认 `cargo test` 进程调度粒度偏粗。

避坑做法：
- **跨 worktree 步骤输入指纹缓存（`exdevai verify`）**：在 `exdevai.toml` 的 `[verify.<target>]` 步骤里声明非空 POSIX glob `inputs = [...]`；门禁通过后将输入文件 SHA-256 指纹写入 `<git-common-dir>/exdevai/verify-cache.json`（主仓与所有 `git worktree` 共享），同一快照新拉 worktree 首跑即可 0ms 命中 `CACHED`；发版或需要强制重跑时执行 `exdevai verify <target> --full`（或 `EXDEVAI_VERIFY_FULL=1`）跳过缓存并优先跑 `full_cmd`。
- **Go 门禁**：日常 `cmd = "go test ./..."` 充分利用原生 `GOCACHE` 包级缓存，把 `go test -count=1 ./...` 放到 `full_cmd` 供 `--full` 强制全量验证。
- **TS / Vitest 门禁**：用 `changed_cmd = "npx vitest run --changed {{base_commit}} --passWithNoTests"`（`exdevai verify` 自动解析活跃工单 `base_commit` 并注入 `EXDEVAI_BASE_COMMIT`；无工单或 `--full` 自动回落 `cmd = "npx vitest run"`，且非对称缓存键保证增量通过绝不冒充主干全量通过）；同时保持 `setupFiles` 精简、避免测试文件通过巨型根 barrel 间接拉入全仓模块。
- **Rust 门禁**：`sccache` 负责跨 worktree 编译缓存，`inputs` 指纹负责无改动快照秒跳；如需进一步加速单测执行，可将 `cargo test` 替换为 `cargo nextest run`（`cargo-nextest` 并行进程级调度）。
