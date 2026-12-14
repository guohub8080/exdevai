---
id: pnpm-stale-corepack-shim
title: 切换 Node 版本管理器后旧 corepack shim 劫持 pnpm 并污染源文件
tags: [pnpm, corepack, fnm, node, path]
created: 2026-12-11
---

现象：用 fnm/nvm 升级或切换 Node 版本后，`pnpm dev` 首次运行提示自动往 `package.json` 添加 `packageManager: pnpm@12.x`，随后稳定崩在 `Cannot find module '.../.cache/node/corepack/v1/pnpm/.../pnpm.cjs'`，并污染 `pnpm-lock.yaml` 头部。

根因：fnm/nvm 按 Node 版本隔离全局包，新版本目录未装全局 pnpm 时，`PATH` 中较后的旧 Homebrew Cellar 目录里残留的 `corepack` shim 顺势顶到首位；shim 默认开启 auto-pin 改写源文件，随后因缓存未落地崩溃。

避坑做法：
- 包管理器异常第一动作跑 `which -a pnpm` 核查 `PATH` 全部同名入口，报错栈含 `corepack` 缓存路径即坐实被 shim 劫持。
- 先查 `node_modules/.modules.yaml` 的 `packageManager` 字段：若写入者未变，直接 `git restore package.json pnpm-lock.yaml` 无需重装依赖；对旧路径执行 `<old-bin>/corepack disable`，再在当前 Node 环境 `npm install -g pnpm@<version>`。
