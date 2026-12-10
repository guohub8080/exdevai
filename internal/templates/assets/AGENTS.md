# AGENTS.md

本文件是本仓库全部 AI 协作者（Planner / Worker / Reviewer）的共同宪法：只写必须遵守的硬约束，保持精简（行数与字节上限见 `exdevai.toml` 的 `[agents]`）。

## 1. 核心红线（任何 AI、任何情况下都不得违反）

- **严禁 `git push`** 以及任何向远程仓库推送的操作。
- **严禁往系统临时目录写持久文件**：探针、缓存、日志、临时工作树一律放仓库内已忽略的 `dev_temp/`；单元测试的临时目录用测试框架自带的机制（如 Go 的 `t.TempDir()`）。
- **不越界提交**：只显式 `git add <职责路径>`，严禁 `git add -A`；在分支上开发，不直接改动主干。
- **先读工单再动手**：只修改当前工单 `writable_paths` 之内的文件。

## 2. 协作协议：`handoffs/` 工单区

- Planner 只写工单的 `ORDER` 与本文件；Worker 只在工单 `writable_paths` 内施工，并填写 `RECEIPT`。
- 状态流转：`DRAFT → OPEN → IN_PROGRESS → PARTIAL_VERIFIED / READY_FOR_REVIEW / BLOCKED → CLOSED`。
- 多个 Worker 并行时必须使用各自独立的分支或工作树。细则见 `handoffs/README.md`。

## 3. exdevai：把以上规则变成退出码级的机械约束

| 时机 | 命令 | 作用 |
|---|---|---|
| 接手任务 | `exdevai handoff status` | 查看活跃工单及其写锁 |
| 提交前 | `exdevai check` | 工单格式、写锁不相交、本文件尺寸、`dev_temp` 守卫与已勾选的内置规则 |
| 改动后 | `exdevai scope` | 校验改动集合是否全部落在工单写锁内 |
| 交付前 | `exdevai verify <target>` | 执行 `exdevai.toml` 中定义的门禁步骤 |

退出码：`0` 通过；`1` 违规或门禁失败；`2` 用法或配置错误。已安装 Git Hooks 时，人类推送用 `EXDEVAI_ALLOW_PUSH=1 git push`。

## 4. 个人踩坑库 knowledgebase（可选）

遇到陌生报错先用 `exdevai knowledgebase index` / `exdevai knowledgebase search <关键词>` 查阅自己沉淀的经验卡；踩到跨项目通用的坑再用 `exdevai knowledgebase add` 投递。完整用法见 `exdevai skill print`。

## 5. 项目约定

在此补充本项目的构建、测试与目录约定。
