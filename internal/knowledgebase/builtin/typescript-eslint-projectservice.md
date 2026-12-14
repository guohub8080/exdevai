---
id: typescript-eslint-projectservice
title: typescript-eslint 的 projectService 认不出根 tsconfig 之外的文件——多份 tsconfig 改用 project 数组
tags: [eslint, typescript-eslint, tsconfig]
created: 2026-12-11
---

现象
typescript-eslint 配 `parserOptions.projectService: true` 时，不在根 tsconfig `include` 里的文件（playground 源码、`vite.config.ts`、`vitest.config.ts` 这类）lint 直接报 Parsing error：「was not found by the project service. Consider either including it in the tsconfig.json or including it in allowDefaultProject」。另建一份 `tsconfig.eslint.json` 把它们收进去，报错照旧——配置文件在，就是不被认。

根因
解析器（typescript-estree 的 useProgramFromProjectService）对每个文件调 TS 项目服务的 openClientFile，拿不到 configFileName 就抛这个错。实测只多放一份别的名字的 tsconfig 不会让项目服务加载它；具体的项目发现规则没有读源码确认。报错里建议的 allowDefaultProject 没有试。

避坑做法
- 工程里有多份 tsconfig 时，把 `projectService: true` 换成显式的 `project: ["./tsconfig.json", "./tsconfig.eslint.json"]`（`tsconfigRootDir` 照旧），实测每份配置里的文件都能被认领。
- 不想动 `pnpm typecheck` 的范围（比如 playground 本来不参与类型检查），就让 lint 专用的那份只收根配置没覆盖的文件，编译选项用 `extends` 继承。
- 改完核对覆盖面：被 lint 的文件数应当等于两份配置的文件数之和，不能只看「报错没了」。
