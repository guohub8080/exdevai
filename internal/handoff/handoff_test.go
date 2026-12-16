package handoff

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
	"github.com/guohub8080/exdevai/internal/governance"
	"github.com/guohub8080/exdevai/internal/hooks"
	"github.com/guohub8080/exdevai/internal/templates"
)

func run(t *testing.T, fn func(out *bytes.Buffer) error) string {
	t.Helper()
	var out bytes.Buffer
	if err := fn(&out); err != nil {
		t.Fatalf("意外失败: %v\n输出:\n%s", err, out.String())
	}
	return out.String()
}

func mustFail(t *testing.T, fn func(out *bytes.Buffer) error) error {
	t.Helper()
	var out bytes.Buffer
	err := fn(&out)
	if err == nil {
		t.Fatalf("期望报错，实际成功:\n%s", out.String())
	}
	return err
}

func TestStatus(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	if got := run(t, func(o *bytes.Buffer) error { return Status(repo.Root, o) }); got != "[INFO] 无活跃工单\n" {
		t.Errorf("无工单时输出 = %q", got)
	}
	repo.Write(t, "handoffs/active/.hidden.md", "junk")
	repo.Write(t, "handoffs/active/b-second.md", "---\nid: b-second\nstatus: PARTIAL_VERIFIED\nowner: rust-worker\nbase_commit: abc1234\nplatforms_required:\n  - macos\n  - windows\nwritable_paths:\n  - src/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	repo.Write(t, "handoffs/active/a-first.md", "---\nid: a-first\nstatus: IN_PROGRESS\nowner: go-worker\nbase_commit: abc1234\nwritable_paths:\n  - cmd/**\n  - README.md\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	got := run(t, func(o *bytes.Buffer) error { return Status(repo.Root, o) })
	want := `| id | status | owner | platforms | writable_paths |
|---|---|---|---|---|
| a-first | IN_PROGRESS | go-worker | any | cmd/**, README.md |
| b-second | PARTIAL_VERIFIED | rust-worker | macos,windows | src/** |
`
	if got != want {
		t.Errorf("Status 输出不符:\n got: %s\nwant: %s", got, want)
	}
	// 无法解析的工单：报错而非静默忽略
	repo.Write(t, "handoffs/active/broken.md", "not a ticket\n")
	if err := mustFail(t, func(o *bytes.Buffer) error { return Status(repo.Root, o) }); !strings.Contains(err.Error(), "broken.md") {
		t.Errorf("错误应指明损坏的工单: %v", err)
	}
}

func TestNew(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "seed.txt", "seed\n")
	head := repo.Commit(t, "seed", ".gitignore", "seed.txt")

	got := run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "core-002-packs", Owner: "go-worker", Platforms: []string{"macos", "windows"}, Write: []string{"internal/**", "cmd/**"}}, o)
	})
	if !strings.Contains(got, "[OK] 已创建工单: handoffs/active/core-002-packs.md") || !strings.Contains(got, "base_commit: "+head) {
		t.Errorf("输出不符: %q", got)
	}
	tk, err := frontmatter.LoadTicket(filepath.Join(repo.Root, "handoffs", "active", "core-002-packs.md"))
	if err != nil {
		t.Fatalf("生成的工单无法解析: %v", err)
	}
	if tk.ID != "core-002-packs" || tk.Status != frontmatter.StatusOpen || tk.Owner != "go-worker" || tk.BaseCommit != head {
		t.Errorf("frontmatter 不符: %+v", tk)
	}
	if !reflect.DeepEqual(tk.Platforms, []string{"macos", "windows"}) || !reflect.DeepEqual(tk.WritablePaths, []string{"internal/**", "cmd/**"}) {
		t.Errorf("列表字段不符: %q %q", tk.Platforms, tk.WritablePaths)
	}
	if len(tk.Missing()) != 0 || !tk.HasHeading("ORDER") || !tk.HasHeading("RECEIPT") {
		t.Errorf("生成的工单应通过格式校验: missing=%q", tk.Missing())
	}
	// 模板中的其他键原样保留；RECEIPT 矩阵按必验平台展开
	content := repo.Read(t, "handoffs/active/core-002-packs.md")
	for _, key := range []string{"readonly_specs:", "  - AGENTS.md", "  - spec/README.md"} {
		if !strings.Contains(content, key) {
			t.Errorf("应保留模板键 %q:\n%s", key, content)
		}
	}
	body := tk.Meta.Body()
	wantBody := "| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |\n|---|---|---|---|---|\n| macos |  |  |  | PENDING |\n| windows |  |  |  | PENDING |\n"
	if !strings.Contains(body, wantBody) {
		t.Errorf("验收矩阵应按平台展开:\n%s", body)
	}
	if body == mustReadTemplate(t).Meta.Body() {
		t.Error("正文应替换模板的示例矩阵行")
	}

	// 默认值：owner / platforms / write
	run(t, func(o *bytes.Buffer) error { return New(repo.Root, NewOptions{ID: "doc-001-default"}, o) })
	tk, err = frontmatter.LoadTicket(filepath.Join(repo.Root, "handoffs", "active", "doc-001-default.md"))
	if err != nil {
		t.Fatal(err)
	}
	if tk.Owner != "unassigned" || !reflect.DeepEqual(tk.Platforms, []string{"any"}) || !reflect.DeepEqual(tk.WritablePaths, []string{"internal/**"}) {
		t.Errorf("默认值不符: %+v", tk)
	}
	if body := tk.Meta.Body(); !strings.Contains(body, "| any |  |  |  | PENDING |\n") || strings.Contains(body, "| macos |") {
		t.Errorf("any 的矩阵应只有一行 any:\n%s", body)
	}

	// 已存在 → 报错且不覆盖
	err = mustFail(t, func(o *bytes.Buffer) error { return New(repo.Root, NewOptions{ID: "core-002-packs.md"}, o) })
	if !strings.Contains(err.Error(), "工单已存在") {
		t.Errorf("应报工单已存在: %v", err)
	}
	if got := repo.Read(t, "handoffs/active/core-002-packs.md"); got != content {
		t.Error("已存在的工单不应被覆盖")
	}
	// 非法 id / 平台 / glob
	for name, o := range map[string]NewOptions{
		"空 id":      {ID: "  "},
		"路径穿越":      {ID: "../evil"},
		"含分隔符":      {ID: "a/b"},
		"以点开头":      {ID: ".hidden"},
		"模板保留名":     {ID: "TEMPLATE"},
		"any 与其他并列": {ID: "x-1", Platforms: []string{"any", "macos"}},
		"非法平台名":     {ID: "x-2", Platforms: []string{"mac os"}},
		"非法 glob":   {ID: "x-3", Write: []string{"cmd/"}},
	} {
		if err := mustFail(t, func(out *bytes.Buffer) error { return New(repo.Root, o, out) }); err == nil {
			t.Errorf("%s: 应报错", name)
		}
	}
	// 尚无提交的仓库无法取 base_commit
	empty := gitutiltest.NewRepo(t)
	mustFail(t, func(o *bytes.Buffer) error { return New(empty.Root, NewOptions{ID: "x-1"}, o) })
}

// 生成的工单与 check 的 5 项守卫兼容。
func TestNewProducesCheckPassingTicket(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")
	run(t, func(o *bytes.Buffer) error { return New(repo.Root, NewOptions{ID: "core-003-x", Owner: "w"}, o) })
	cfg := config.Default()
	var out bytes.Buffer
	if ok, err := governance.Check(governance.Options{Root: repo.Root, Cfg: &cfg, Out: &out, ErrW: &out}); !ok || err != nil {
		t.Fatalf("新建工单后 check 应通过: (%v, %v)\n%s", ok, err, out.String())
	}
	// YAML 特殊字符的 owner 被安全转义后仍可回读
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "core-004-y", Owner: `张三 #1: "dev"`}, o)
	})
	tk, err := frontmatter.LoadTicket(filepath.Join(repo.Root, "handoffs", "active", "core-004-y.md"))
	if err != nil || tk.Owner != `张三 #1: "dev"` {
		t.Errorf("含特殊字符的 owner 应回读一致: (%q, %v)", tk.Owner, err)
	}
}

func TestClose(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	head := repo.Commit(t, "seed", ".gitignore")
	repo.Write(t, "handoffs/active/core-001-x.md", "---\r\nid: core-001-x\r\nstatus: READY_FOR_REVIEW # 待归档\r\nowner: go-worker\r\nbase_commit: "+head+"\r\nwritable_paths:\r\n  - cmd/**\r\n---\r\n\r\n## 1. ORDER（保留）\r\n\r\n目标正文\r\n\r\n## 2. RECEIPT\r\n\r\n| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |\r\n|---|---|---|---|---|\r\n| macos | darwin/arm64 | "+head+" | rc=0 | PASS |\r\n")
	original := repo.Read(t, "handoffs/active/core-001-x.md")

	got := run(t, func(o *bytes.Buffer) error { return Close(repo.Root, "core-001-x", o) })
	if !strings.Contains(got, "[OK] 工单已归档: handoffs/active/core-001-x.md → handoffs/archive/core-001-x.md（status: CLOSED）") {
		t.Errorf("输出不符: %q", got)
	}
	if repo.Exists("handoffs/active/core-001-x.md") {
		t.Error("active 下不应残留已归档工单")
	}
	archived := repo.Read(t, "handoffs/archive/core-001-x.md")
	want := strings.Replace(original, "status: READY_FOR_REVIEW # 待归档\r\n", "status: CLOSED\r\n", 1)
	if archived != want {
		t.Errorf("归档应只改写 status 行，其余字节（含 CRLF 与正文）原样保留:\n got: %q\nwant: %q", archived, want)
	}
	// 各种引用同样可用（仓库根相对路径、带 .md 的 id、纯 id）
	for i := 0; i < 3; i++ {
		id := "t-" + strconv.Itoa(i)
		repo.Write(t, "handoffs/active/"+id+".md", "---\nid: "+id+"\nstatus: OPEN\nowner: o\nbase_commit: "+head+"\nwritable_paths:\n  - a/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
		ref := []string{"handoffs/active/" + id + ".md", id + ".md", id}[i]
		run(t, func(o *bytes.Buffer) error { return Close(repo.Root, ref, o) })
		if repo.Exists("handoffs/active/"+id+".md") || !repo.Exists("handoffs/archive/"+id+".md") {
			t.Errorf("引用 %q 应把工单移入 archive", ref)
		}
	}
	// 用法错误
	repo.Write(t, "handoffs/archive/taken.md", "x")
	repo.Write(t, "handoffs/active/taken.md", "---\nid: taken\nstatus: OPEN\nowner: o\nbase_commit: "+head+"\nwritable_paths:\n  - a/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	repo.Write(t, "handoffs/archive/other.md", "x")
	for name, c := range map[string]struct{ ref, want string }{
		"空引用":       {"", "缺少工单 id"},
		"不存在":       {"nope", "工单不存在"},
		"归档区的工单":    {"handoffs/archive/other.md", "只能归档 handoffs/active/"},
		"仓库外路径":     {filepath.Join(t.TempDir(), "x.md"), "只能归档 handoffs/active/"},
		"逃出 active": {"handoffs/active/..", "只能归档 handoffs/active/"},
		"非法文件名":     {"bad name", "非法工单文件名"},
		"模板":        {"TEMPLATE", "TEMPLATE.md 是工单模板"},
		"归档目标已存在":   {"taken", "归档目标已存在"},
	} {
		if err := mustFail(t, func(o *bytes.Buffer) error { return Close(repo.Root, c.ref, o) }); !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 应报含 %q 的错误，实际: %v", name, c.want, err)
		}
	}
	// 归档目标冲突时源工单保持原样
	before := repo.Read(t, "handoffs/active/taken.md")
	mustFail(t, func(o *bytes.Buffer) error { return Close(repo.Root, "taken", o) })
	if repo.Read(t, "handoffs/active/taken.md") != before {
		t.Error("归档失败时源工单不应被改动")
	}
	// 无法解析的工单
	repo.Write(t, "handoffs/active/broken.md", "not a ticket\n")
	if err := mustFail(t, func(o *bytes.Buffer) error { return Close(repo.Root, "broken", o) }); err == nil {
		t.Error("无法解析的工单应报错")
	}
}

func mustReadTemplate(t *testing.T) *frontmatter.Ticket {
	t.Helper()
	tk, err := frontmatter.ReadTicket(templates.HandoffTemplate())
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestSplitList(t *testing.T) {
	if got := SplitList(" a, b ,,c "); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("SplitList = %q", got)
	}
	if got := SplitList(""); len(got) != 0 {
		t.Errorf("空输入应为空: %q", got)
	}
}

func TestDependsStatusCloseRefreshAndSyncBase(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	head1 := repo.Commit(t, "seed", ".gitignore")

	// 签发前置工单 up-001 与依赖它的下游工单 down-002
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "up-001", Owner: "w1", Write: []string{"pkg1/**"}}, o)
	})
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "down-002", Owner: "w2", Write: []string{"pkg2/**"}, Depends: []string{"up-001"}}, o)
	})
	// 非法 --depends 拒绝
	for _, bad := range [][]string{{"down-003"}, {"../evil"}, {"up-001", "up-001"}} {
		if err := mustFail(t, func(o *bytes.Buffer) error {
			return New(repo.Root, NewOptions{ID: "down-003", Depends: bad}, o)
		}); err == nil {
			t.Errorf("非法 depends=%v 应报错", bad)
		}
	}

	// Status：有工单声明 depends_on 时追加 depends_on 列并展示 WAIT
	got := run(t, func(o *bytes.Buffer) error { return Status(repo.Root, o) })
	for _, want := range []string{
		"| id | status | owner | platforms | writable_paths | depends_on |",
		"| up-001 | OPEN | w1 | any | pkg1/** | - |",
		"| down-002 | OPEN | w2 | any | pkg2/** | WAIT (up-001:OPEN) |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Status 应包含 %q:\n%s", want, got)
		}
	}

	// 新提交进入主干，再带 --refresh-dependents 归档 up-001 → down-002 的 base_commit 自动刷新，且 Status 变为 READY
	repo.Write(t, "pkg1/a.go", "package pkg1\n")
	head2 := repo.Commit(t, "merge up-001", "pkg1/a.go")

	// 再建一张 IN_PROGRESS 依赖单，验证 --refresh-dependents 跳过已在施工中的工单
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "down-wip", Owner: "w3", Write: []string{"pkg3/**"}, Depends: []string{"up-001"}}, o)
	})
	wipPath := "handoffs/active/down-wip.md"
	wipData := []byte(repo.Read(t, wipPath))
	wipData, err := frontmatter.UpdateStatus(wipData, frontmatter.StatusInProgress)
	if err != nil {
		t.Fatal(err)
	}
	wipData, err = frontmatter.UpdateScalar(wipData, "base_commit", frontmatter.Scalar(head1))
	if err != nil {
		t.Fatal(err)
	}
	repo.Write(t, wipPath, string(wipData))

	closeOut := run(t, func(o *bytes.Buffer) error {
		return CloseWithOptions(repo.Root, "up-001", CloseOptions{RefreshDependents: true}, o)
	})
	if !strings.Contains(closeOut, "[OK] 已刷新工单 base_commit: handoffs/active/down-002.md（"+head1+" → "+head2+"）") {
		t.Errorf("应刷新 down-002 的 base_commit:\n%s", closeOut)
	}
	if !strings.Contains(closeOut, "下游工单 down-wip 当前状态为 IN_PROGRESS，跳过刷新 base_commit") {
		t.Errorf("应跳过 IN_PROGRESS 下游工单:\n%s", closeOut)
	}
	tk2, err := frontmatter.LoadTicket(filepath.Join(repo.Root, "handoffs", "active", "down-002.md"))
	if err != nil || tk2.BaseCommit != head2 {
		t.Fatalf("down-002 base_commit = %q, 期望 %q (err=%v)", tk2.BaseCommit, head2, err)
	}
	tkWip, _ := frontmatter.LoadTicket(filepath.Join(repo.Root, "handoffs", "active", "down-wip.md"))
	if tkWip.BaseCommit != head1 {
		t.Errorf("down-wip base_commit 不应被修改，实际 %q", tkWip.BaseCommit)
	}

	got = run(t, func(o *bytes.Buffer) error { return Status(repo.Root, o) })
	if !strings.Contains(got, "| down-002 | OPEN | w2 | any | pkg2/** | READY (up-001) |") {
		t.Errorf("归档后 down-002 应显示 READY:\n%s", got)
	}

	// 新提交后测试 SyncBase（--all 只刷 OPEN/DRAFT，显式 id 可刷任意活跃工单，幂等提示）
	repo.Write(t, "pkg1/b.go", "package pkg1\n")
	head3 := repo.Commit(t, "next", "pkg1/b.go")
	syncAllOut := run(t, func(o *bytes.Buffer) error { return SyncBase(repo.Root, "", true, o) })
	if !strings.Contains(syncAllOut, "handoffs/active/down-002.md（"+head2+" → "+head3+"）") || strings.Contains(syncAllOut, "down-wip") {
		t.Errorf("SyncBase --all 应仅刷新 OPEN/DRAFT:\n%s", syncAllOut)
	}
	againOut := run(t, func(o *bytes.Buffer) error { return SyncBase(repo.Root, "down-002", false, o) })
	if !strings.Contains(againOut, "base_commit 已是最新 ("+head3+")") {
		t.Errorf("重复 SyncBase 应提示已是最新:\n%s", againOut)
	}
	// 不带 --refresh-dependents 关闭时提示下游待开工工单
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "down-004", Write: []string{"pkg4/**"}, Depends: []string{"down-002"}}, o)
	})
	hintOut := run(t, func(o *bytes.Buffer) error { return Close(repo.Root, "down-002", o) })
	if !strings.Contains(hintOut, "[INFO] 发现依赖 down-002 的待开工工单: down-004") {
		t.Errorf("默认 Close 应提示依赖它的待开工工单:\n%s", hintOut)
	}
}

// configureCommitIdentity 给沙箱仓库写入本地 git user.name / user.email，
// 保证 gitutil.CommitOnly 在无宿主全局 ~/.gitconfig 的 CI 环境下也能正常提交。
func configureCommitIdentity(t *testing.T, repo *gitutiltest.Repo) {
	t.Helper()
	repo.Git(t, "config", "user.name", "exdevai-test")
	repo.Git(t, "config", "user.email", "exdevai-test@example.invalid")
}

func TestClaimInPlaceCommitAndCloseUnbind(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	head1 := repo.Commit(t, "seed", ".gitignore")

	// 创建 OPEN 工单（保留 CRLF 与自定义 ORDER 正文，验证认领严禁触碰正文）
	orderBody := "\r\n## 1. ORDER（绝不可改动）\r\n\r\n保留每一字节：αβγ\r\n\r\n## 2. RECEIPT\r\n\r\n- **交付提交**：\r\n"
	rel := "handoffs/active/core-101.md"
	repo.Write(t, rel, "---\r\nid: core-101\r\nstatus: OPEN\r\nowner: unassigned\r\nbase_commit: "+head1+"\r\nwritable_paths:\r\n  - internal/**\r\n---"+orderBody)
	head2 := repo.Commit(t, "issue core-101", rel)

	// 故意留下一个未暂存的无关改动与一个已暂存的无关文件：--commit 必须仅提交工单文件
	repo.Write(t, "unrelated.txt", "keep out\n")
	repo.Add(t, "unrelated.txt")

	out := run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{Ref: "core-101", Owner: "go-worker", Commit: true}, o)
	})
	for _, want := range []string{
		"[OK] 已认领工单: handoffs/active/core-101.md（status: IN_PROGRESS，owner: go-worker，base_commit: " + head2 + "）",
		"[OK] 已绑定工作树工单: core-101",
		"[OK] 已生成认领提交:",
		"docs(handoff): claim core-101",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Claim 输出缺少 %q:\n%s", want, out)
		}
	}

	// 验证 frontmatter 更新且 ORDER/RECEIPT 正文逐字节不变
	rawAfter := repo.Read(t, rel)
	if !strings.HasSuffix(rawAfter, orderBody) {
		t.Errorf("Claim 不得触碰 ORDER/RECEIPT 正文:\n got: %q\nwant suffix: %q", rawAfter, orderBody)
	}
	tk, err := frontmatter.ReadTicket([]byte(rawAfter))
	if err != nil || tk.Status != frontmatter.StatusInProgress || tk.Owner != "go-worker" || tk.BaseCommit != head2 {
		t.Fatalf("Claim 后 frontmatter 不符: (%+v, %v)", tk, err)
	}

	// 验证认领提交仅包含工单文件（unrelated.txt 仍留在暂存区未提交）
	claimSHA := repo.HEAD(t)
	if claimSHA == head2 {
		t.Fatal("Claim --commit 应推进 HEAD")
	}
	committed, err := gitutil.CommitNames(repo.Root, claimSHA)
	if err != nil || !reflect.DeepEqual(committed, []string{rel}) {
		t.Errorf("认领提交应仅包含工单文件，实际: (%v, %v)", committed, err)
	}
	// 撤掉无关测试文件后，exdevai scope 应直接通过（无 base_commit 偏移问题）
	repo.Git(t, "reset", "-q", "HEAD", "--", "unrelated.txt")
	repo.Remove(t, "unrelated.txt")
	cfg := config.Default()
	var scopeOut bytes.Buffer
	if ok, err := governance.Scope(governance.Options{Root: repo.Root, Cfg: &cfg, Out: &scopeOut, ErrW: &scopeOut}); err != nil || !ok {
		t.Fatalf("认领提交后 scope 应通过: (%v, %v)\n%s", ok, err, scopeOut.String())
	}

	// 验证 git-dir/exdevai_ticket 绑定写入成功，且 close 同工单时自动清理
	boundID, ok, err := governance.ReadBoundTicket(repo.Root)
	if err != nil || !ok || boundID != "core-101" {
		t.Fatalf("ReadBoundTicket = (%q, %v, %v)", boundID, ok, err)
	}
	// 关闭另一张工单不应误删 core-101 的绑定
	repo.Ticket(t, "other-002", "OPEN", "docs/**")
	closeOther := run(t, func(o *bytes.Buffer) error { return Close(repo.Root, "other-002", o) })
	if strings.Contains(closeOther, "已清理当前工作树工单绑定") {
		t.Errorf("关闭其他工单不应清理 core-101 的绑定:\n%s", closeOther)
	}
	if id, ok, _ := governance.ReadBoundTicket(repo.Root); !ok || id != "core-101" {
		t.Errorf("core-101 的绑定应仍存在: (%q, %v)", id, ok)
	}

	// 关闭 core-101 时自动清理绑定文件
	closeSelf := run(t, func(o *bytes.Buffer) error { return Close(repo.Root, "core-101", o) })
	if !strings.Contains(closeSelf, "[INFO] 已清理当前工作树工单绑定: core-101") {
		t.Errorf("关闭已绑定工单应提示清理绑定:\n%s", closeSelf)
	}
	if id, ok, err := governance.ReadBoundTicket(repo.Root); err != nil || ok || id != "" {
		t.Errorf("关闭已绑定工单后绑定文件应被删除: (%q, %v, %v)", id, ok, err)
	}
}

func TestClaimValidations(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")

	repo.Ticket(t, "draft-001", "DRAFT", "a/**")
	repo.Ticket(t, "wip-001", "IN_PROGRESS", "b/**")
	repo.Ticket(t, "up-001", "OPEN", "c/**")
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "down-001", Write: []string{"d/**"}, Depends: []string{"up-001"}}, o)
	})

	cases := map[string]struct {
		opts ClaimOptions
		want string
	}{
		"DRAFT 需先置 OPEN":         {ClaimOptions{Ref: "draft-001", Worktree: true}, "DRAFT"},
		"非 OPEN 拒绝":              {ClaimOptions{Ref: "wip-001"}, "仅允许认领 OPEN"},
		"depends_on 未就绪拒绝":       {ClaimOptions{Ref: "down-001", Worktree: true}, "前置依赖尚未就绪"},
		"--branch 未配 --worktree": {ClaimOptions{Ref: "up-001", Branch: "work/up"}, "--branch 仅在与 --worktree 联用时有效"},
		"不存在工单":                  {ClaimOptions{Ref: "nope"}, "工单不存在"},
		"模板不可认领":                 {ClaimOptions{Ref: "TEMPLATE"}, "不能认领"},
	}
	for name, tc := range cases {
		err := mustFail(t, func(o *bytes.Buffer) error { return Claim(repo.Root, tc.opts, o) })
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: 期望错误含 %q，实际: %v", name, tc.want, err)
		}
	}
	// 失败时不得残留任何 worktree 目录
	if _, err := os.Stat(filepath.Join(repo.Root, "dev_temp", "worktrees")); !os.IsNotExist(err) {
		t.Errorf("校验失败不应创建 worktree 目录: %v", err)
	}
	// 归档 up-001 后，down-001 依赖就绪，可成功认领
	run(t, func(o *bytes.Buffer) error { return Close(repo.Root, "up-001", o) })
	run(t, func(o *bytes.Buffer) error { return Claim(repo.Root, ClaimOptions{Ref: "down-001"}, o) })
}

func TestClaimWorktreeIsolation(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	configureCommitIdentity(t, repo)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")

	// 在主干签发并提交两张平行 OPEN 工单
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "wt-001", Write: []string{"cmd/**"}}, o)
	})
	run(t, func(o *bytes.Buffer) error {
		return New(repo.Root, NewOptions{ID: "wt-002", Write: []string{"docs/**"}}, o)
	})
	mainHead := repo.Commit(t, "issue wt-001 and wt-002", "handoffs/active/wt-001.md", "handoffs/active/wt-002.md")

	// 认领 wt-001（默认目录 dev_temp/worktrees/wt-001，默认分支 work/wt-001）
	out1 := run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{Ref: "wt-001", Owner: "ai-1", Worktree: true, Commit: true}, o)
	})
	if !strings.Contains(out1, "dev_temp/worktrees/wt-001") || !strings.Contains(out1, "branch: work/wt-001") {
		t.Errorf("wt-001 输出不符:\n%s", out1)
	}
	// 认领 wt-002（自定义目录与分支）
	out2 := run(t, func(o *bytes.Buffer) error {
		return Claim(repo.Root, ClaimOptions{
			Ref: "wt-002", Owner: "ai-2", Worktree: true,
			Dir: "dev_temp/worktrees/custom-w2", Branch: "feat/wt-002", Commit: true,
		}, o)
	})
	if !strings.Contains(out2, "dev_temp/worktrees/custom-w2") || !strings.Contains(out2, "branch: feat/wt-002") {
		t.Errorf("wt-002 输出不符:\n%s", out2)
	}

	// 主仓本身无绑定、工单仍为 OPEN、工作区干净
	if _, ok, _ := governance.ReadBoundTicket(repo.Root); ok {
		t.Error("主仓不应写入 worktree 的 exdevai_ticket 绑定")
	}
	if tk, err := frontmatter.LoadTicket(repo.Abs("handoffs/active/wt-001.md")); err != nil || tk.Status != frontmatter.StatusOpen {
		t.Errorf("主仓 wt-001 应仍为 OPEN: (%+v, %v)", tk, err)
	}

	wt1 := filepath.Join(repo.Root, "dev_temp", "worktrees", "wt-001")
	wt2 := filepath.Join(repo.Root, "dev_temp", "worktrees", "custom-w2")

	// 验证两个 worktree 的 git-dir 绑定物理隔离且各自独立
	id1, ok1, err1 := governance.ReadBoundTicket(wt1)
	id2, ok2, err2 := governance.ReadBoundTicket(wt2)
	if err1 != nil || !ok1 || id1 != "wt-001" || err2 != nil || !ok2 || id2 != "wt-002" {
		t.Fatalf("worktree 绑定不符: wt1=(%q,%v,%v) wt2=(%q,%v,%v)", id1, ok1, err1, id2, ok2, err2)
	}
	gd1, _ := gitutil.GitDir(wt1)
	gd2, _ := gitutil.GitDir(wt2)
	if gd1 == gd2 {
		t.Fatalf("两个 worktree 的 git-dir 必须隔离: %q", gd1)
	}
	// 各自工单 base_commit 均为认领前主干 HEAD
	tk1, err := frontmatter.LoadTicket(filepath.Join(wt1, "handoffs", "active", "wt-001.md"))
	if err != nil || tk1.BaseCommit != mainHead || tk1.Status != frontmatter.StatusInProgress {
		t.Fatalf("wt1 工单状态不符: (%+v, %v)", tk1, err)
	}
	tk2, err := frontmatter.LoadTicket(filepath.Join(wt2, "handoffs", "active", "wt-002.md"))
	if err != nil || tk2.BaseCommit != mainHead || tk2.Status != frontmatter.StatusInProgress {
		t.Fatalf("wt2 工单状态不符: (%+v, %v)", tk2, err)
	}

	// 在 wt1 中模拟同时存在两张 IN_PROGRESS 工单（把 wt-002 也改为 IN_PROGRESS），
	// 不设 EXDEVAI_TICKET 时，wt1 的 scope 与 pre-commit 仍应自动锁定 wt-001！
	wt2InWt1 := filepath.Join(wt1, "handoffs", "active", "wt-002.md")
	b2, err := os.ReadFile(wt2InWt1)
	if err != nil {
		t.Fatal(err)
	}
	b2Up, err := frontmatter.UpdateStatus(b2, frontmatter.StatusInProgress)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wt2InWt1, b2Up, 0o644); err != nil {
		t.Fatal(err)
	}
	// 仅在 wt1 写 cmd/ok.go 并暂存：pre-commit 无需 EXDEVAI_TICKET 即可按 exdevai_ticket 绑定选定 wt-001
	if err := os.MkdirAll(filepath.Join(wt1, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "cmd", "ok.go"), []byte("package cmd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitutil.AddPaths(wt1, "cmd/ok.go"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	var pcOut, pcErr bytes.Buffer
	blocked, err := hooks.PreCommit(hooks.Options{Root: wt1, Repo: true, Cfg: &cfg, Out: &pcOut, ErrW: &pcErr})
	if err != nil || blocked || !strings.Contains(pcOut.String(), "工单 wt-001") {
		t.Fatalf("wt1 pre-commit 应靠本地绑定自动选中 wt-001 并放行: (blocked=%v, err=%v)\nout:\n%s\nerr:\n%s", blocked, err, pcOut.String(), pcErr.String())
	}
	// 还原 wt-002 工作区改动后验证 scope 自动选中 wt-001 且放行
	if err := os.WriteFile(wt2InWt1, b2, 0o644); err != nil {
		t.Fatal(err)
	}
	var scOut bytes.Buffer
	if ok, err := governance.Scope(governance.Options{Root: wt1, Cfg: &cfg, Out: &scOut, ErrW: &scOut}); err != nil || !ok || !strings.Contains(scOut.String(), "工单 wt-001") {
		t.Fatalf("wt1 scope 应靠本地绑定自动选中 wt-001 并放行: (%v, %v)\n%s", ok, err, scOut.String())
	}
}
