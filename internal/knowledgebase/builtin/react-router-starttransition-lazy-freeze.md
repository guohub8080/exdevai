---
id: react-router-starttransition-lazy-freeze
title: React Router v7_startTransition 扣住 React.lazy 跳转致页面无响应
tags: [react, react-router, suspense, lazy, starttransition]
created: 2026-12-11
---

现象：React Router v7 + `React.lazy` 站点在慢网（尤其是移动端）首次点击导航栏跳转大 chunk 路由时，导航栏收起后页面数秒毫无反应，不显示 `<Suspense>` fallback，随后突然整个跳过去；接入 `useNavigation()` 进度条同样 0 帧无信号。

根因：开启 `future: { v7_startTransition: true }` 后，路由跳转被包进 React `startTransition`——新树挂起时 React 刻意保留旧画面并扣住 Suspense fallback，等 chunk 加载完毕再一次性提交；且 `useNavigation()` 仅对 loader 或路由级 `lazy()` 产生 `loading` 状态，对元素级 `React.lazy` 无信号。

避坑做法：
- 明确要给用户即时切页反馈且采用元素级 `React.lazy` 的站点，显式关闭 `v7_startTransition: false`，使导航作为紧急更新立刻展示 `<Suspense fallback>`；或改用路由级 `lazy()` + loader 配合 `useNavigation()`。
- 诊断判据：慢网首访懒路由时 URL 变更耗时约等于 chunk 下载时长且 fallback 0 帧，即被 transition 扣住。
