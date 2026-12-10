# handoffs/ —— 多 AI 协作工单区

Planner 只写 `ORDER`、维护 `AGENTS.md` / `spec/`；Worker 只在 `writable_paths` 内施工并填 `RECEIPT`。

## 状态流转与三段提交归属

`DRAFT → OPEN → IN_PROGRESS → PARTIAL_VERIFIED / READY_FOR_REVIEW / BLOCKED → CLOSED`

- **发单（`OPEN`）**：由 Planner / 人类提交 `handoffs/active/<id>.md`。
- **交卷 / 阻塞 / 部分验证**：推荐两步提交——Worker 先提交代码拿到真实 SHA 并在其上实跑门禁，再以仅含工单文件的收尾提交回填 `RECEIPT` 与新状态（避免 SHA 无法写入自身提交的矛盾）。
- **结单归档（`CLOSED` → `archive/`）**：由 Planner / 人类验收后提交（可用 `exdevai handoff close <id>`），活跃区清零。

## 两条铁律

1. `handoffs/active/` 绝不残留 `CLOSED` 工单，任意两张活跃工单的 `writable_paths` 必须互不相交。
2. 并行 Worker 必须在 `dev_temp/worktrees/<id>` 独立分支施工；共用分支交错提交使用 `--commits`。
