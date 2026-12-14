---
id: node-ssr-globalthis-no-addeventlistener
title: Node SSR 预渲染下 globalThis 缺少 addEventListener 报错
tags: [node, ssr, react, globalthis, eventtarget]
created: 2026-12-11
---

现象：将 React 预渲染 / SSR 管线移植到含 `framer-motion` 等库的站点时，构建期 `renderToString` 整批报错 `target.addEventListener is not a function`。

根因：浏览器里 `globalThis === window` 实现了 `EventTarget`，但 Node 从 0.x 到最新版的 `globalThis` 本身从未挂载 `addEventListener` / `removeEventListener` / `dispatchEvent`（Node 15 起仅把 `EventTarget` 类全局化，且 `process` 走的是 `EventEmitter` 而非 `EventTarget`）。

避坑做法：
- Node SSR 垫片必须显式在 `globalThis` 补齐三个 noop 接口：`addEventListener`、`removeEventListener`、`dispatchEvent`（返回 `false`）。
- 跨仓库复用垫片/构建配置时做 diff 审查：源仓库缺某行可能是「暂未走到该代码路径」而非「不需要」。
