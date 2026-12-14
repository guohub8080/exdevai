---
id: esquery-attribute-undefined-coercion
title: ESLint no-restricted-syntax / esquery 属性匹配 undefined 隐式字符串化误报
tags: [eslint, esquery, typescript, ast]
created: 2026-12-11
---

现象：ESLint `no-restricted-syntax` 配置了 `VariableDeclarator[init.name='undefined']` 或 `AssignmentExpression[right.name='undefined']` 后，普通声明与赋值（如 `const KEY = 'a'`、`state = { x }`、甚至 `const a = void 0`）全仓大面积误报。

根因：`esquery` 属性匹配会做字符串化比较 `"" + getPath(node, path) === "" + literal`。当目标子节点不是 `Identifier`（或为 `null`）时，`.name` 求值为 JS `undefined`，转成字符串恰好等于 `'undefined'` 导致误命中。

避坑做法：
- 在 `esquery` 里匹配任意 `*.name='undefined'` 前，必须先显式限定节点类型：`[init.type='Identifier'][init.name='undefined']`、`[right.type='Identifier'][right.name='undefined']`、`[value.type='Identifier'][value.name='undefined']`。
- 写完自定义 AST 选择器后，用真实 `@typescript-eslint/parser` + `esquery` 对 `Literal`、`ObjectExpression`、`void 0`、未初始化变量等反例做回归测试。
