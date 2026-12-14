---
id: macos-zsh-builtin-log-trap
title: macOS 排障时 zsh 内建 log 静默拦截 log show 导致空输出
tags: [macos, zsh, log, debugging]
created: 2026-12-11
---

现象：在 macOS 终端或脚本里运行 `log show --predicate ... 2>/dev/null` 排查系统问题时，所有查询全部返回空，误以为系统统一日志没有记录。

根因：zsh 把 `log` 视为内建命令拦截（报 `zsh:log: too many arguments`），当 stderr 被重定向或忽略时完全静默失败，`/usr/bin/log` 从未被真正执行过。

避坑做法：
- macOS 查统一日志一律显式写绝对路径 `/usr/bin/log show ...`，并先跑一条短时间无谓词查询确认日志系统确实有输出再加过滤条件。
- 同类 macOS 系统排障附注：Electron 进程命令行里的 `ScreenCaptureKit`/`ReplayKit` 只是 Chromium 特性开关串，并非正在录屏；停止 root 级守护进程须用 `sudo launchctl bootout system/<label>` 而非 `pkill`。
