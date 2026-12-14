---
id: swiftpm-nested-agents-md-unhandled-warning
title: SwiftPM：target 目录里的非源码文件（如子目录 AGENTS.md）会报 unhandled file warning
tags: [swiftpm, swift, exdevai, agents-md, zero-warning]
created: 2026-12-11
---

现象：按 exdevai 分层把模块细则写成子目录 AGENTS.md（放在 Sources/<target>/Panel/AGENTS.md 这类位置）后，swift build 多出一条 warning：'xxx: found N file(s) which are unhandled; explicitly declare them as resources or exclude from the target'。编译本身通过，但零警告基线被破坏，exdevai check 对此无感（它只量 AGENTS.md 尺寸）。
根因：SwiftPM 会递归扫描 target 目录，凡不是已知源码扩展名、也没被声明为资源的文件都算 unhandled；.md 既不是源码也不是资源。声明成 resources 会把文档打进产物，不对。
避坑做法：在 Package.swift 的 target 上加 exclude，逐个列出这些文档（exclude 不支持 glob）；之后每在一个新的子目录新增 AGENTS.md / README 都要同步加进去，并把这条维护规则写进根 AGENTS.md。零警告门禁要放宽到匹配任何 'warning:'，不能只认 '.swift:行:列: warning:' ——SwiftPM 的清单类警告没有文件前缀。
