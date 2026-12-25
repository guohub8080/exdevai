---
id: core-015-incremental-verify-and-presets
status: CLOSED
owner: exdevai-neon
base_commit: 4b32c3e
platforms_required:
  - any
writable_paths:
  - cmd/exdevai/**
  - internal/gitutil/**
  - internal/config/**
  - internal/governance/**
  - internal/verify/**
  - internal/templates/**
  - internal/knowledgebase/builtin/**
  - skills/**
  - README.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - exdevai.toml
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

将 `exdevai` 升级至 **`v0.5.6`**：落地跨 worktree 共享的原生门禁步骤输入指纹缓存（`inputs` + `<git-common-dir>/exdevai/verify-cache.json`）、全量开关（`--full` / `EXDEVAI_VERIFY_FULL=1`）、活跃工单 `base_commit` 自动解析与增量命令切换（`changed_cmd` + `{{base_commit}}` / `full_cmd` / `EXDEVAI_BASE_COMMIT`），并全面升级内置语言预设（`--preset go|rust|py|ts|ts-pkg` 与 `assets/exdevai.toml`）开箱支持增量测试与跨 worktree 秒级跳过。

### 施工清单（全部勾完再置 `READY_FOR_REVIEW`）

- [x] **1. `internal/gitutil` 扩展公共 Git 目录与候选输入文件采集**：
  - 新增 `GitCommonDir(root string) (string, error)`：调用 `git -C <root> rev-parse --git-common-dir`，将相对路径按 `root` 解析为 `filepath.Clean` 绝对路径（主工作树与任意 `git worktree` 均指向同一个公共 `.git` 目录）。
  - 新增 `CandidateInputFiles(root string) ([]string, error)`：调用 `git -C <root> ls-files -z --cached --others --exclude-standard`，解析 NUL 分隔路径，统一 `ToPOSIX`、去重并按字典序排序返回（覆盖已跟踪文件与未被 `.gitignore` 忽略的新增未跟踪文件，自动排除 `target/`、`node_modules/`、`dev_temp/` 等忽略目录）。
  - 在 `internal/gitutil/gitutil_test.go` 补充主工作树 + 次级 `git worktree` 共用 `GitCommonDir`、以及 `CandidateInputFiles` 覆盖已跟踪/未跟踪/已忽略/已删工作区文件的单元测试。

- [x] **2. `internal/config` 扩展 `Step` 的 `inputs`、`changed_cmd`、`full_cmd` 解析与严格校验**：
  - `config.Step` 新增字段：`ChangedCmd string`、`FullCmd string`、`Inputs []string`。
  - 在 `buildStep` 中支持键 `"changed_cmd"`、`"full_cmd"`、`"inputs"`（更新未知键报错提示为 `仅支持 cmd、changed_cmd、full_cmd、inputs、dir、os 与 timeout`）：
    - `changed_cmd` / `full_cmd`：须为非空（`strings.TrimSpace != ""`）字符串（若写了该键但为空白字符串则按带行号配置错误报错；不启用请省略该键）。
    - 占位符安全防呆：`cmd` 与 `full_cmd` **严禁**包含 `{{base_commit}}`（若包含则返回带行号配置错误，提示无活跃工单或 `--full` 时无基线提交，增量占位符请写在 `changed_cmd` 中）；仅 `changed_cmd` 允许包含 `{{base_commit}}`。
    - `inputs`：须为**非空**字符串数组，每项通过 `glob.Compile` 校验（空数组 `inputs = []` 或含非法 glob 均返回带行号的明确错误 -> `exit 2`）。
  - 在 `internal/config/config_test.go` 补充正常解析测试及全部反例（空 `inputs`、非法 glob、空 `changed_cmd`/`full_cmd`、`cmd`/`full_cmd` 误写 `{{base_commit}}`）。

- [x] **3. `internal/governance` 新增非阻塞基线提交解析 `ResolveVerifyBaseCommit`**：
  - 新增 `ResolveVerifyBaseCommit(root, envTicket string) string`：按优先级尝试取活跃工单的 `base_commit`：
    1. `envTicket`（非空时通过 `ResolveTicket` 加载；若失败静默返回 `""`）；
    2. 当前工作树 `<git-dir>/exdevai_ticket` 绑定的活跃工单（对应 `handoffs/active/<id>.md` 存在且 `Status` 为 `IN_PROGRESS` / `PARTIAL_VERIFIED` / `READY_FOR_REVIEW`）；
    3. `handoffs/active/` 下**唯一一张** `IN_PROGRESS` 工单（0 张或多于 1 张均静默返回 `""`，绝不向 `verify` 抛多单错误）。
  - 取到 `base_commit` 后校验 `gitutil.IsValidSHA(base)` 且 `gitutil.CommitExists(root, base)` 为 `true`，通过则返回 `strings.TrimSpace(base)`，否则返回 `""`。
  - 在 `internal/governance` 补充对应单测。

- [x] **4. `internal/verify` 实现跨 worktree 步骤指纹缓存、`--full`、`changed_cmd`/`full_cmd` 与环境变量注入**：
  - 保留原有 `Run(root, cfg, target, out, errW)` 与 `RunExec(...)` 签名完全兼容，新增 `Options{Full bool, EnvTicket string}` 及 `RunWithOptions(root string, cfg *config.Config, target string, opts Options, out, errW io.Writer) (int, error)`（`Run` 转发至 `RunWithOptions`）。
  - **全量判定**：`full := opts.Full || isTruthyEnv(os.Getenv("EXDEVAI_VERIFY_FULL")) || isTruthyEnv(target.Env["EXDEVAI_VERIFY_FULL"])`（`"1"` 或忽略大小写的 `"true"`）。
  - **基线提交解析**：优先级 `target.Env["EXDEVAI_BASE_COMMIT"]` > `os.Getenv("EXDEVAI_BASE_COMMIT")`（均须 `gitutil.IsValidSHA` 且 `gitutil.CommitExists(root, sha)`）> `governance.ResolveVerifyBaseCommit(root, opts.EnvTicket)`。
  - **步骤有效命令选择**（仅对配置表 `steps` 生效，`RunExec` 单条临时命令不变）：
    - `full == true`：若 `st.FullCmd != ""` 则选用 `st.FullCmd`（标记为全量命令 `isIncremental=false`），否则选用 `st.Cmd`（`isIncremental=false`）；
    - `full == false`：若 `st.ChangedCmd != ""` 且 `baseCommit != ""`，将 `st.ChangedCmd` 中的 `{{base_commit}}` 全部替换为 `baseCommit` 并选用之（`isIncremental=true`）；否则选用 `st.Cmd`（`isIncremental=false`）。
  - **子进程环境变量注入**：
    - 当 `baseCommit != ""` 且 `target.Env` 未显式设置 `EXDEVAI_BASE_COMMIT` 时，向步骤子进程注入 `EXDEVAI_BASE_COMMIT=<baseCommit>`；
    - 当 `full == true` 且 `target.Env` 未显式设置 `EXDEVAI_VERIFY_FULL` 时，向步骤子进程注入 `EXDEVAI_VERIFY_FULL=1`。
    - 注意：不要改动首行 `[env] os=<goos>/<goarch> git=<sha>` 格式，也不要污染无活跃设置时的 `[INFO] 资源保护:` 原有输出断言（既有单测严格校验这两行）。
  - **跨 worktree 共享缓存（`internal/verify/cache.go`）**：
    - 环境变量常量 `VerifyCacheDirEnv = "EXDEVAI_VERIFY_CACHE_DIR"`；未设置时缓存目录为 `<gitutil.GitCommonDir(root)>/exdevai`，缓存文件 `verify-cache.json`，并发锁文件 `verify-cache.lock`（复用本包跨平台 `tryFileLock` / `unlockFile`，短退避等锁，绝不永久死锁）。
    - 单次 `verify` 运行最多调用一次 `gitutil.CandidateInputFiles(root)` 懒加载候选文件列表；计算单步 `inputsDigest`（SHA-256 hex）覆盖：
      - 固定 schema 版本 `"exdevai-verify-cache-v1"`、`goos`、`runtime.GOARCH`、归一化 `st.Dir`、`target.Env` 键值（按 `k` 排序）、`target.PrependPath`、归一化 `st.Inputs` 模式数组；
      - 所有命中 `glob.MatchAny(compiledInputs, rel)` 的候选文件（按 `rel` 字典序）：`os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))`：
        - 文件不存在（已跟踪但在工作区被删）：写入 `"M:" + rel`；
        - 符号链接（`mode & os.ModeSymlink != 0`）：`os.Readlink` 目标文本写入 `"L:" + rel + "->" + linkTarget`；
        - 普通文件：流式 `io.Copy` 计算文件字节 SHA-256 写入 `"F:" + rel + ":" + fileSHA256`（统一标准库 `filepath.Join` 拼路径，严禁手拼 `/` 触发 `go-path-stdlib`）。
    - **非对称完备键设计**：
      - 全量键 `fullKey = sha256("full\x00" + fullRefCmd + "\x00" + inputsDigest)`（其中 `fullRefCmd` 固定取 `st.Cmd`；若 `full && st.FullCmd != ""` 执行通过，既写 `st.Cmd` 对应的 `fullKey`，若 `st.FullCmd != st.Cmd` 也可同时写 `st.FullCmd` 键，确保后续普通运行 `st.Cmd` 直接命中！）；
      - 增量键（仅 `isIncremental == true` 时）：`incKey = sha256("inc\x00" + effectiveCmd + "\x00" + baseCommit + "\x00" + inputsDigest)`；
      - 查缓存（仅当 `!full && len(st.Inputs) > 0`）：
        - `isIncremental == false`：命中条件为 `cache.has(fullKey)`；
        - `isIncremental == true`：命中条件为 `cache.has(fullKey) || cache.has(incKey)`（主干或 `--full` 已跑绿同一快照时，新 worktree 的 `changed_cmd` 直接 0ms 命中；而 `incKey` 绝不满足非增量 `fullKey` 查询！）；
      - 命中时打印：`==> [<序号>. <effective_cmd>] CACHED (<formatDuration(elapsed)>)` 并跳过执行（保持步骤序号，注意先做 `os` 过滤再查缓存）；
      - 未命中时正常校验 `stepDir` 并执行：仅当 `res.code == 0 && len(st.Inputs) > 0` 时写入对应键（`isIncremental` 写 `incKey`，否则写 `fullKey`）；同目录写临时文件再原子改名（Windows 若 `os.Rename` 目标已存在先 `os.Remove` 再 `os.Rename`），按 `UpdatedAt` 保留最近 `512` 条记录；任何缓存读写失败或 JSON 损坏一律静默降级为未命中，绝不阻断门禁运行。
  - 在 `internal/verify/verify_test.go`（或新建 `internal/verify/cache_test.go`）编写完备单测：
    1. 未改动二次运行命中 `CACHED`、改动匹配文件失配重跑、改动未匹配文件仍命中 `CACHED`、新增未跟踪文件失配重跑、删除已跟踪文件失配重跑；
    2. **真实双 `git worktree` 共享测试**：主工作树跑绿后，`git worktree add` 拉出新 worktree 首跑直接命中 `CACHED`（0 次子进程执行）！
    3. **非对称完备性测试**：活跃工单下 `changed_cmd`（含 `{{base_commit}}` 与 `$EXDEVAI_BASE_COMMIT`）跑绿后同工单二次运行命中 `CACHED`，但移除工单回到主干（切回 `cmd`）时**不会**误命中，必须真跑一次 `cmd`；反之主干 `cmd`（或 `--full` `full_cmd`）跑绿后，新工单 `changed_cmd` 直接命中 `CACHED`；
    4. `--full` 与 `EXDEVAI_VERIFY_FULL=1` 强制跳过缓存、优先执行 `full_cmd`、注入 `EXDEVAI_VERIFY_FULL=1`，且通过后刷新缓存；失败步骤（`rc != 0`）绝不写缓存。

- [x] **5. 升级内置语言预设（`internal/templates/presets.go` & `internal/templates/assets/exdevai.toml`）**：
  - `PresetGo` 与 `internal/templates/assets/exdevai.toml` 的 `[verify.go]`：
    ```toml
    [verify.go]
    # 默认启用跨 worktree 输入指纹缓存与 Go 原生 GOCACHE 包级增量测试缓存；传 `exdevai verify go --full` 强制跑 -count=1 全量测试
    steps = [
      { cmd = "go vet ./...", inputs = ["go.mod", "go.sum", "**/*.go"] },
      { cmd = "go test ./...", full_cmd = "go test -count=1 ./...", inputs = ["go.mod", "go.sum", "**/*.go", "**/testdata/**"] },
    ]
    ```
    （注意保留 `internal/templates/assets/exdevai.toml` 前 16 行的 `# rules = [` 锚点行不变，确保 `TOMLForPreset` 正常替换！）
  - `PresetRust` 的 `[verify.rust]`：
    - 为 `cargo clippy --all-targets -- -D warnings` 配置 `inputs = ["Cargo.toml", "Cargo.lock", "rust-toolchain*", ".cargo/**", "**/Cargo.toml", "**/build.rs", "**/*.rs", "**/src/**", "**/tests/**", "**/benches/**", "**/examples/**"]`；
    - 为 `cargo test` 配置 `inputs = ["Cargo.toml", "Cargo.lock", "rust-toolchain*", ".cargo/**", "**/Cargo.toml", "**/build.rs", "**/*.rs", "**/src/**", "**/tests/**", "**/benches/**", "**/examples/**", "**/testdata/**", "**/fixtures/**"]`；
    - 在注释中附上 `cargo-nextest` 增量提示（`# 如已安装 cargo-nextest 可将 cargo test 换为 cargo nextest run`）。
  - `PresetTS` 与 `PresetTSPkg` 的 `[verify.ts]`：
    - 保持默认 2 条启用步骤的 `cmd` 不变（`npx eslint .` 与 `npx tsc --noEmit`，兼容现有测试），分别为其加上精准 `inputs`：
      - `eslint`: `inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "eslint.config.*", "tsconfig*.json", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs"]`
      - `tsc`: `inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "tsconfig*.json", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts"]`
    - 在 `[verify.ts]` 注释中提供一行开箱可取消注释的 Vitest 原生增量测试步骤：
      `# { cmd = "npx vitest run", changed_cmd = "npx vitest run --changed {{base_commit}} --passWithNoTests", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "tsconfig*.json", "vitest.config.*", "vite.config.*", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs"] },`
  - `PresetPy` 的 `[verify.py]`：
    - 为 `pytest` 配置 `inputs = ["pyproject.toml", "setup.py", "setup.cfg", "pytest.ini", "tox.ini", "uv.lock", "poetry.lock", "requirements*.txt", "**/*.py", "**/testdata/**", "**/fixtures/**"]`。
  - 更新 `internal/templates/templates_test.go` 校验全部预设生成的 TOML 可正常被 `config.Parse` 解析且各语言默认步骤已携带非空 `Inputs`（Go 含 `FullCmd: "go test -count=1 ./..."`）。

- [x] **6. CLI 入口、版本号 `0.5.6`、内置经验卡、`SKILL.md` 与 `README.md` 同步**：
  - `cmd/exdevai/main.go`：
    - `const Version = "0.5.6"`；
    - `cmdVerify` 支持 `--full` 布尔选项（`exdevai verify <target> [--full] [--dir <subdir>] [-- <cmd> [args...]]`），传入 `verify.Options{Full: flagOn(values, "full"), EnvTicket: c.envTicket}`；
    - 同步更新 `usageText` 与 `commandUsage["verify"]`（包含 `--full`、`EXDEVAI_VERIFY_FULL`、`EXDEVAI_BASE_COMMIT`、`EXDEVAI_VERIFY_CACHE_DIR` 说明）；
    - 更新 `cmd/exdevai/v021_test.go` 中的版本号断言为 `"0.5.6"` 并补充 `verify -h` / `verify --full` CLI 端到端测试。
  - 新增内置共享经验卡 `internal/knowledgebase/builtin/polyglot-incremental-verify-and-test-cache.md`（LF 行尾，合法 frontmatter `id` / `title` / `tags` / `created: 2026-12-25`，总结 Go `GOCACHE` 勿默认加 `-count=1`、Vitest `--changed {{base_commit}}` 及全局 barrel `setupFiles` 污染坑、Rust `sccache` 只省编译不省单测执行 + `cargo-nextest`、以及 `exdevai verify` 跨 worktree `inputs` 指纹缓存用法；**严禁出现 `kb` 简拼和任何个人 GitHub 用户名**）。
  - 同步更新 `internal/templates/assets/skill/SKILL.md` 与 `skills/exdevai/SKILL.md`（两者**必须逐字节完全一致**，总行数严格 **≤ 60 行**，保留 `TestSkillAsset` 要求的全部关键字，补充 `verify <target> [--full]` 与 `inputs` / `changed_cmd` / `full_cmd` 指引）。
  - 同步更新 `README.md`（`verify` 子命令速查、`inputs` / `changed_cmd` / `full_cmd` 与环境变量说明；**严禁出现 `kb` 简拼**，保持 `TestKnowledgebaseNeverAbbreviated` 100% 通过）。

### 明确不做（Non-goals）

- 不引入任何第三方 Go 依赖（`go.mod` 保持零外部依赖）。
- 不修改 `AGENTS.md`、`spec/README.md` 或仓库根自举配置 `exdevai.toml`。
- **绝对禁止执行 `git push`**，绝对禁止向 `/tmp` 或 `/private/tmp` 写任何持久文件（交叉编译临时产物放 `dev_temp/` 并在测试/验证后保持工作区干净）。

### 验收门禁

- `go vet ./... && go test -count=1 ./...` → rc=0
- `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai && GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai && GOOS=darwin GOARCH=arm64 go build -o dev_temp/exdevai-darwin ./cmd/exdevai` → rc=0
- `go run ./cmd/exdevai check` → rc=0
- `go run ./cmd/exdevai scope handoffs/active/core-015-incremental-verify-and-presets.md` → rc=0

### 决策边界

- 若发现 `spec/README.md` 内部矛盾或需改白名单外文件，立即停手置 `status: BLOCKED` 并在下方 `RECEIPT` 写明等裁决。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`2cafe08`
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| any | `linux/amd64` | `2cafe08` | `rc=0`（`go vet ./... && go test -count=1 ./...` 14/14 包全绿 + win/linux/darwin 三端交叉编译通过 + `exdevai check` 6/6） | PASS |

- **写锁自检**：`exdevai scope` → `rc=0`（19/19 变更路径全部落在 `writable_paths` 与工单自身内）
- **待裁决 / 阻塞项**：无
- **建议上游同步的规则或 Spec 变更**：无（可选在后续版本自举更新本仓根 `exdevai.toml` 的 `[verify.go]` 为 `go test ./...` + `full_cmd = "go test -count=1 ./..."` + `inputs`，以对齐最新默认预设）
