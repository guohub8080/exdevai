package governance

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

// newSandbox 建一个满足 dev_temp 守卫的空仓库沙箱。
func newSandbox(t *testing.T) *gitutiltest.Repo {
	t.Helper()
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "seed.txt", "seed\n")
	repo.Commit(t, "seed", ".gitignore", "seed.txt")
	return repo
}

func defOpts(repo *gitutiltest.Repo) (Options, *bytes.Buffer, *bytes.Buffer) {
	var out, errBuf bytes.Buffer
	cfg := config.Default()
	return Options{Root: repo.Root, Cfg: &cfg, Out: &out, ErrW: &errBuf}, &out, &errBuf
}

// runCheck 每次清空输出后执行 Check，避免多次调用的输出互相干扰。
func runCheck(opts *Options) (bool, error, string) {
	opts.Out.(*bytes.Buffer).Reset()
	ok, err := Check(*opts)
	return ok, err, opts.Out.(*bytes.Buffer).String()
}

// writeTicket 写入一张工单并返回其相对路径；receipt 为 RECEIPT 段正文。
func writeTicket(t *testing.T, repo *gitutiltest.Repo, id, status string, platforms, writable []string, receipt string) string {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "---\nid: %s\nstatus: %s\nowner: test\nbase_commit: %s\n", id, status, repo.HEAD(t))
	if platforms != nil {
		b.WriteString("platforms_required:\n")
		for _, p := range platforms {
			fmt.Fprintf(&b, "  - %s\n", p)
		}
	}
	b.WriteString("writable_paths:\n")
	for _, w := range writable {
		fmt.Fprintf(&b, "  - %s\n", w)
	}
	b.WriteString("---\n\n## 1. ORDER\n\n目标\n\n## 2. RECEIPT\n\n")
	b.WriteString(receipt)
	rel := "handoffs/active/" + id + ".md"
	repo.Write(t, rel, b.String())
	return rel
}

func matrix(rows ...string) string {
	return "| 平台 | 运行环境（由 `verify` 打印） | 验收 commit | 门禁结果 | 结论 |\n|---|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n"
}

func TestCheckCleanRepo(t *testing.T) {
	repo := newSandbox(t)
	opts, out, _ := defOpts(repo)
	ok, err := Check(opts)
	if err != nil || !ok {
		t.Fatalf("Check = (%v, %v)\n%s", ok, err, out.String())
	}
	for i := 1; i <= 5; i++ {
		if !strings.Contains(out.String(), fmt.Sprintf("[OK] [%d/5]", i)) {
			t.Errorf("缺少第 %d 项 OK 汇总:\n%s", i, out.String())
		}
	}
	if !strings.Contains(out.String(), "[OK] exdevai check 通过 (5/5)") {
		t.Errorf("缺少通过汇总:\n%s", out.String())
	}
	// 连 handoffs 目录都没有的仓库同样开箱通过
	bare := gitutiltest.NewRepo(t)
	bare.Write(t, ".gitignore", "dev_temp/\n")
	opts, out, _ = defOpts(bare)
	if ok, err := Check(opts); !ok || err != nil {
		t.Fatalf("无 handoffs 的仓库应通过: (%v, %v)\n%s", ok, err, out.String())
	}
}

func TestCheckTicketFormat(t *testing.T) {
	repo := newSandbox(t)
	// 应被忽略的非工单文件
	repo.Write(t, "handoffs/active/.draft.md", "garbage")
	repo.Write(t, "handoffs/active/notes.txt", "garbage")
	repo.Write(t, "handoffs/active/broken.md", "没有 frontmatter 的伪工单\n")
	writeTicket(t, repo, "bad-status", "DOING", nil, []string{"a/**"}, "")
	writeTicket(t, repo, "closed", "CLOSED", nil, []string{"b/**"}, "")
	repo.Write(t, "handoffs/active/no-headings.md", "---\nid: no-headings\nstatus: OPEN\nowner: test\nbase_commit: 1234567\nwritable_paths:\n  - c/**\n---\n\n正文没有任何二级标题\n")
	repo.Write(t, "handoffs/active/missing.md", "---\nid: m\nstatus: OPEN\nwritable_paths:\n  - d/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	opts, out, _ := defOpts(repo)
	ok, err := Check(opts)
	if err != nil || ok {
		t.Fatalf("格式有误的工单应使 check 失败: (%v, %v)", ok, err)
	}
	want := []string{
		"[FAIL] 工单解析失败: handoffs/active/broken.md",
		"[FAIL] 工单 handoffs/active/bad-status.md: 非法 status \"DOING\"",
		"[FAIL] 工单 handoffs/active/closed.md: handoffs/active/ 下禁止 CLOSED",
		`[FAIL] 工单 handoffs/active/no-headings.md: 正文缺少 "## 1. ORDER" 标题`,
		`[FAIL] 工单 handoffs/active/no-headings.md: 正文缺少 "## 2. RECEIPT" 标题`,
		`[FAIL] 工单 handoffs/active/missing.md: 缺少必填键 "owner"`,
		`[FAIL] 工单 handoffs/active/missing.md: 缺少必填键 "base_commit"`,
		"[FAIL] exdevai check 未通过 (4/5 项通过)",
	}
	for _, w := range want {
		if !strings.Contains(out.String(), w) {
			t.Errorf("输出缺少 %q:\n%s", w, out.String())
		}
	}
	for _, bad := range []string{".draft.md", "notes.txt", `缺少必填键 "id"`, `缺少必填键 "status"`, `缺少必填键 "writable_paths"`} {
		if strings.Contains(out.String(), bad) {
			t.Errorf("不应出现 %q:\n%s", bad, out.String())
		}
	}
	// 只有 CLOSED 工单在 active 之外（模板）里是允许的
	repo2 := newSandbox(t)
	repo2.Write(t, "handoffs/TEMPLATE.md", "---\nid: <scope>-<seq>-<short-slug>\nstatus: CLOSED\nowner: <worker-role>\nbase_commit: <git-short-sha>\nwritable_paths:\n  - internal/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	opts, out, _ = defOpts(repo2)
	if ok, _ := Check(opts); !ok {
		t.Errorf("模板中的 CLOSED 不应报错:\n%s", out.String())
	}
	// 但模板的必填键同样校验
	repo2.Write(t, "handoffs/TEMPLATE.md", "---\nid: x\nstatus: DRAFT\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	opts, out, _ = defOpts(repo2)
	if ok, _ := Check(opts); ok || !strings.Contains(out.String(), `缺少必填键 "owner"`) {
		t.Errorf("模板缺必填键应失败:\n%s", out.String())
	}
	// depends_on 校验：合法通过；自依赖与重复依赖失败
	repo3 := newSandbox(t)
	repo3.Write(t, "handoffs/active/t-2.md", "---\nid: t-2\nstatus: OPEN\nowner: test\nbase_commit: "+repo3.HEAD(t)+"\ndepends_on:\n  - t-1\nwritable_paths:\n  - a/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	opts, out, _ = defOpts(repo3)
	if ok, _ := Check(opts); !ok {
		t.Errorf("合法 depends_on 应通过:\n%s", out.String())
	}
	repo3.Write(t, "handoffs/active/t-bad.md", "---\nid: t-bad\nstatus: OPEN\nowner: test\nbase_commit: "+repo3.HEAD(t)+"\ndepends_on:\n  - t-bad\n  - t-1\n  - t-1\nwritable_paths:\n  - b/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	opts, out, _ = defOpts(repo3)
	if ok, _ := Check(opts); ok || !strings.Contains(out.String(), "depends_on 不能依赖自身 (t-bad)") || !strings.Contains(out.String(), `depends_on 重复依赖 "t-1"`) {
		t.Errorf("非法 depends_on 应失败:\n%s", out.String())
	}
}

func TestCheckMatrix(t *testing.T) {
	// 构造含两个真实 commit（c1、c2）的沙箱工厂，验证矩阵校验与真实 Git commit 存在性。
	setup := func(t *testing.T) (*gitutiltest.Repo, string, string) {
		t.Helper()
		repo := newSandbox(t)
		c1 := repo.HEAD(t)
		repo.Write(t, "extra.txt", "v2\n")
		c2 := repo.Commit(t, "second", "extra.txt")
		return repo, c1, c2
	}
	type tc struct {
		name    string
		status  string
		plat    []string
		order   string // 为空时使用默认 ORDER 正文
		receipt func(c1, c2 string) string
		pass    bool
		wantOut func(c1, c2 string) string
	}
	constStr := func(s string) func(string, string) string { return func(string, string) string { return s } }
	cases := []tc{
		{
			name:   "全部 PASS 且 commit 一致",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos", "windows"},
			receipt: func(c1, _ string) string {
				return matrix("| macos | `darwin/arm64` git="+c1+" | "+c1+" | rc=0 | PASS |", "| windows | `windows/amd64` git="+c1+" | "+c1+" | rc=0 | pass |")
			},
			pass: true,
			wantOut: func(c1, _ string) string {
				return "必验平台 [macos, windows] 均为 PASS，验收 commit " + c1 + " 一致"
			},
		},
		{
			name:   "PENDING 结论",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos", "windows"},
			receipt: func(c1, _ string) string {
				return matrix("| macos | e1 | "+c1+" | rc=0 | PASS |", "| windows | e2 | "+c1+" | rc=0 | PENDING |")
			},
			pass:    false,
			wantOut: constStr(`平台 windows 的结论为 "PENDING"（要求 PASS）`),
		},
		{
			name:    "缺少平台行",
			status:  "READY_FOR_REVIEW",
			plat:    []string{"macos", "windows"},
			receipt: func(c1, _ string) string { return matrix("| macos | e1 | " + c1 + " | rc=0 | PASS |") },
			pass:    false,
			wantOut: constStr("缺少平台 windows 的验收行"),
		},
		{
			name:   "commit 不一致",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos", "windows"},
			receipt: func(c1, c2 string) string {
				return matrix("| macos | e1 | "+c1+" | rc=0 | PASS |", "| windows | e2 | "+c2+" | rc=0 | PASS |")
			},
			pass:    false,
			wantOut: constStr("各平台验收 commit 不一致"),
		},
		{
			name:    "commit 为空",
			status:  "READY_FOR_REVIEW",
			plat:    []string{"macos"},
			receipt: constStr(matrix("| macos | e1 |  | rc=0 | PASS |")),
			pass:    false,
			wantOut: constStr("平台 macos 的验收 commit 为空"),
		},
		{
			name:    "commit 为占位符",
			status:  "READY_FOR_REVIEW",
			plat:    []string{"macos"},
			receipt: constStr(matrix("| macos | e1 | `<sha>` | rc=0 | PASS |")),
			pass:    false,
			wantOut: constStr("平台 macos 的验收 commit 为空"),
		},
		{
			name:    "commit 在 Git 仓库中不存在",
			status:  "READY_FOR_REVIEW",
			plat:    []string{"macos"},
			receipt: constStr(matrix("| macos | e1 | deadbeef | rc=0 | PASS |")),
			pass:    false,
			wantOut: constStr("验收 commit deadbeef 在当前 Git 仓库中不存在"),
		},
		{
			name:    "缺少表格",
			status:  "READY_FOR_REVIEW",
			plat:    []string{"macos"},
			receipt: constStr("- **交付提交**：\n"),
			pass:    false,
			wantOut: constStr("RECEIPT 中未找到验收矩阵表格"),
		},
		{
			name:   "缺分隔行",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos"},
			receipt: func(c1, _ string) string {
				return "| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |\n| macos | e | " + c1 + " | rc=0 | PASS |\n"
			},
			pass:    false,
			wantOut: constStr("缺少 |---|---|---|---|---| 分隔行"),
		},
		{
			name:    "PARTIAL_VERIFIED 不校验",
			status:  "PARTIAL_VERIFIED",
			plat:    []string{"macos", "windows"},
			receipt: constStr(matrix("| macos | e1 |  |  | PENDING |", "| windows | e2 |  |  | PENDING |")),
			pass:    true,
			wantOut: constStr("无待校验的跨平台验收矩阵"),
		},
		{
			name:    "any 平台 PENDING 假交卷拦截",
			status:  "READY_FOR_REVIEW",
			plat:    []string{"any"},
			receipt: constStr(matrix("| any | `<os>/<arch>` | `<sha>` | `rc=0` | PENDING |")),
			pass:    false,
			wantOut: constStr(`平台 any 的结论为 "PENDING"（要求 PASS）`),
		},
		{
			name:   "any 平台真实 commit 且 PASS 通过",
			status: "READY_FOR_REVIEW",
			plat:   []string{"any"},
			receipt: func(c1, _ string) string {
				return "- **交付提交**：`" + c1 + "`（功能完成）\n- **写锁自检**：`exdevai scope` → `rc=0`\n\n" +
					matrix("| any | `darwin/arm64` | "+c1+" | rc=0 | PASS |")
			},
			pass:    true,
			wantOut: func(c1, _ string) string { return "必验平台 [any] 均为 PASS，验收 commit " + c1 + " 一致" },
		},
		{
			name:   "any 平台残余 rc=? 占位符拦截",
			status: "READY_FOR_REVIEW",
			plat:   []string{"any"},
			receipt: func(c1, _ string) string {
				return "- **写锁自检**：`exdevai scope` → `rc=?`\n\n" +
					matrix("| any | `darwin/arm64` | "+c1+" | rc=0 | PASS |")
			},
			pass:    false,
			wantOut: constStr("RECEIPT 含未填写的门禁占位符 rc=?"),
		},
		{
			name:   "交付提交为假 SHA 拦截",
			status: "READY_FOR_REVIEW",
			plat:   []string{"any"},
			receipt: func(c1, _ string) string {
				return "- **交付提交**：`deadbeef`\n\n" +
					matrix("| any | `darwin/arm64` | "+c1+" | rc=0 | PASS |")
			},
			pass:    false,
			wantOut: constStr("RECEIPT 的「交付提交」deadbeef 在当前 Git 仓库中不存在"),
		},
		{
			name:   "ORDER 含未勾选任务项拦截",
			status: "READY_FOR_REVIEW",
			plat:   []string{"any"},
			order:  "- [x] 已完成项\n- [ ] 尚未完成的子任务\n",
			receipt: func(c1, _ string) string {
				return matrix("| any | `darwin/arm64` | " + c1 + " | rc=0 | PASS |")
			},
			pass:    false,
			wantOut: constStr(`ORDER 含 1 项未勾选验收项（首个: "尚未完成的子任务"）`),
		},
		{
			name:   "ORDER 围栏代码块中的未勾选示例不误报",
			status: "READY_FOR_REVIEW",
			plat:   []string{"any"},
			order:  "- [x] 已完成项\n```md\n- [ ] 代码块中的示例\n```\n",
			receipt: func(c1, _ string) string {
				return matrix("| any | `darwin/arm64` | " + c1 + " | rc=0 | PASS |")
			},
			pass:    true,
			wantOut: func(c1, _ string) string { return "必验平台 [any] 均为 PASS，验收 commit " + c1 + " 一致" },
		},
		{
			name:   "非必验平台不参与",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos"},
			receipt: func(c1, _ string) string {
				return matrix("| macos | e1 | "+c1+" | rc=0 | PASS |", "| linux | e2 |  |  | PENDING |")
			},
			pass:    true,
			wantOut: func(c1, _ string) string { return "验收 commit " + c1 + " 一致" },
		},
		{
			name:   "同平台重复行均 PASS",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos"},
			receipt: func(c1, _ string) string {
				return matrix("| macos | e1 | "+c1+" | rc=0 | PASS |", "| MACOS | e2 | "+c1+" | rc=0 | PASS |")
			},
			pass:    true,
			wantOut: func(c1, _ string) string { return "验收 commit " + c1 + " 一致" },
		},
		{
			name:   "同平台重复行冲突",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos"},
			receipt: func(c1, _ string) string {
				return matrix("| macos | e1 | "+c1+" | rc=0 | PASS |", "| macos | e2 | "+c1+" | rc=0 | FAIL |")
			},
			pass:    false,
			wantOut: constStr(`平台 macos 的结论为 "FAIL"`),
		},
		{
			name:   "CRLF 正文",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos"},
			receipt: func(c1, _ string) string {
				return strings.ReplaceAll(matrix("| macos | e1 | "+c1+" | rc=0 | PASS |"), "\n", "\r\n")
			},
			pass:    true,
			wantOut: func(c1, _ string) string { return "验收 commit " + c1 + " 一致" },
		},
		{
			name:   "表格在 RECEIPT 段之外无效",
			status: "READY_FOR_REVIEW",
			plat:   []string{"macos"},
			receipt: func(c1, _ string) string {
				return "- **交付提交**：`" + c1 + "`\n\n## 3. APPENDIX\n\n" + matrix("| macos | e1 | "+c1+" | rc=0 | PASS |")
			},
			pass:    false,
			wantOut: constStr("RECEIPT 中未找到验收矩阵表格"),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, c1, c2 := setup(t)
			rel := writeTicket(t, repo, "t-001-x", c.status, c.plat, []string{"cmd/**"}, c.receipt(c1, c2))
			if c.order != "" {
				raw := repo.Read(t, rel)
				repo.Write(t, rel, strings.Replace(raw, "## 1. ORDER\n\n目标\n", "## 1. ORDER\n\n"+c.order, 1))
			}
			opts, out, _ := defOpts(repo)
			ok, err := Check(opts)
			if err != nil {
				t.Fatal(err)
			}
			if ok != c.pass {
				t.Errorf("Check = %v, 期望 %v:\n%s", ok, c.pass, out.String())
			}
			want := c.wantOut(c1, c2)
			if !strings.Contains(out.String(), want) {
				t.Errorf("输出缺少 %q:\n%s", want, out.String())
			}
			if !c.pass && !strings.Contains(out.String(), "PARTIAL_VERIFIED") {
				t.Errorf("失败时应提示保持非交付状态:\n%s", out.String())
			}
		})
	}
}

func TestCheckLocksDisjoint(t *testing.T) {
	repo := newSandbox(t)
	writeTicket(t, repo, "a-001-x", "OPEN", nil, []string{"src/app/**", "docs/*.md"}, "")
	writeTicket(t, repo, "b-002-y", "PARTIAL_VERIFIED", nil, []string{"src/lib/**", "internal/**"}, "")
	opts, out, _ := defOpts(repo)
	if ok, err := Check(opts); err != nil || !ok {
		t.Fatalf("不相交的写锁应通过: (%v, %v)\n%s", ok, err, out.String())
	}
	// 与写锁相交的工单：无论状态是 READY_FOR_REVIEW、BLOCKED 还是 DRAFT 都不参与
	writeTicket(t, repo, "c-003-z", "READY_FOR_REVIEW", nil, []string{"src/**"}, matrix("| any | `darwin/arm64` | "+repo.HEAD(t)+" | rc=0 | PASS |"))
	opts, out, _ = defOpts(repo)
	if ok, _ := Check(opts); !ok {
		t.Fatalf("非活跃状态的工单不参与写锁相交检查:\n%s", out.String())
	}
	repo.Remove(t, "handoffs/active/c-003-z.md")

	// IN_PROGRESS 工单与 OPEN 工单字面路径相交
	writeTicket(t, repo, "c-003-z", "IN_PROGRESS", nil, []string{"docs/README.md", "src/lib/a.go"}, "")
	opts, out, _ = defOpts(repo)
	ok, err := Check(opts)
	if err != nil || ok {
		t.Fatalf("写锁相交应失败: (%v, %v)", ok, err)
	}
	for _, w := range []string{"[FAIL] 活跃工单写锁相交: a-001-x × c-003-z", "docs/*.md ∩ docs/README.md", "[FAIL] 活跃工单写锁相交: b-002-y × c-003-z", "src/lib/** ∩ src/lib/a.go"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("输出缺少 %q:\n%s", w, out.String())
		}
	}
	// 非法 glob 单独报告
	repo.Remove(t, "handoffs/active/c-003-z.md")
	writeTicket(t, repo, "c-003-z", "IN_PROGRESS", nil, []string{"bad/"}, "")
	opts, out, _ = defOpts(repo)
	if ok, _ := Check(opts); ok || !strings.Contains(out.String(), `writable_paths 含非法 glob "bad/"`) {
		t.Errorf("非法 glob 应失败:\n%s", out.String())
	}
}

func TestCheckAgentSizes(t *testing.T) {
	repo := newSandbox(t)
	opts, _, _ := defOpts(repo)
	var ok bool
	var out string
	if ok, _, out = runCheck(&opts); !ok {
		t.Fatalf("无 AGENTS.md 应通过:\n%s", out)
	}
	cfg := config.Default()
	cfg.Agents.RootMaxLines, cfg.Agents.RootMaxBytes = 5, 10
	opts.Cfg = &cfg
	// CRLF：字节数按 LF 规范化统计（10 字节上限）
	repo.Write(t, "AGENTS.md", "abcd\r\nefgh\r\n") // 12 原始字节 → 10 LF 字节，2 行
	if ok, _, out = runCheck(&opts); !ok {
		t.Fatalf("CRLF 规范化后恰等于上限应通过:\n%s", out)
	}
	if !strings.Contains(out, "AGENTS.md: 行数 2/5，LF 字节 10/10") {
		t.Errorf("尺寸明细不符:\n%s", out)
	}
	repo.Write(t, "AGENTS.md", "abcd\r\nefghi\r\n") // 13 原始字节 → 11 LF 字节
	if ok, _, out = runCheck(&opts); ok || !strings.Contains(out, "[FAIL] AGENTS.md 超限: AGENTS.md（LF 字节 11 > 10）") {
		t.Errorf("超限应失败:\n%s", out)
	}
	// 行数：末尾换行不计为空行；两种行尾都按行拆分
	repo.Write(t, "AGENTS.md", "a\r\nb\nc\n") // 3 行
	if ok, _, out = runCheck(&opts); !ok {
		t.Errorf("3 行应通过:\n%s", out)
	}
	repo.Write(t, "AGENTS.md", "a\r\nb\nc\nd\ne\nf") // 6 行，无尾换行
	if ok, _, out = runCheck(&opts); ok || !strings.Contains(out, "行数 6 > 5") {
		t.Errorf("行数超限应失败:\n%s", out)
	}
	// --no-strict-size：仅提示，不算失败
	opts.NoStrictSize = true
	if ok, _, out = runCheck(&opts); !ok || !strings.Contains(out, "[INFO] AGENTS.md 超限: AGENTS.md（行数 6 > 5，") || strings.Contains(out, "[FAIL]") {
		t.Errorf("非严格模式应仅提示:\n%s", out)
	}
	opts.NoStrictSize = false

	// 子目录：深度 ≤ 3 用子目录上限；深度 4、skip_dirs、. 开头目录不检查
	cfg = config.Default()
	cfg.Agents.SubMaxLines = 2
	opts.Cfg = &cfg
	repo.Write(t, "AGENTS.md", "root\n")
	for _, d := range []string{"pkg", "a/b", "a/b/c", "a/b/c/d", "node_modules/x", ".hidden", "dev_temp"} {
		repo.Write(t, d+"/AGENTS.md", "l1\nl2\nl3\n")
	}
	ok, _, out = runCheck(&opts)
	for _, want := range []string{"[INFO] AGENTS.md: 行数 1/180", "[FAIL] AGENTS.md 超限: pkg/AGENTS.md", "[FAIL] AGENTS.md 超限: a/b/AGENTS.md", "[FAIL] AGENTS.md 超限: a/b/c/AGENTS.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	for _, skip := range []string{"a/b/c/d/AGENTS.md", "node_modules/AGENTS.md", "x/AGENTS.md", ".hidden/AGENTS.md", "dev_temp/AGENTS.md"} {
		if strings.Contains(out, skip) {
			t.Errorf("不应检查 %s:\n%s", skip, out)
		}
	}
	if ok {
		t.Error("子目录超限应使 check 失败")
	}
}

func TestCheckDevTempGuard(t *testing.T) {
	repo := newSandbox(t)
	opts, _, _ := defOpts(repo)
	var ok bool
	var out string
	if ok, _, out = runCheck(&opts); !ok || !strings.Contains(out, "[OK] [5/5] dev_temp 守卫") {
		t.Fatalf("守卫应通过:\n%s", out)
	}
	// .gitignore 缺规则
	repo.Write(t, ".gitignore", "node_modules/\n")
	if ok, _, out = runCheck(&opts); ok || !strings.Contains(out, "[FAIL] 根 .gitignore 缺少 dev_temp/ 忽略规则") {
		t.Errorf("缺规则应失败:\n%s", out)
	}
	// .gitignore 缺失
	repo.Remove(t, ".gitignore")
	if ok, _, out = runCheck(&opts); ok || !strings.Contains(out, "[FAIL] 根 .gitignore 不存在") {
		t.Errorf("缺文件应失败:\n%s", out)
	}
	// 注释行不算规则
	repo.Write(t, ".gitignore", "# dev_temp/\n")
	if ok, _, out = runCheck(&opts); ok {
		t.Errorf("注释掉的规则不应生效:\n%s", out)
	}
	// 规则有效但文件被误跟踪
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "dev_temp/cache/a.bin", "x")
	repo.Git(t, "add", "-f", "dev_temp/cache/a.bin")
	if ok, _, out = runCheck(&opts); ok || !strings.Contains(out, "[FAIL] dev_temp 下有 1 个被 git 误跟踪的文件") || !strings.Contains(out, "- dev_temp/cache/a.bin") {
		t.Errorf("误跟踪应失败并列出路径:\n%s", out)
	}
	// 关闭守卫后放行
	cfg := config.Default()
	cfg.Guards.RequireDevTempIgnore = false
	opts.Cfg = &cfg
	if ok, _, out = runCheck(&opts); !ok || !strings.Contains(out, "dev_temp 守卫已关闭") {
		t.Errorf("关闭守卫应放行:\n%s", out)
	}
	// 非 Git 目录：git 执行失败属于环境错误
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, ".gitignore"), []byte("dev_temp/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg = config.Default()
	var raw bytes.Buffer
	if _, err := Check(Options{Root: plain, Cfg: &cfg, Out: &raw, ErrW: &raw}); err == nil {
		t.Error("非 Git 目录应返回环境错误")
	}
}

// guards.rules 非空时追加第 6 项"内置局部硬约束"；未勾选时输出保持 [n/5] 完全兼容。
func TestCheckRulesStep(t *testing.T) {
	repo := newSandbox(t)
	opts, out, _ := defOpts(repo)
	if ok, err, got := runCheck(&opts); !ok || err != nil || strings.Contains(got, "/6]") || strings.Contains(got, "内置") {
		t.Errorf("未勾选 rules 时不应出现第 6 项: (%v, %v)\n%s", ok, err, got)
	}

	opts.Cfg.Guards.Rules = []string{"git-lf", "no-tracked-bin"}
	ok, err, got := runCheck(&opts)
	if ok || err != nil {
		t.Fatalf("规则不通过时 Check 应返回 false: (%v, %v)\n%s", ok, err, got)
	}
	for _, want := range []string{
		"[OK] [1/6] 工单格式与状态", "[FAIL] git-lf: .gitattributes: 仓库根缺少 .gitattributes",
		"[OK] [5/6] dev_temp 守卫", "[FAIL] exdevai check 未通过 (5/6 项通过)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("输出缺少 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/5]") || strings.Contains(got, "/5 ") || strings.Contains(got, "[OK] [6/6]") {
		t.Errorf("勾选 rules 后进度应为 /6 且第 6 项不应通过:\n%s", got)
	}

	// .gitattributes 落盘后规则通过：第 6 项计入汇总
	repo.Write(t, ".gitattributes", "* text=auto eol=lf\n")
	ok, err, got = runCheck(&opts)
	if !ok || err != nil {
		t.Fatalf("规则通过后 Check 应返回 true: (%v, %v)\n%s", ok, err, got)
	}
	for _, want := range []string{
		"[OK] [6/6] 内置局部硬约束", "[OK] exdevai check 通过 (6/6)",
		"[INFO] 已启用 2 条内置规则并全部通过: git-lf, no-tracked-bin",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("输出缺少 %q:\n%s", want, got)
		}
	}
	if n := strings.Count(out.String(), "[OK] ["); n != 6 {
		t.Errorf("应恰好有 6 条步骤汇总，实际 %d:\n%s", n, out.String())
	}
}

func TestCheckRulesExcludeAndAllHits(t *testing.T) {
	repo := newSandbox(t)
	repo.Write(t, ".gitattributes", "* text=auto eol=lf\n")
	repo.Write(t, "dist/bundle.js", "const a = x ?? '/tmp/out';\n")
	repo.Commit(t, "add dist", ".gitattributes", "dist/bundle.js")

	opts, _, _ := defOpts(repo)
	opts.Cfg.Guards.Rules = []string{"git-lf", "no-tmp-hardcode", "ts-no-nullish"}
	opts.Cfg.Guards.RulesExclude = []string{"dist/**"}
	if ok, err, got := runCheck(&opts); !ok || err != nil || !strings.Contains(got, "[OK] exdevai check 通过 (6/6)") {
		t.Fatalf("rules_exclude 命中目录内的违规应被跳过: (%v, %v)\n%s", ok, err, got)
	}

	var lines []string
	for i := 0; i < 55; i++ {
		lines = append(lines, "export const v"+string(rune('a'+i%26))+" = x ?? 1;")
	}
	repo.Write(t, "src/big.ts", strings.Join(lines, "\n")+"\n")
	repo.Commit(t, "add big ts", "src/big.ts")

	ok, err, capped := runCheck(&opts)
	if ok || err != nil || strings.Count(capped, "[FAIL] ts-no-nullish: src/big.ts:") != 50 {
		t.Fatalf("默认应截断在 50 处: (%v, %v) count=%d", ok, err, strings.Count(capped, "[FAIL] ts-no-nullish: src/big.ts:"))
	}
	opts.AllHits = true
	ok, err, all := runCheck(&opts)
	if ok || err != nil || strings.Count(all, "[FAIL] ts-no-nullish: src/big.ts:") != 55 {
		t.Fatalf("AllHits 应输出全部 55 处: (%v, %v) count=%d", ok, err, strings.Count(all, "[FAIL] ts-no-nullish: src/big.ts:"))
	}
}

func TestMeasure(t *testing.T) {
	cases := []struct {
		in          string
		lines, size int
	}{
		{"", 0, 0},
		{"a", 1, 1},
		{"a\n", 1, 2},
		{"a\r\n", 1, 2},
		{"a\r\nb\n", 2, 4},
		{"a\nb", 2, 3},
		{"中文\n", 1, 7}, // 3+3 字节 + LF
		{"\n", 1, 1},
	}
	for _, c := range cases {
		lines, size := Measure([]byte(c.in))
		if lines != c.lines || size != c.size {
			t.Errorf("Measure(%q) = (%d, %d), 期望 (%d, %d)", c.in, lines, size, c.lines, c.size)
		}
	}
}

func TestAgentsFilesSymlinkAndRootOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接需要特权")
	}
	root := t.TempDir()
	write := func(rel, s string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md", "root\n")
	write("x/AGENTS.md", "x\n")
	write("agents.md", "lowercase\n") // 名称大小写敏感，按精确文件名匹配
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "AGENTS.md"), []byte("o\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	got, err := agentsFiles(root, &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"AGENTS.md", "x/AGENTS.md"}) {
		t.Errorf("agentsFiles = %q（不跟随符号链接、根优先）", got)
	}
}

func TestCheckProjectConventionsCheckSizeOffAndRuleScope(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	// 写一份故意超过 180 行的 AGENTS.md
	repo.Write(t, "AGENTS.md", strings.Repeat("line\n", 220))
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "packages/a/package.json", "{\"name\":\"@g/a\",\"version\":\"0.1.0\"}\n")
	repo.Write(t, "webview/package.json", "{\"name\":\"web\",\"private\":true,\"dependencies\":{\"@g/a\":\"link:../packages/a\"}}\n")
	repo.Git(t, "add", "--", ".")
	repo.Git(t, "commit", "-q", "-m", "seed")

	cfg, err := config.Parse([]byte(`
[project]
conventions = ["ts-pkg", "verdaccio-local"]

[agents]
check_size = false

[guards]
rules = ["ts-pkg-verdaccio"]

[rules.ts-pkg-verdaccio]
include = ["packages/**"]
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var out bytes.Buffer
	ok, err := Check(Options{Root: repo.Root, Cfg: cfg, Out: &out, ErrW: &out})
	if err != nil || !ok {
		t.Fatalf("Check = (%v, %v)\n%s", ok, err, out.String())
	}
	for _, want := range []string{
		"[INFO] 项目自选规范: ts-pkg, verdaccio-local",
		"[INFO] AGENTS.md 尺寸检查已关闭（agents.check_size = false）",
		"[OK] exdevai check 通过 (6/6)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("输出应包含 %q:\n%s", want, out.String())
		}
	}
}
