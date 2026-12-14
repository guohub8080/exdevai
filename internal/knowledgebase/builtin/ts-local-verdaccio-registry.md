---
id: ts-local-verdaccio-registry
title: TypeScript npm 包多仓发包规范：本地 Verdaccio（localhost:4873）替代 pnpm link（仅 TS 包，WebView 不适用）
tags: [typescript, package, pnpm, verdaccio, registry, publish, exdevai]
created: 2026-12-12
---

### 适用范围（严格边界）
仅适用于需要发布 npm 包的 **TypeScript 包开发仓**（接入 `exdevai init --preset ts-pkg` 或在 `exdevai.toml` 启用 `ts-pkg-verdaccio`）。WebView / Web 应用项目（如 Tauri `webview/`、前端站点仓）使用 `--preset ts` / `--preset rust,ts`，**不适用、不启用**本规则。

### 现象 / 痛点
多仓 TypeScript / React 共享包使用 pnpm link 联调时，包内 dist 对 react / react-dom / react-router 的导入会沿 realpath 解析到包仓自己的 node_modules，制造双实例（dev 不暴露，生产白屏/预渲染报 must be used within a data router），且 Vite 预打包缓存易陈旧、测不到真实 tarball（exports / files）。直接发私有 GitHub Packages 又受限于 pnpm 11/12 供应链 401 死锁与远端重发摩擦。

### 根因
符号链接绕过了真实包边界与 peerDependencies 单例解析；同时在 package.json 中写死 publishConfig.registry 会覆盖 CLI --registry，导致本地发布误打远端；在项目级 `.npmrc` 写死私有 `@scope:registry=` 会覆盖本机 `~/.npmrc` 路由。

### 标准规范（所有 TypeScript npm 包项目统一遵循）
1. 本地常驻 Verdaccio（127.0.0.1:4873，macOS LaunchAgent 托管），config.yaml 中自有私有 scope（如 @your-scope/*）不配置 uplink proxy（私有包名绝不外泄至 npmjs），本地认证用户具备 publish 与 unpublish 权限。
2. 路由与凭据仅写在本机 ~/.npmrc（0600，绝不提交进仓库）：@your-scope:registry=http://localhost:4873/ 与 //localhost:4873/:_authToken=<local-token>。pnpm-lock.yaml 仅记 integrity 哈希不写死 localhost，CI/远端切换 registry 零改动。
3. 包仓 package.json 不写死 publishConfig.registry，也不提交 `link:` 跨仓依赖；发包前过齐 lint / typecheck / test / npm pack --dry-run，再执行 pnpm publish --registry http://localhost:4873（由 prepack 自动构建 dist）。
4. 消费仓按精确版本号（如 0.1.0）正常 pnpm install，peer 依赖自然从消费仓 node_modules 单例解析，不再需要 pnpm link。
5. 隔离冒烟验证时若在仓库内 dev_temp/ 子目录测试安装，必须放一份独立 pnpm-workspace.yaml（packages: ["."]），防止 pnpm 向上命中父仓 workspace。
6. 机械把关（全按项目自选）：TS 包仓通过 `exdevai init --preset ts-pkg` 自动生成 `[project].conventions`、静态规则全集 `ts-pkg-verdaccio` 与 `[verify.pack]`；也可按需只勾 3 条原子规则（`ts-pkg-no-publish-registry` / `ts-pkg-no-npmrc-registry` / `ts-pkg-no-link`），用 `[rules.<name>]` 限定目录（混合仓跳过 `webview/**`），或追加 `ts-pkg-verdaccio-probe` 在本机实测 Verdaccio 存活与 `~/.npmrc`（CI 自动跳过）。
