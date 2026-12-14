---
id: svg-presentation-attr-css-var
title: SVG presentation attribute 写 CSS var() 会被静默丢弃
tags: [svg, css, react, gradient]
created: 2026-12-11
---

现象：在 React / HTML 里写 SVG 渐变或图形属性时（如 `<stop stopColor="var(--brand)" />`、`fill="var(--color)"`），元素退化成默认纯色或渐变整块消失，且控制台零报错；有时 DevTools computed style 看似有色，实际像素渲染仍是纯色。

根因：SVG 规范不允许在 presentation attribute 里直接使用 CSS `var()`（CSS 变量仅在 `style` 属性或样式表里合法），非法属性值会被浏览器静默丢弃。

避坑做法：
- SVG 元素消费 CSS 变量必须写进内联 `style`（如 `<stop style={{ stopColor: 'var(--brand)' }} />`）或直接传入具体色值（注意微信公众号编辑器会删除 HTML 上的 CSS 变量，仅 SVG 内联 `style` 保留）。
- 排查“渐变/颜色没渲染出来”时，优先查 presentation attribute 是否误写了 `var()`，再用像素采样而非仅看 DOM 属性验证。
