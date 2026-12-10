---
id: core-003-oss-github-onboarding
status: READY_FOR_REVIEW
owner: go-worker
base_commit: 7acc548
platforms_required:
  - macos
writable_paths:
  - cmd/**
  - internal/**
  - skills/**
  - .github/**
  - LICENSE
  - README.md
readonly_specs:
  - AGENTS.md
  - spec/README.md
  - handoffs/README.md
---

## 1. ORDER（仅 Planner / 人类可写，Worker 只读）

### 目标

将 `exdevai` 打磨为标准 GitHub 开源形态，彻底解决“陌生项目 / 陌生机器上的 AI 怎么第一时间发现并学会使用 `exdevai`”的问题：
1. 在仓库标准对外路径发布 `skills/exdevai/SKILL.md`（供 `npx skills add guohub8080/exdevai` 等外部安装器直接发现），并与内置 `SKILL.md` 机械守卫逐字节一致；
2. 增强 `exdevai init` 支持 `--skill`、`--agents`、`--all`（让任意接入项目 1 条命令自带项目级 Skill 与 `AGENTS.md` 骨架）；
3. 补齐开源标配：`LICENSE`（MIT）、`.github/workflows/ci.yml`（macOS / Linux / Windows 三端矩阵 CI），以及清晰易读的开源首页 `README.md`；将 `Version` 升至 `0.2.1`。

### 明确不做（Non-goals）

- **不引入任何外部 Go 依赖**（`go.mod` 保持零 `require`，无 `go.sum`）。
- **严禁出现 `kb` 简拼**（沿用全称 `knowledgebase` 与 `TestKnowledgebaseNeverAbbreviated` 守卫）。
- **不修改 `AGENTS.md`、`spec/**`、`exdevai.toml`、`go.mod`、`handoffs/README.md`、`handoffs/TEMPLATE.md`**。
- **严禁 `git push`**；严禁往 `/tmp` 写持久文件；单元测试隔离在 `t.TempDir()` 与假 `HOME`。

### 具体规格（完整细则见 `spec/README.md` 第四节第 1、9 项）

1. **标准开源对外 Skill：`skills/exdevai/SKILL.md`**
   - 将 `internal/templates/assets/skill/SKILL.md` 逐字节同步到仓库顶层 `skills/exdevai/SKILL.md`（`skills/exdevai/` 内**只放纯 Markdown，不放任何 `.go` 文件**，防止 `npx skills add` 把源码文件复制进用户 `~/.agents/skills/`）。
   - 在 `internal/templates/skill_test.go` 增加单元测试 `TestEmbeddedSkillMatchesPublishedSkill`：断言 `skills/exdevai/SKILL.md` 与内置 `SkillMD()` 逐字节完全一致（防止未来漂移）。
2. **增强 `exdevai init`：`--skill` / `--agents` / `--all`**
   - `--skill`：幂等将内置 `SKILL.md` 写入目标仓库的 `.agents/skills/exdevai/SKILL.md`（已存在且未传 `--force` 时跳过并打印 `[INFO]`）。
   - `--agents`：新增内置模板 `internal/templates/assets/AGENTS.md`（≤ 45 行通用极简骨架，说明核心红线、`handoffs/` 工单协议、`exdevai check/scope/verify/knowledgebase` 入口），幂等写入目标仓库根 `AGENTS.md`（已存在且未传 `--force` 时跳过，绝不覆盖老项目宪法）。
   - `--all`：等价于同时开启 `--hooks --skill --agents`（不自动修改 git config，激活钩子仍需显式 `--activate-hooks`）。
   - 补齐 `internal/templates/templates_test.go` 与 `cmd/exdevai` CLI 测试，验证 `--skill`、`--agents`、`--all`、幂等跳过、`--force` 覆盖，以及用生成的 `AGENTS.md` 跑 `exdevai check` 100% 通过！
3. **开源标准文件与三端 CI**
   - `LICENSE`：标准 MIT License（Copyright (c) 2026 guohub8080）。
   - `.github/workflows/ci.yml`：触发 `push`（`main` / `dev/**`）与 `pull_request`，`strategy.matrix.os: [ubuntu-latest, macos-latest, windows-latest]`，使用 `actions/checkout@v4` + `actions/setup-go@v5`（Go `1.23`），运行 `go vet ./...`、`go test -count=1 ./...`、`go run ./cmd/exdevai check`。
   - 更新 `README.md`（控制在 ≤ 150 行）：顶部清晰呈现「30 秒上手三步（装二进制 → 装 Skill：`exdevai skill install` 或 `npx skills add guohub8080/exdevai` → 任意项目接入：`exdevai init --all --activate-hooks`）」、解释三层 AI 自动发现机制（本机全局 Skill / 随仓 `.agents/skills/` + `AGENTS.md` / Git Hooks 硬兜底），并同步 `init` 新选项速查。
   - `cmd/exdevai/main.go` 中 `Version` 升至 `0.2.1`（更新对应测试）。

### 验收门禁（两步交卷：先提交代码，实跑全部门禁，再单独提交回填 RECEIPT）

1. `go vet ./...` → **rc=0**
2. `go test -count=1 ./...` → **rc=0**（含 `TestEmbeddedSkillMatchesPublishedSkill`、`TestKnowledgebaseNeverAbbreviated` 与新增 `init` 用例）
3. 跨平台交叉编译（产物放 `dev_temp/`，验证后清理）：
   - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**
   - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**
4. 自举验收：
   - `go run ./cmd/exdevai check` → **rc=0**（6/6）
   - `go run ./cmd/exdevai verify go` → **rc=0**
   - `go run ./cmd/exdevai scope handoffs/active/core-003-oss-github-onboarding.md` → **rc=0**
5. 显式 `git add` 提交代码（提交 A）→ 实跑上述门禁 → 回填 `RECEIPT` 与 `status: READY_FOR_REVIEW` 单独提交（提交 B）→ 清理 `dev_temp/`，确认 `git status -sb` 干净、严禁 `git push`。

### 决策边界

- 若发现 `skills/exdevai/SKILL.md` 或 `.github/workflows/ci.yml` 与现有内置规则（如 `no-tmp-hardcode`）产生意外误报，立即停手置 `status: BLOCKED` 或在 `RECEIPT` 说明原因；严禁私改只读文件或放宽规则。

## 2. RECEIPT（仅 Worker 填报）

- **交付提交**：`a9233bb`（`feat(core-003-oss-github-onboarding)`，仅含白名单 `cmd/**`、`internal/**`、`skills/**`、`.github/**`、`LICENSE`、`README.md` 共 15 个文件，+601 / −47；`go.mod` 未动、无 `go.sum`，零 `require`；`AGENTS.md`、`spec/**`、`exdevai.toml`、`handoffs/README.md`、`handoffs/TEMPLATE.md` 相对 `base_commit` 零差异）
  - 说明：沿用两步提交——先提交代码，在其上实跑验收，再用**仅含本工单文件**的提交回填本 RECEIPT。验收 commit 一律以 `a9233bb` 为准。
- **跨平台验收矩阵**：

| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |
|---|---|---|---|---|
| macos | `[env] os=darwin/arm64 git=a9233bb`，go1.27.3 darwin/arm64 | a9233bb | rc=0（vet / test / 交叉编译 ×2 / check 6/6 / verify go / scope，工单 7 条门禁全 0） | PASS |

- **交叉编译结果**（产物放 `dev_temp/`，验证退出码后已清理）：
  - `GOOS=windows GOARCH=amd64 go build -o dev_temp/exdevai.exe ./cmd/exdevai` → **rc=0**（`PE32+ executable (console) x86-64, for MS Windows`）
  - `GOOS=linux GOARCH=amd64 go build -o dev_temp/exdevai-linux ./cmd/exdevai` → **rc=0**（静态链接的 `ELF 64-bit LSB executable, x86-64`）
  - 只验证了编译通过；按指示未在 Windows / Linux 上运行任何测试或二进制（见待裁决第 1 条）。
- **自举验收与写锁自检**（在 `a9233bb` 上针对本仓库实跑；每条命令的输出重定向到文件、以 `$?` 单独回显，未经管道吞码；门禁脚本 `dev_temp/probes/gates.sh`，测完随 `dev_temp/` 清理）：
  - `go vet ./...` → **rc=0**
  - `go test -count=1 ./...` → **rc=0**（12 个包 `ok`，`gitutiltest` 无测试文件；全仓 152 个顶层 `Test` 函数，本单新增 9 个，含 `TestEmbeddedSkillMatchesPublishedSkill`、`TestKnowledgebaseNeverAbbreviated` 与新增的 `init` 用例）
  - `go run ./cmd/exdevai check` → **rc=0**（`[OK] exdevai check 通过 (6/6)`；第 6 项为 `已启用 3 条内置规则并全部通过: git-lf, no-tracked-bin, no-tmp-hardcode`——新增的 `skills/exdevai/SKILL.md` 与 `.github/workflows/ci.yml` 没有触发任何误报）
  - `go run ./cmd/exdevai verify go` → **rc=0**（`go vet ./...` + `go test -count=1 ./...`，印章 `[env] os=darwin/arm64 git=a9233bb`）
  - `go run ./cmd/exdevai scope handoffs/active/core-003-oss-github-onboarding.md` → **rc=0**（16 个变更路径 = 15 个白名单文件 + 本工单，均落在写锁内）
  - 精确退出码：`check` / `verify go` / `scope` 另用编到 `dev_temp/` 的二进制各复跑一遍 → 均 **rc=0**（`check`、`scope` 的输出与 `go run` 形式逐字节一致，`verify` 只有耗时数字不同）；`exdevai version` → `exdevai 0.2.1 darwin/arm64`
  - 置 `READY_FOR_REVIEW` 后复跑（此时第 2 项矩阵校验真正生效）：`check`、`scope` → 均 **rc=0**
  - 端到端探针（非门禁，仅佐证 README 上手三步可用；沙箱全部在 `dev_temp/probes/` 内，`HOME` 指向假目录、`PATH` 指向沙箱里的 `exdevai` 副本，未触碰宿主 `~/.agents`，未执行任何 `git push`）：`skill install` 写出的 `SKILL.md` 与仓库对外的 `skills/exdevai/SKILL.md` 逐字节一致；全新仓库照 README 第 3 步原样执行——`init --all --activate-hooks` → `check` 5/5 → 经已激活的 `pre-commit` 提交脚手架 rc=0 → `handoff new` rc=0；重跑 `init` 全部 `已存在，跳过`。老仓库场景：已有的 `AGENTS.md` 被跳过且一字未改，按显式路径提交脚手架后，无关改动仍留在工作区。
- **待裁决 / 阻塞项**：无阻塞；未改动任何白名单外文件；内置规则无误报。以下是工单或 spec 没写明、与字面不同、或本单无法在本地验证的地方，按“简单清晰、文档写明”落地，请裁决是否写回 spec：

  1. **Windows / Linux 两条 CI 腿没有做过运行验证**（按指示不折腾 Docker、不下载 Go 1.23 工具链、不在本机模拟 Windows / Linux）。本机门禁全部在 macOS + `go1.27.3` 上完成，而 CI 用的是 Go `1.23`：Go 版本差异与平台差异都只有首次真实 CI 运行才能确认。提交前做了一轮有界的静态排查，只改了确定无法在 Windows 通过的 5 处测试断言（不改被测代码，不放宽任何断言）：
     - 3 处 POSIX 权限位断言加 `runtime.GOOS != "windows"` 守卫（Windows 上可写文件恒报 0666，没有 Unix 权限位）：`internal/templates/skill_test.go`（0644）、`internal/templates/templates_test.go` 的 `TestInitGitignoreAppend`（0600）、`internal/knowledgebase/knowledgebase_test.go`（0644）；
     - 2 个按 POSIX shell 语法写步骤的 `verify` 测试在 Windows 上跳过：`TestEnvStampAndSteps`、`TestStepFailureStopsAndPropagatesCode`（Windows 上 `verify` 走 `cmd /C`，参数拆分仍由 `TestSplitWindowsArgs` 覆盖）。
     - 仍可能残留、但未验证的一处：`TestEmbeddedSkillMatchesPublishedSkill` 直接读磁盘上的 `skills/exdevai/SKILL.md`，与运行时 LF 规范化后的内置资产比对。Windows runner 上检出是否为 LF 取决于 `.gitattributes`（本仓 `* text=auto eol=lf`，理论上即 LF）；若被检出成 CRLF，这条测试会失败。
  2. **README 上手第 3 步比工单多了一步“提交脚手架”**。工单与本单初稿都是 `init --all --activate-hooks` 之后直接 `handoff new`；端到端探针发现全新仓库里这样走，`handoff new` 会 **rc=2**（`无法读取 HEAD 的短 SHA … 须是已有提交的 Git 仓库`——工单的 `base_commit` 取自 `HEAD`）。已在两条命令之间补上一行按显式路径 `git add` 并提交，照新稿原样执行全链路 rc=0。若要保持工单的三步字面形态，另一条路是让 `handoff new` 在没有 `HEAD` 时回退或给出面向新仓库的提示，那属于行为变更，本单没有做。
  3. **README 第 2 步的 `npx skills add` 写成了 `-g` 形式**（工单与 spec 的字面是 `npx skills add guohub8080/exdevai`）。vercel-labs/skills 的文档写明 `add` 默认装进**当前项目**、`-g` 才装到用户目录、`-y` 跳过确认；README 这一步要表达的是全局安装，故写作 `npx skills add -g guohub8080/exdevai`，并注明“去掉 `-g` 只装进当前项目”。外部安装器的扫描目录与交互细节以其文档为准，本单没有实际执行 `npx`（需联网拉取 npm 包，不在门禁内）。
  4. **`Skill()` 更名为 `SkillMD()`**（工单第 1 条的措辞是 `SkillMD()`；导出标识符变更，全部调用点同步，旧名已无残留）。
  5. **`AGENTS.md` 模板的行数口径**：工单写 ≤ 45 行，spec 写 ≤ 50 行；按更严的 45 行落地（实际 35 行 / 2212 字节，LF）。它同时受本仓 `check` 第 4 项的子目录上限约束（100 行 / 8192 字节）：模板路径 `internal/templates/assets/AGENTS.md` 不在默认 `skip_dirs` 内，实测把它撑到 105 行即报 `[FAIL] AGENTS.md 超限`（rc=1，已还原）。今后改模板须同时满足这两个上限。
  6. **模板路径带来一个结构事实**（路径由工单指定，照办）：`internal/templates/assets/AGENTS.md` 是本仓库里的一份嵌套 `AGENTS.md`。部分 AI 工具会把“当前目录及其祖先”的 `AGENTS.md` 都当作指令加载，在 `internal/` 下工作时可能把这份“给新项目用的宪法模板”误当成本仓规则。若介意，可改名为 `AGENTS.md.tmpl` 之类（需同步改 `AgentsMD()` 与 spec、工单里的路径，第 5 条的约束也随之消失）。
  7. **CI 配置在工单最小要求之外的附加项**：`permissions: contents: read`（最小权限）、`timeout-minutes: 20`、`fail-fast: false`（三端各自跑完）、`setup-go` 的 `cache: false`（零依赖、无下载可缓存）。工作流文件做过结构校验，校验中抓出并修正了一处缩进错误（`contents: read` 没有缩进到 `permissions:` 之下，会被解析成两个顶层键而被 GitHub 拒绝）。
  8. **一个既有的接入尖角，本单没有改行为，只在 README 的 Git Hooks 一节补了一句提示**：老项目已有的 `AGENTS.md` 若超限，`init --all --activate-hooks` 本身 rc=0，但此后每次提交都会被 `pre-commit` 拦下（实测 200 行宪法 → `[FAIL] AGENTS.md 超限（行数 200 > 180）`，rc=1）。是否让 `init --activate-hooks` 在激活前先跑一次 `check` 并给出警告，属于行为变更，留给 Planner 决定。
- **建议上游同步的规则或 Spec 变更**：
  1. spec 第四节第 2 项的 `--agents` 写“≤50 行”，工单写“≤ 45 行”，建议统一成实际采用的那个；并注明该模板同时受仓库自身 `check` 的子目录上限（100 行 / 8192 字节）约束。
  2. spec 与工单里的上手三步建议把“提交脚手架”写成正式一步（或让 `handoff new` 在没有 `HEAD` 时给出面向新仓库的提示），见待裁决第 2 条。
  3. spec 里作为示例的 `npx skills add guohub8080/exdevai` 建议注明 `-g`（全局）与 `-y`（免交互）的语义，避免读者按字面得到项目级安装，见待裁决第 3 条。
  4. spec 可补一句 CI 的定位：三端只跑 `go vet` / `go test` / `exdevai check`，不跑 `verify` 与 `scope`（`main` 上没有活跃工单，`scope` 会失败）；两条交叉编译目前只在工单门禁里手工跑，后续可加进 CI 的 ubuntu 腿。
  5. 建议把“测试中的 POSIX 权限位断言与 shell 步骤在 Windows 上跳过”记为既定做法，后续新增测试沿用，免得三端 CI 反复踩同一类问题。
  6. 两条既有行为的观察（本单未改）：其一，`check` 第 3 项把 `OPEN` 工单也算作参与写锁的活跃工单，而 `hook pre-commit` 在只有 `OPEN` 工单时会打印 `无 IN_PROGRESS 活跃工单…跳过暂存区写锁校验`——两处口径不同，若是有意为之，建议在 spec 里写明；其二，沿用上一单的观察，`check` 的矩阵校验不核对验收 commit 是否等于交付提交，本仓库也仍未配置 `.githooks/` 与 `core.hooksPath`，提交不经过 `hook pre-commit`。
