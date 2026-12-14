---
id: zsh-status-readonly-builtin
title: zsh 脚本里 status 是只读内建变量，不能当普通变量存退出码
tags: [zsh, shell, exit-code, pipeline]
created: 2026-12-11
---

现象：zsh 脚本写 status=$? 或 status=${pipestatus[1]}，运行到该行直接报 'read-only variable: status' 并中断；用 sh 跑同一脚本却正常，容易误以为环境问题。
根因：zsh 把 status 作为内建特殊参数（等价 $?），不允许赋值；bash 没有这个限制，所以 shebang 是 #!/bin/zsh 的脚本才会踩。
避坑做法：退出码变量换名（rc / build_rc）；管道取真实退出码用 zsh 的 ${pipestatus[1]}（1 起下标）或 bash 的 ${PIPESTATUS[0]}（0 起下标），两者不要混。门禁脚本写完先故意制造一次失败，确认它真的会红。
