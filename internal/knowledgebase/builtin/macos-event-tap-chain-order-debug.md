---
id: macos-event-tap-chain-order-debug
title: macOS 全局鼠标手势突然失效：先用 CGGetEventTapList 从外部看 tap 是否 enabled、以及链上顺序
tags: [macos, cgeventtap, accessibility, debugging, gesture]
created: 2026-12-11
---

现象：自研的全局手势（event tap 拦右键 + 滚轮）运行多天后突然不触发，右键菜单等其它功能都正常；重启自己的进程又好了，过些天再犯。
根因：HID 级 event tap 的先后顺序等于创建顺序（后创建的插在链头）。另一款带 HID 主动 tap 的工具（本机是 BetterAndBetter）后启动就排到前面，它对右键同样是「吞掉真实按下/松开、没触发手势再合成重放」，后面的 tap 就再也看不到真实的按下，只能看到松开时合成的那一对——按「按下状态」判定的手势全部失效，而且没有任何报错。
避坑做法：
1. 不要只看自己的日志。日志里「tap disabled, re-enabled」这类自愈行如果是无条件打印的，不能证明恢复；CGEvent.tapEnable 的返回值和 CGEvent.tapIsEnabled 都要看。
2. 从外部取证：CGGetEventTapList 是公开 API、不需要任何权限，能列出全会话每个 tap 的 pid / 位置（HID 还是 session）/ 主动还是监听 / enabled / mask，列表顺序就是链顺序。先用它确认自己的 tap 是否 enabled、是否在处理事件（延迟数值会随用户输入变化）、前面站着谁、那个进程几点启动的（ps -o lstart）。
3. session 级 listen-only tap 在没有「输入监控」权限时能创建成功但收不到任何事件，零输出不是证据。
4. 依赖「头插位置」的正确性的功能，要么在别的 tap 出现在前面时重建自己的 tap，要么在文档里写明启动顺序要求。
