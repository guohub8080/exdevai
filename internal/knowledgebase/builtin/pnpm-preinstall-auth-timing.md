---
id: pnpm-preinstall-auth-timing
title: pnpm preinstall 钩子晚于 fetch 阶段导致私有源认证 401
tags: [pnpm, ci, auth, preinstall]
created: 2026-12-11
---

现象：在 `package.json` 的 `preinstall` 钩子里把 CI 环境变量 token 写入 `~/.npmrc`，日志显示钩子跑了且 token 写入成功，但私有包依然 401，且 401 早于钩子输出。

根因：pnpm 的实际执行流水线为 `resolve → fetch（下载 tarball）→ link → 生命周期脚本（preinstall 等）`。`preinstall` 只早于脚本阶段，晚于私有包触发 401 的 fetch 阶段；且 pnpm 12 在 `pnpm run` 前还会自动检查依赖一致性。

避坑做法：
- 认证逻辑只能放在安装命令的显式前缀（如 `node scripts/ci-auth.mjs && pnpm install`）或 CI 平台先于包管理器运行的独立步骤中。
- 判断钩子是否够早用实证法：在钩子里打一行日志并与报错顺序比对。
