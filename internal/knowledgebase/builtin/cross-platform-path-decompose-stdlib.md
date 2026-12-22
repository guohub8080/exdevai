---
id: cross-platform-path-decompose-stdlib
title: 跨平台路径拆解与卷根判定同样必须用路径库（切勿因 no-manual-path-concat 只扫 I/O 入参就手写切分）
tags: [path, cross-platform, unc, windows, macos, linux, rust, typescript, pathe]
created: 2026-12-22
---

现象：AI 在拼接路径时用了 PathBuf::join / path.join，但在拆解父目录、取文件名、去尾斜杠、判卷根或 Windows UNC 共享根时手写了 rfind(['/', '\\'])、bytes[0] == b'\\' 或 TS 正则 replace(/[\\\\/]+$/, '')，导致 \\\\server\\share 等跨平台卷根被截断或正斜杠 UNC 漏判。
根因：exdevai 内置规则 no-manual-path-concat（go/py/rust/ts-path-stdlib）静态扫描聚焦于文件系统 I/O 调用首参的斜杠拼接，不会自动报错纯辅助函数内部的手写分隔符切片与正则替换；依赖 check 绿灯代替主动遵守路径库纪律就会漏网。
避坑做法：无论何种语言，宿主路径的「拼接 + 拆解 + 扩展名 + 卷根/UNC 前缀判定」全链路一律走标准库或成熟跨平台路径库——Rust 用 std::path::{Path, PathBuf, Component, Prefix}（Prefix::UNC / VerbatimUNC / Disk、has_root() && parent().is_none()），Node 用 node:path + node:url，浏览器/WebView TS 用 pathe（basename / dirname / extname / join）+ 标准 URL，Python 用 pathlib.Path，Go 用 path/filepath。
