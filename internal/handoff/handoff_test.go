package handoff

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
	"github.com/guohub8080/exdevai/internal/governance"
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
