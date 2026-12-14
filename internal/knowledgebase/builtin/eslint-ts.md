---
id: eslint-ts
title: eslint 命令行内联规则量 TS 存量：静默零覆盖，结论会反过来
tags: [eslint, typescript, "排障"]
created: 2026-12-11
---

现象
想只开一条 `no-restricted-syntax` 规则量存量 TS 代码，用了 `eslint --no-config-lookup --parser @typescript-eslint/parser --rule '…' repo`。跑完只有 1 条命中，据此得出「这条规则没问题」的结论；换成完整配置再跑，同一条规则在 .ts 文件里有 93 条命中——前一次的结论是错的。

根因
不带配置文件时，ESLint（flat config，10.x 实测）默认只收 `**/*.js`、`**/*.mjs`、`**/*.cjs`；命令行的 `--parser` 只换解析器、不扩默认的文件范围。127 个 .ts / .tsx 文件一个都没被 lint，唯一的 1 条命中来自一个 .mjs。它不报错、不提示，静默零覆盖。

避坑做法
- 量 TS 存量别用「命令行内联规则」这条路；写一个最小配置文件，里面显式写 `files: ["**/*.{ts,tsx,mts,cts}"]`（预设那份配置里就是这一行在管范围）。
- 跑完先核覆盖面：结果里按扩展名数一下 lint 过的文件数（`--format json` 的数组长度），再信命中数。
- 另一个同族坑：flat config 的根路径是配置文件所在目录，配置放在仓库之外、对着仓库目录跑，会报文件「located outside of the base path」。配置要放在被扫目录的上一层之内。
