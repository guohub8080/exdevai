---
id: pnpm-private-registry-401
title: pnpm 11/12 供应链策略校验导致私有 registry 401 死锁
tags: [pnpm, npm, registry, ci, "401"]
created: 2026-12-11
---

现象：升级到 pnpm 11/12 后，CI 冷装私有 registry（如 GitHub Packages）依赖必报 `ERR_PNPM_FETCH_401` / `ERR_PNPM_META_FETCH_FAIL: No authorization header was set`，本地有缓存时无感。

根因：pnpm 11/12 默认开启供应链策略校验（`minimumReleaseAge`、`trustPolicy`），校验器拉取包元数据时不携带 `.npmrc` 凭据；即使在 `pnpm-workspace.yaml` 里配通配豁免、`minimumReleaseAge: 0` 或 `trustPolicy: 'off'` 也无法绕过。

避坑做法：
- 私有 registry 报 401 时，先用 `.npmrc` 里的同一 token 直接 `curl` 目标 packument，1 分钟切开「token 失效 vs 包管理器自身」。
- 使用私有 registry 的项目暂时排除 pnpm 11/12，锁定经过实测的 pnpm 10.x（如 `10.23.0`）。
- 升级包管理器大版本前，必须用隔离 `HOME` 实测「从私有 registry 冷装」，不能只测缓存构建与 typecheck。
