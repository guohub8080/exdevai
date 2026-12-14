---
id: rust-multi-agent-build-tuning
title: 多 AI worktree 并行编译 Rust 的防卡死与缓存复用
tags: [rust, cargo, worktree, sccache, oom, exdevai]
created: 2026-12-11
---

现象：多 AI / 多 worktree 并行开发 Rust 项目时出现桌面卡死、OOM Swap 抖动，或各 worktree 反复冷编译与磁盘暴涨。

反直觉坑点：
1. **切勿把多个不同分支的 worktree 指向同一个 `CARGO_TARGET_DIR`**：分支间 `Cargo.lock` 与 feature 差异会引发指纹抖动、互相洗掉增量缓存并争抢 `.cargo-lock`。
2. **内存峰值比 CPU 核数更早把机器拖死**：`rustc` + 链接器 + debuginfo 吃光 RAM 触发 Swap；且在 macOS Apple Silicon 上单纯 `nice +10` 对 P 核抢占降权幅度有限。

避坑做法（不自动改宿主配置，向人类提出具体建议确认）：
- 保持各 worktree 独立 `target/`，用 `exdevai.toml` 的 `[verify.rust]` 开启 `lock = "rust-build"` + `lock_timeout` + `low_priority` + `timeout` 串行化，单测调试走 `exdevai verify rust -- cargo test ...`。
- 跨 worktree 复用依赖编译产物走全局 `sccache`（`~/.cargo/config.toml` 配 `[build] rustc-wrapper = "sccache"`）。
- `~/.cargo/config.toml` 按**内存优先于核数**兜底 `[build] jobs`（如 16GB 机设 `2~4`），项目 `[profile.dev.package."*"] debug = false` 压低链接内存与磁盘占用。
