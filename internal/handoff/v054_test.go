package handoff

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
	"github.com/guohub8080/exdevai/internal/governance"
)

func TestDoctorHealthyAndAbandonedDetection(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	// 历史遗留文件中的占位不应触发 STUB_IN_DIFF（只查新增 diff）
	repo.Write(t, "legacy/old.rs", "pub fn legacy() { todo!() }\n")
	repo.Commit(t, "seed with legacy stub", ".gitignore", "legacy/old.rs")

	// 1) 空活跃工单的干净仓库：健康
	var out bytes.Buffer
	healthy, err := Doctor(repo.Root, DoctorOptions{}, &out)
	if err != nil || !healthy || !strings.Contains(out.String(), "[OK] handoff doctor 检查通过") {
		t.Fatalf("干净仓库 Doctor = (%v, %v)\n%s", healthy, err, out.String())
	}

	// 2) 签发并认领 w-001（worktree 隔离），刚认领且干净时健康（且忽略 legacy/old.rs）
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "w-001", Write: []string{"src/**"}}, o)
	})
	repo.Commit(t, "issue w-001", "handoffs/active/w-001.md")
	run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{Ref: "w-001", Owner: "ai-1", Worktree: true, Commit: true}, o)
	})

	out.Reset()
	healthy, err = Doctor(repo.Root, DoctorOptions{Now: time.Now().Add(5 * time.Minute)}, &out)
	if err != nil || !healthy {
		t.Fatalf("刚认领的健康 worktree 不应报错: (%v, %v)\n%s", healthy, err, out.String())
	}

	// 3) 模拟超过 2h 无活动（STALE）+ 新增 diff 含未实现占位（已提交 + 未跟踪）+ 豁免行 + 测试文件豁免
	wt1 := filepath.Join(repo.Root, "dev_temp", "worktrees", "w-001")
	if err := os.MkdirAll(filepath.Join(wt1, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	rsSrc := strings.Join([]string{
		"pub fn real_work() -> i32 { 42 }",
		"pub fn lazy() { todo!() }",
		"pub fn ok_stub() { todo!() } // exdevai:allow-stub",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(wt1, "src", "mod.rs"), []byte(rsSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "src", "helper_test.go"), []byte("package src\nfunc TestX() { panic(\"TODO\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitutil.AddPaths(wt1, "src/mod.rs", "src/helper_test.go"); err != nil {
		t.Fatal(err)
	}
	repo.Git(t, "-C", wt1, "commit", "-q", "-m", "half baked work")
	// 再加一个未跟踪的新 Go 文件含占位
	if err := os.WriteFile(filepath.Join(wt1, "src", "untracked.go"), []byte("package src\nfunc x() { panic(\"TODO: finish\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	healthy, err = Doctor(repo.Root, DoctorOptions{
		Stale: 2 * time.Hour,
		Now:   time.Now().Add(3 * time.Hour),
		JSON:  true,
	}, &out)
	if err != nil || healthy {
		t.Fatalf("僵死且含占位的 worktree 应不健康: (%v, %v)\n%s", healthy, err, out.String())
	}
	var report DoctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("Doctor --json 解析失败: %v\n%s", err, out.String())
	}
	if report.Healthy || report.TicketsChecked != 1 || report.WorktreesFound != 1 {
		t.Fatalf("DoctorReport 汇总不符: %+v", report)
	}
	codes := map[string]int{}
	for _, f := range report.Findings {
		codes[f.Code]++
		if f.Path == "legacy/old.rs" || f.Path == "src/helper_test.go" {
			t.Errorf("历史遗留或测试文件不应被误报: %+v", f)
		}
	}
	if codes["STALE"] != 1 || codes["STUB_IN_DIFF"] != 2 {
		t.Errorf("期望 STALE=1, STUB_IN_DIFF=2，实际 %v\n详细: %+v", codes, report.Findings)
	}

	// 4) 假交卷检测：READY_FOR_REVIEW + 未勾选 ORDER + PENDING 矩阵 + 零改动 + 脏工作区
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "fake-002", Write: []string{"docs/**"}}, o)
	})
	fakePath := "handoffs/active/fake-002.md"
	fakeContent := "---\nid: fake-002\nstatus: READY_FOR_REVIEW\nowner: ai-2\nbase_commit: " + repo.HEAD(t) + "\nplatforms_required:\n  - any\nwritable_paths:\n  - docs/**\n---\n\n## 1. ORDER\n\n- [ ] 尚未完成的交付项\n\n## 2. RECEIPT\n\n- **交付提交**：`deadbeef`\n\n| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |\n|---|---|---|---|---|\n| any | `<os>/<arch>` | `<sha>` | `rc=0` | PENDING |\n\n- **写锁自检**：`exdevai scope` → `rc=?`\n"
	repo.Write(t, fakePath, fakeContent)
	repo.Write(t, "docs/dirty.md", "uncommitted\n")

	out.Reset()
	healthy, err = Doctor(repo.Root, DoctorOptions{JSON: true}, &out)
	if err != nil || healthy {
		t.Fatalf("假交卷工单应被 doctor 检出: (%v, %v)\n%s", healthy, err, out.String())
	}
	var fakeReport DoctorReport
	if err := json.Unmarshal(out.Bytes(), &fakeReport); err != nil {
		t.Fatal(err)
	}
	fakeCodes := map[string]bool{}
	for _, f := range fakeReport.Findings {
		if f.Ticket == "fake-002" {
			fakeCodes[f.Code] = true
		}
	}
	for _, want := range []string{"DIRTY_READY", "UNCHECKED_ORDER", "RECEIPT_INCOMPLETE", "INVALID_COMMIT", "EMPTY_DELIVERY"} {
		if !fakeCodes[want] {
			t.Errorf("fake-002 缺少异常码 %s，实际 %v\n%+v", want, fakeCodes, fakeReport.Findings)
		}
	}
}

func TestAbortSingleTicketAndSafetyGuards(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")

	orderBody := "\n## 1. ORDER（绝不可改动）\n\n保留原文内容\n\n## 2. RECEIPT\n\n- **交付提交**：\n"
	rel := "handoffs/active/ab-001.md"
	repo.Write(t, rel, "---\nid: ab-001\nstatus: OPEN\nowner: unassigned\nbase_commit: "+repo.HEAD(t)+"\nwritable_paths:\n  - cmd/**\n---"+orderBody)
	repo.Commit(t, "issue ab-001", rel)

	// 认领并建 worktree + 制造未合入提交与脏改动
	run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{Ref: "ab-001", Owner: "ai-runaway", Worktree: true, Commit: true}, o)
	})
	wt := filepath.Join(repo.Root, "dev_temp", "worktrees", "ab-001")
	if err := os.MkdirAll(filepath.Join(wt, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "cmd", "wip.go"), []byte("package cmd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitutil.AddPaths(wt, "cmd/wip.go"); err != nil {
		t.Fatal(err)
	}
	repo.Git(t, "-C", wt, "commit", "-q", "-m", "unmerged wip")
	if err := os.WriteFile(filepath.Join(wt, "cmd", "dirty.go"), []byte("package cmd\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1) 在 worktree 目录内不能 abort 自己
	var out, errBuf bytes.Buffer
	if _, err := Abort(wt, AbortOptions{Ref: "ab-001", Force: true}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "不能在待移除的 worktree") {
		t.Errorf("在 worktree 内 abort 应报错，实际: %v", err)
	}

	// 2) 脏 worktree 未传 --force → 安全阻断（blocked=true），零副作用
	out.Reset()
	errBuf.Reset()
	blocked, err := Abort(repo.Root, AbortOptions{Ref: "ab-001"}, &out, &errBuf)
	if err != nil || !blocked || !strings.Contains(errBuf.String(), "[BLOCKED]") {
		t.Fatalf("脏 worktree 无 --force 应阻断: (blocked=%v, err=%v) err=%q", blocked, err, errBuf.String())
	}
	if _, serr := os.Stat(wt); serr != nil {
		t.Fatalf("被阻断时不应删除 worktree: %v", serr)
	}

	// 3) --dry-run 预演不改动磁盘与分支
	out.Reset()
	errBuf.Reset()
	blocked, err = Abort(repo.Root, AbortOptions{Ref: "ab-001", DeleteBranch: true, Force: true, DryRun: true}, &out, &errBuf)
	if err != nil || blocked || !strings.Contains(out.String(), "[DRY-RUN]") {
		t.Fatalf("--dry-run 应预演并成功: (blocked=%v, err=%v)\n%s\n%s", blocked, err, out.String(), errBuf.String())
	}
	if _, serr := os.Stat(wt); serr != nil {
		t.Fatalf("--dry-run 不得删除 worktree: %v", serr)
	}

	// 4) 清理脏文件后：带 --delete-branch 但无 --force → 因分支未合入而被阻断（且 worktree 未被半途删除）
	if err := os.Remove(filepath.Join(wt, "cmd", "dirty.go")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	blocked, err = Abort(repo.Root, AbortOptions{Ref: "ab-001", DeleteBranch: true}, &out, &errBuf)
	if err != nil || !blocked || !strings.Contains(errBuf.String(), "未合入主干") {
		t.Fatalf("未合入分支 --delete-branch 无 --force 应阻断: (blocked=%v, err=%v) err=%q", blocked, err, errBuf.String())
	}
	if _, serr := os.Stat(wt); serr != nil {
		t.Fatalf("前检阻断时不应移除 worktree: %v", serr)
	}

	// 5) 干净 worktree 不删分支：直接安全回收，分支保留并提示
	repo.Write(t, "main-advance.txt", "v2\n")
	newMainHead := repo.Commit(t, "advance main", "main-advance.txt")
	out.Reset()
	errBuf.Reset()
	blocked, err = Abort(repo.Root, AbortOptions{Ref: "ab-001"}, &out, &errBuf)
	if err != nil || blocked {
		t.Fatalf("干净 worktree 回收应成功: (blocked=%v, err=%v)\nout=%s\nerr=%s", blocked, err, out.String(), errBuf.String())
	}
	if _, serr := os.Stat(wt); !os.IsNotExist(serr) {
		t.Errorf("worktree 应已被移除: %v", serr)
	}
	if !strings.Contains(out.String(), "分支 work/ab-001 含未合入提交，已保留") {
		t.Errorf("应提示保留未合入分支:\n%s", out.String())
	}
	// 主仓工单复位为 OPEN / unassigned / 新 HEAD，且正文逐字节保留
	raw := repo.Read(t, rel)
	if !strings.HasSuffix(raw, orderBody) {
		t.Errorf("Abort 不得改动 ORDER/RECEIPT 正文:\n%q", raw)
	}
	tk, err := frontmatter.ReadTicket([]byte(raw))
	if err != nil || tk.Status != frontmatter.StatusOpen || tk.Owner != "unassigned" || tk.BaseCommit != newMainHead {
		t.Errorf("Abort 后 frontmatter 不符: (%+v, %v)", tk, err)
	}
	// 再次对已 OPEN 且无 worktree 的工单执行 abort → 报错
	if _, err := Abort(repo.Root, AbortOptions{Ref: "ab-001"}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), "无需回收") {
		t.Errorf("OPEN 无 worktree 再次 abort 应报错，实际: %v", err)
	}

	// 6) 用 --orphans --delete-branch --force 清理遗留的未合入 work/ab-001 分支（因为 ab-001 仍活跃，先 close 再清孤儿）
	run(t, func(o *bytes.Buffer) error { return Close(repo.Root, "ab-001", o) })
	out.Reset()
	errBuf.Reset()
	blocked, err = Abort(repo.Root, AbortOptions{Orphans: true, DeleteBranch: true}, &out, &errBuf)
	if err != nil || !blocked || !strings.Contains(errBuf.String(), "跳过未合入主干的孤儿分支: work/ab-001") {
		t.Fatalf("未合入孤儿分支无 --force 应阻断跳过: (blocked=%v, err=%v) err=%q", blocked, err, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	blocked, err = Abort(repo.Root, AbortOptions{Orphans: true, DeleteBranch: true, Force: true}, &out, &errBuf)
	if err != nil || blocked || !strings.Contains(out.String(), "已删除孤儿分支: work/ab-001") {
		t.Fatalf("--orphans --delete-branch --force 应删除孤儿分支: (blocked=%v, err=%v) out=%q err=%q", blocked, err, out.String(), errBuf.String())
	}
}

func TestAbortOrphansWorktreesAndPrunable(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")

	for _, id := range []string{"o-clean", "o-dirty", "o-gone"} {
		run(t, func(o *bytes.Buffer) error {
			return New(repo.Root, NewOptions{ID: id, Write: []string{id + "/**"}}, o)
		})
	}
	repo.Commit(t, "issue 3 tickets", "handoffs/active/o-clean.md", "handoffs/active/o-dirty.md", "handoffs/active/o-gone.md")

	for _, id := range []string{"o-clean", "o-dirty", "o-gone"} {
		run(t, func(o *bytes.Buffer) error {
			return Claim(repo.Root, ClaimOptions{Ref: id, Worktree: true}, o)
		})
	}
	// 给 o-clean 不做提交（与主干一致，已合入）并还原工单改动以保持干净
	cleanWT := filepath.Join(repo.Root, "dev_temp", "worktrees", "o-clean")
	repo.Git(t, "-C", cleanWT, "checkout", "--", "handoffs/active/o-clean.md")
	// o-dirty 保持脏工作区
	dirtyWT := filepath.Join(repo.Root, "dev_temp", "worktrees", "o-dirty")
	if err := os.WriteFile(filepath.Join(dirtyWT, "untracked.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// o-gone 手动 rm -rf 模拟残缺 prunable worktree
	goneWT := filepath.Join(repo.Root, "dev_temp", "worktrees", "o-gone")
	if err := os.RemoveAll(goneWT); err != nil {
		t.Fatal(err)
	}
	// 把三张工单全归档，并故意在主仓留一条失效绑定
	for _, id := range []string{"o-clean", "o-dirty", "o-gone"} {
		run(t, func(o *bytes.Buffer) error { return Close(repo.Root, id, o) })
	}
	if _, err := governance.BindTicket(repo.Root, "ghost-999"); err != nil {
		t.Fatal(err)
	}

	// doctor 应同时检出 ORPHAN_WORKTREE、PRUNABLE_WORKTREE、ORPHAN_BRANCH、ORPHAN_BINDING
	var docOut bytes.Buffer
	healthy, err := Doctor(repo.Root, DoctorOptions{JSON: true}, &docOut)
	if err != nil || healthy {
		t.Fatalf("应检出孤儿残留: (%v, %v)\n%s", healthy, err, docOut.String())
	}
	var doc DoctorReport
	if err := json.Unmarshal(docOut.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	foundCodes := map[string]bool{}
	for _, f := range doc.Findings {
		foundCodes[f.Code] = true
	}
	for _, want := range []string{"ORPHAN_WORKTREE", "PRUNABLE_WORKTREE", "ORPHAN_BRANCH", "ORPHAN_BINDING"} {
		if !foundCodes[want] {
			t.Errorf("doctor 缺少 %s，实际 %v", want, foundCodes)
		}
	}

	// 首次 --orphans --delete-branch（无 --force）：清理干净的 o-clean、prune o-gone、清主仓绑定，但保护脏 o-dirty
	var out, errBuf bytes.Buffer
	blocked, err := Abort(repo.Root, AbortOptions{Orphans: true, DeleteBranch: true}, &out, &errBuf)
	if err != nil || !blocked {
		t.Fatalf("含脏孤儿时应部分清理并返回 blocked=true: (%v, %v)\nout=%s\nerr=%s", blocked, err, out.String(), errBuf.String())
	}
	if _, serr := os.Stat(cleanWT); !os.IsNotExist(serr) {
		t.Errorf("干净孤儿 worktree 应已清理: %v", serr)
	}
	if _, serr := os.Stat(dirtyWT); serr != nil {
		t.Errorf("脏孤儿 worktree 未传 --force 不得删除: %v", serr)
	}

	// 加 --force 完成全部清扫后，doctor 100% 通过
	out.Reset()
	errBuf.Reset()
	blocked, err = Abort(repo.Root, AbortOptions{Orphans: true, DeleteBranch: true, Force: true}, &out, &errBuf)
	if err != nil || blocked {
		t.Fatalf("--orphans --delete-branch --force 应全部清净: (%v, %v)\nout=%s\nerr=%s", blocked, err, out.String(), errBuf.String())
	}
	docOut.Reset()
	if healthy, err := Doctor(repo.Root, DoctorOptions{}, &docOut); err != nil || !healthy {
		t.Fatalf("清扫后 doctor 应全绿: (%v, %v)\n%s", healthy, err, docOut.String())
	}
}

func TestStatusJSONAndHealthColumn(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")

	// 空工单 --json 输出合法空数组
	var out bytes.Buffer
	if err := StatusWithOptions(repo.Root, StatusOptions{JSON: true}, &out); err != nil {
		t.Fatal(err)
	}
	var empty StatusReport
	if err := json.Unmarshal(out.Bytes(), &empty); err != nil || empty.Tickets == nil || len(empty.Tickets) != 0 {
		t.Fatalf("空工单 JSON 不符: (%+v, %v)\n%s", empty, err, out.String())
	}

	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "st-001", Write: []string{"cmd/**"}}, o)
	})
	repo.Commit(t, "issue st-001", "handoffs/active/st-001.md")
	run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{Ref: "st-001", Owner: "w1", Worktree: true, Commit: true}, o)
	})
	wt := filepath.Join(repo.Root, "dev_temp", "worktrees", "st-001")
	if err := os.WriteFile(filepath.Join(wt, "dirty.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	future := time.Now().Add(3 * time.Hour)
	out.Reset()
	if err := StatusWithOptions(repo.Root, StatusOptions{JSON: true, Stale: 2 * time.Hour, Now: future}, &out); err != nil {
		t.Fatal(err)
	}
	var rep StatusReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || len(rep.Tickets) != 1 {
		t.Fatalf("Status JSON 不符: (%+v, %v)\n%s", rep, err, out.String())
	}
	tk := rep.Tickets[0]
	if tk.ID != "st-001" || tk.Status != "IN_PROGRESS" || tk.Owner != "w1" ||
		tk.Worktree != "dev_temp/worktrees/st-001" || tk.Branch != "work/st-001" ||
		!tk.Dirty || tk.Ahead != 1 || !tk.Stale {
		t.Errorf("StatusTicket 字段不符: %+v", tk)
	}

	// 表格模式带关联 worktree / STALE 时追加 health 列
	out.Reset()
	if err := StatusWithOptions(repo.Root, StatusOptions{Stale: 2 * time.Hour, Now: future}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| id | status | owner | platforms | writable_paths | health |", "STALE(", "dev_temp/worktrees/st-001 (+1,dirty)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("表格输出应包含 %q:\n%s", want, out.String())
		}
	}
}

func TestNextParallelBatchAndConflicts(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")

	// 已归档的前置单
	repo.Write(t, "handoffs/archive/done-000.md", "---\nid: done-000\nstatus: CLOSED\nowner: p\nbase_commit: "+repo.HEAD(t)+"\nwritable_paths:\n  - seed/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")

	// 进行中工单（通过 worktree 认领，主仓仍 OPEN 但 next 必须识别其正在进行中！）
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "a-busy", Write: []string{"cmd/**"}}, o)
	})
	// 两张可并行就绪的 OPEN 工单
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "b-ready-1", Write: []string{"pkg/a/**"}, Depends: []string{"done-000"}}, o)
	})
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "c-ready-2", Write: []string{"pkg/b/**"}}, o)
	})
	// 与进行中工单写锁冲突
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "d-conflict-busy", Write: []string{"cmd/sub/**"}}, o)
	})
	// 与本批已选 b-ready-1 写锁冲突
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "e-conflict-batch", Write: []string{"pkg/a/x.go"}}, o)
	})
	// 等待前置依赖
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "f-waiting", Write: []string{"pkg/c/**"}, Depends: []string{"b-ready-1"}}, o)
	})
	// 前置依赖已满足的 DRAFT（应出现在 unlockable_drafts）
	repo.Write(t, "handoffs/active/g-draft.md", "---\nid: g-draft\nstatus: DRAFT\nowner: unassigned\nbase_commit: "+repo.HEAD(t)+"\ndepends_on:\n  - done-000\nwritable_paths:\n  - pkg/d/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")

	repo.Commit(t, "issue tickets",
		"handoffs/archive/done-000.md",
		"handoffs/active/a-busy.md", "handoffs/active/b-ready-1.md", "handoffs/active/c-ready-2.md",
		"handoffs/active/d-conflict-busy.md", "handoffs/active/e-conflict-batch.md",
		"handoffs/active/f-waiting.md", "handoffs/active/g-draft.md",
	)
	run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{Ref: "a-busy", Owner: "w0", Worktree: true, Commit: true}, o)
	})

	var out bytes.Buffer
	if err := Next(repo.Root, NextOptions{JSON: true}, &out); err != nil {
		t.Fatalf("Next --json 失败: %v", err)
	}
	var rep NextReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("Next JSON 解析失败: %v\n%s", err, out.String())
	}
	idsOf := func(ts []NextTicket) []string {
		ids := make([]string, len(ts))
		for i, x := range ts {
			ids[i] = x.ID
		}
		return ids
	}
	if !reflect.DeepEqual(idsOf(rep.Runnable), []string{"b-ready-1", "c-ready-2"}) {
		t.Errorf("Runnable = %v, 期望 [b-ready-1 c-ready-2]", idsOf(rep.Runnable))
	}
	if !reflect.DeepEqual(idsOf(rep.Busy), []string{"a-busy"}) {
		t.Errorf("Busy = %v, 期望 [a-busy]", idsOf(rep.Busy))
	}
	if !reflect.DeepEqual(idsOf(rep.Waiting), []string{"f-waiting"}) {
		t.Errorf("Waiting = %v, 期望 [f-waiting]", idsOf(rep.Waiting))
	}
	if !reflect.DeepEqual(idsOf(rep.Conflicting), []string{"d-conflict-busy", "e-conflict-batch"}) {
		t.Errorf("Conflicting = %v, 期望 [d-conflict-busy e-conflict-batch]", idsOf(rep.Conflicting))
	}
	if !reflect.DeepEqual(idsOf(rep.UnlockableDrafts), []string{"g-draft"}) {
		t.Errorf("UnlockableDrafts = %v, 期望 [g-draft]", idsOf(rep.UnlockableDrafts))
	}

	// 人类可读输出同样包含认领命令与各分组提示
	out.Reset()
	if err := Next(repo.Root, NextOptions{}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"exdevai handoff claim b-ready-1 --worktree --commit",
		"exdevai handoff claim c-ready-2 --worktree --commit",
		"等待前置依赖: f-waiting",
		"写锁暂不可并行: d-conflict-busy",
		"写锁暂不可并行: e-conflict-batch",
		"g-draft",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("Next 文本输出缺少 %q:\n%s", want, out.String())
		}
	}
}

func TestCloseUnlockDependents(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	head1 := repo.Commit(t, "seed", ".gitignore")

	writeDraft := func(id string, write, deps []string) {
		var b strings.Builder
		b.WriteString("---\nid: " + id + "\nstatus: DRAFT\nowner: unassigned\nbase_commit: " + head1 + "\ndepends_on:\n")
		for _, d := range deps {
			b.WriteString("  - " + d + "\n")
		}
		b.WriteString("writable_paths:\n")
		for _, w := range write {
			b.WriteString("  - " + w + "\n")
		}
		b.WriteString("---\n\n## 1. ORDER\n\n保留\n\n## 2. RECEIPT\n\n")
		repo.Write(t, "handoffs/active/"+id+".md", b.String())
	}

	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "up-1", Write: []string{"up1/**"}}, o)
	})
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "up-2", Write: []string{"up2/**"}}, o)
	})
	writeDraft("d-1-unlock", []string{"pkg/a/**"}, []string{"up-1"})
	writeDraft("d-2-conflict", []string{"pkg/a/sub/**"}, []string{"up-1"}) // 与 d-1-unlock 写锁相交，不得同时解锁
	writeDraft("d-3-multi", []string{"pkg/b/**"}, []string{"up-1", "up-2"})

	repo.Write(t, "up1/done.txt", "ok\n")
	head2 := repo.Commit(t, "merge up-1", "up1/done.txt")

	out := run(t, func(o *bytes.Buffer) error {
		return CloseWithOptions(repo.Root, "up-1", CloseOptions{UnlockDependents: true, RefreshDependents: true}, o)
	})
	for _, want := range []string{
		"[OK] 已自动解锁下游工单: handoffs/active/d-1-unlock.md（DRAFT → OPEN，base_commit: " + head2 + "）",
		"d-2-conflict 前置依赖已就绪，但写锁与活跃工单 d-1-unlock 相交",
		"d-3-multi 仍有未就绪依赖",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Close --unlock-dependents 输出缺少 %q:\n%s", want, out)
		}
	}

	// 验证最终状态与 exdevai check 100% 通过（不破坏写锁不相交不变量）
	tk1, _ := frontmatter.LoadTicket(repo.Abs("handoffs/active/d-1-unlock.md"))
	tk2, _ := frontmatter.LoadTicket(repo.Abs("handoffs/active/d-2-conflict.md"))
	tk3, _ := frontmatter.LoadTicket(repo.Abs("handoffs/active/d-3-multi.md"))
	if tk1.Status != frontmatter.StatusOpen || tk1.BaseCommit != head2 {
		t.Errorf("d-1-unlock 应解锁为 OPEN 且刷新 base_commit: %+v", tk1)
	}
	if tk2.Status != frontmatter.StatusDraft {
		t.Errorf("d-2-conflict 写锁冲突应保持 DRAFT，实际 %s", tk2.Status)
	}
	if tk3.Status != frontmatter.StatusDraft || tk3.BaseCommit != head2 {
		t.Errorf("d-3-multi 仍有未就绪依赖应保持 DRAFT（同时 --refresh-dependents 刷新 base）: %+v", tk3)
	}
	cfg := config.Default()
	var checkOut bytes.Buffer
	if ok, err := governance.Check(governance.Options{Root: repo.Root, Cfg: &cfg, Out: &checkOut, ErrW: &checkOut}); err != nil || !ok {
		t.Fatalf("自动解锁后 exdevai check 必须通过: (%v, %v)\n%s", ok, err, checkOut.String())
	}

	// 关闭 up-2 后，d-3-multi 所有依赖清零，自动翻为 OPEN
	out2 := run(t, func(o *bytes.Buffer) error {
		return CloseWithOptions(repo.Root, "up-2", CloseOptions{UnlockDependents: true}, o)
	})
	if !strings.Contains(out2, "[OK] 已自动解锁下游工单: handoffs/active/d-3-multi.md（DRAFT → OPEN") {
		t.Errorf("关闭 up-2 后应自动解锁 d-3-multi:\n%s", out2)
	}
	if tk3After, _ := frontmatter.LoadTicket(repo.Abs("handoffs/active/d-3-multi.md")); tk3After.Status != frontmatter.StatusOpen {
		t.Errorf("d-3-multi 应变为 OPEN，实际 %s", tk3After.Status)
	}
}
