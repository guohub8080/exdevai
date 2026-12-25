package governance

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

func runScope(opts *Options) (bool, error, string) {
	opts.Out.(*bytes.Buffer).Reset()
	ok, err := Scope(*opts)
	return ok, err, opts.Out.(*bytes.Buffer).String()
}

// scopedSandbox 建一个带唯一 IN_PROGRESS 工单的沙箱，返回仓库、工单路径与工单的 base_commit。
func scopedSandbox(t *testing.T) (*gitutiltest.Repo, string, string) {
	t.Helper()
	repo := newSandbox(t)
	base := repo.HEAD(t)
	rel := writeTicket(t, repo, "w-001", "IN_PROGRESS", nil, []string{"cmd/**", "internal/**", "README.md"}, "")
	return repo, rel, base
}

// patchTicket 替换工单文件中的一段文本。
func patchTicket(t *testing.T, repo *gitutiltest.Repo, rel, old, new string) {
	t.Helper()
	content := repo.Read(t, rel)
	if !strings.Contains(content, old) {
		t.Fatalf("工单 %s 中找不到 %q", rel, old)
	}
	repo.Write(t, rel, strings.Replace(content, old, new, 1))
}

func TestScopeNoActiveTicket(t *testing.T) {
	repo := newSandbox(t)
	repo.Write(t, "AGENTS.md", "越界也无妨：没有活跃工单就不设写锁\n")
	opts, _, _ := defOpts(repo)
	ok, err, out := runScope(&opts)
	if err != nil || !ok {
		t.Fatalf("无 IN_PROGRESS 工单时应放行: (%v, %v)", ok, err)
	}
	if !strings.Contains(out, "[INFO] 无 IN_PROGRESS 活跃工单，跳过写锁校验") {
		t.Errorf("输出应提示跳过: %q", out)
	}
	// OPEN / READY_FOR_REVIEW 工单不会被自动选中
	writeTicket(t, repo, "open", "OPEN", nil, []string{"x/**"}, "")
	writeTicket(t, repo, "review", "READY_FOR_REVIEW", []string{"any"}, []string{"y/**"}, "")
	if ok, err, _ := runScope(&opts); !ok || err != nil {
		t.Errorf("非 IN_PROGRESS 工单不应触发写锁: (%v, %v)", ok, err)
	}
}

func TestScopeUniqueInProgressAutoSelected(t *testing.T) {
	repo, _, base := scopedSandbox(t)
	if base != repo.HEAD(t) {
		t.Fatal("沙箱 base 不一致")
	}
	// 写锁内：已提交改动、工作区删除、未跟踪、已暂存
	repo.Write(t, "cmd/a.go", "a\n")
	repo.Commit(t, "add cmd", "cmd/a.go")
	repo.Remove(t, "cmd/a.go")
	repo.Write(t, "internal/b.go", "b\n")
	repo.Write(t, "README.md", "r\n")
	repo.Add(t, "README.md")
	// 工单自身被修改：放行
	ticket := repo.Read(t, "handoffs/active/w-001.md")
	repo.Write(t, "handoffs/active/w-001.md", ticket+"\n补充说明\n")
	opts, _, _ := defOpts(repo)
	ok, err, out := runScope(&opts)
	if err != nil || !ok {
		t.Fatalf("写锁内的改动应通过: (%v, %v)\n%s", ok, err, out)
	}
	for _, w := range []string{"[OK] 写锁自检通过: 4 个变更路径", "工单 w-001", "base=" + base} {
		if !strings.Contains(out, w) {
			t.Errorf("输出缺少 %q:\n%s", w, out)
		}
	}
}

func TestScopeOutOfLock(t *testing.T) {
	repo, _, _ := scopedSandbox(t)
	repo.Write(t, "cmd/ok.go", "ok\n")
	repo.Commit(t, "in lock", "cmd/ok.go")
	repo.Write(t, "seed.txt", "changed\n")
	repo.Commit(t, "touch seed", "seed.txt") // 已提交：越界
	repo.Write(t, "AGENTS.md", "x\n")        // 未跟踪：越界
	repo.Write(t, "cmdx/evil.go", "x\n")     // 前缀相似但不在 cmd/ 下：越界
	repo.Write(t, "internal/deep/ok.go", "ok\n")
	repo.Write(t, "spec/README.md", "x\n")
	repo.Add(t, "spec/README.md") // 已暂存：越界
	opts, _, _ := defOpts(repo)
	ok, err, out := runScope(&opts)
	if err != nil || ok {
		t.Fatalf("越界应失败: (%v, %v)\n%s", ok, err, out)
	}
	for _, p := range []string{"- AGENTS.md", "- cmdx/evil.go", "- seed.txt", "- spec/README.md"} {
		if !strings.Contains(out, p) {
			t.Errorf("应列出全部越界路径，缺少 %q:\n%s", p, out)
		}
	}
	if strings.Contains(out, "- cmd/ok.go") {
		t.Errorf("写锁内路径不应被列为越界:\n%s", out)
	}
	if !strings.Contains(out, "[FAIL] 写锁越界: 4/") || !strings.Contains(out, "个变更路径不在工单 w-001 的 writable_paths 内") {
		t.Errorf("越界汇总不符:\n%s", out)
	}
}

func TestScopeAmbiguousNeedsExplicitTicket(t *testing.T) {
	// 真实时序：Planner 先登记另一张工单并入库，再以该提交为 base 签发 w-001
	repo := newSandbox(t)
	relB := writeTicket(t, repo, "w-002", "IN_PROGRESS", nil, []string{"docs/**"}, "")
	repo.Commit(t, "add ticket w-002", relB)
	relA := writeTicket(t, repo, "w-001", "IN_PROGRESS", nil, []string{"cmd/**", "README.md"}, "")

	opts, _, _ := defOpts(repo)
	_, err, _ := runScope(&opts)
	if err == nil || !strings.Contains(err.Error(), "存在 2 张 IN_PROGRESS 工单") || !strings.Contains(err.Error(), "w-001, w-002") || !strings.Contains(err.Error(), "EXDEVAI_TICKET") {
		t.Fatalf("多张 IN_PROGRESS 且未指定时应报错，实际: %v", err)
	}
	// 显式指定 w-001：路径（仓库根相对）、id、绝对路径均可，工单自身被放行
	for _, ref := range []string{relA, "w-001", repo.Abs(relA), "./" + relA} {
		opts, _, _ := defOpts(repo)
		opts.Ticket = ref
		if ok, err, out := runScope(&opts); !ok || err != nil {
			t.Errorf("Ticket=%q 应选中 w-001 并通过: (%v, %v)\n%s", ref, ok, err, out)
		} else if !strings.Contains(out, "工单 w-001") {
			t.Errorf("Ticket=%q 选中的工单不符:\n%s", ref, out)
		}
	}
	// 指定 w-002：同一改动集合换了一把锁——cmd/ 越界，且其他工单文件不属于"工单自身"
	repo.Write(t, "cmd/a.go", "a\n")
	opts, _, _ = defOpts(repo)
	opts.Ticket = relB
	if ok, _, out := runScope(&opts); ok || !strings.Contains(out, "- cmd/a.go") || !strings.Contains(out, "- "+relA) {
		t.Errorf("指定 w-002 时 cmd/a.go 与其他工单文件应越界:\n%s", out)
	}
	// 显式参数优先于环境变量：引用不存在的工单时按显式参数报错
	opts.Ticket, opts.EnvTicket = "nope", relA
	if _, err, _ := runScope(&opts); err == nil || !strings.Contains(err.Error(), "工单不存在: nope") {
		t.Errorf("显式 Ticket 应优先于 EnvTicket，实际: %v", err)
	}
}

func TestScopeEnvTicket(t *testing.T) {
	// 环境变量指定的工单即使不是 IN_PROGRESS 也生效
	repo := newSandbox(t)
	relOpen := writeTicket(t, repo, "w-open", "OPEN", nil, []string{"cmd/**"}, "")
	repo.Commit(t, "add ticket w-open", relOpen)
	repo.Write(t, "cmd/a.go", "a\n")
	opts, _, _ := defOpts(repo)
	if ok, _, _ := runScope(&opts); !ok {
		t.Fatal("未设置环境变量时没有 IN_PROGRESS 工单，应直接放行")
	}
	opts.EnvTicket = "w-open"
	if ok, err, out := runScope(&opts); !ok || err != nil || !strings.Contains(out, "status=OPEN") {
		t.Errorf("EnvTicket 应选中 OPEN 工单: (%v, %v)\n%s", ok, err, out)
	}
	repo.Write(t, "docs/x.md", "x\n")
	if ok, _, out := runScope(&opts); ok || !strings.Contains(out, "- docs/x.md") {
		t.Errorf("EnvTicket 工单的写锁应生效:\n%s", out)
	}
}

func TestScopeTicketPathRelativeToWorkingDir(t *testing.T) {
	repo, rel, _ := scopedSandbox(t)
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if err := os.Chdir(repo.Root); err != nil {
		t.Fatal(err)
	}
	opts, _, _ := defOpts(repo)
	opts.Ticket = rel // 相对当前目录（恰好也是仓库根）
	if ok, err, _ := runScope(&opts); !ok || err != nil {
		t.Fatalf("相对 cwd 的工单路径应可解析: (%v, %v)", ok, err)
	}
	opts.Ticket = " handoffs/active/w-001.md " // 两端空白容忍
	if ok, err, _ := runScope(&opts); !ok || err != nil {
		t.Fatalf("两端空白应被忽略: (%v, %v)", ok, err)
	}
}

func TestScopeCommits(t *testing.T) {
	repo, _, _ := scopedSandbox(t)
	repo.Write(t, "cmd/one.go", "1\n")
	first := repo.Commit(t, "one", "cmd/one.go")
	repo.Write(t, "docs/two.md", "2\n")
	second := repo.Commit(t, "two", "docs/two.md")

	// 不传 --commits：base..HEAD 里有越界的 docs/two.md
	opts, _, _ := defOpts(repo)
	if ok, _, _ := runScope(&opts); ok {
		t.Error("base..HEAD 含越界提交时应失败")
	}
	// 只校验写锁内的提交：通过
	opts, _, _ = defOpts(repo)
	opts.Commits = []string{first}
	if ok, err, out := runScope(&opts); !ok || err != nil {
		t.Fatalf("仅校验写锁内提交应通过: (%v, %v)\n%s", ok, err, out)
	}
	// 多个提交一起校验（重复 SHA 去重）：越界路径被列出
	opts.Commits = []string{first, second, first}
	ok, err, out := runScope(&opts)
	if err != nil || ok || !strings.Contains(out, "- docs/two.md") {
		t.Errorf("--commits 汇总应发现越界: (%v, %v)\n%s", ok, err, out)
	}
	// 工作区状态始终并入：即使提交都在写锁内
	repo.Write(t, "AGENTS.md", "x\n")
	opts.Commits = []string{first}
	if ok, _, out := runScope(&opts); ok || !strings.Contains(out, "- AGENTS.md") {
		t.Errorf("--commits 也应并入工作区状态:\n%s", out)
	}
}

func TestScopeWindowsStyleGlobs(t *testing.T) {
	repo := newSandbox(t)
	writeTicket(t, repo, "win-001", "IN_PROGRESS", nil, []string{`cmd\**`, `.\internal\**`}, "")
	repo.Write(t, "cmd/a.go", "a\n")
	repo.Write(t, "internal/x/b.go", "b\n")
	opts, _, _ := defOpts(repo)
	if ok, err, out := runScope(&opts); !ok || err != nil {
		t.Fatalf("Windows 风格 glob 应归一化匹配: (%v, %v)\n%s", ok, err, out)
	}
	repo.Write(t, "cmdx/c.go", "c\n")
	if ok, _, out := runScope(&opts); ok || !strings.Contains(out, "- cmdx/c.go") {
		t.Errorf("归一化后仍不应误匹配 cmdx:\n%s", out)
	}
}

func TestScopeUsageErrors(t *testing.T) {
	cases := []struct {
		name   string
		patch  func(repo *gitutiltest.Repo, rel string)
		set    func(o *Options)
		wantEr string
	}{
		{"base_commit 非法", func(repo *gitutiltest.Repo, rel string) {
			patchTicket(t, repo, rel, "base_commit: "+repo.HEAD(t), "base_commit: --output=x")
		}, nil, "不是合法的 commit SHA"},
		{"base_commit 不存在", func(repo *gitutiltest.Repo, rel string) {
			patchTicket(t, repo, rel, "base_commit: "+repo.HEAD(t), "base_commit: deadbeef")
		}, nil, "无效"},
		{"writable_paths 非法 glob", func(repo *gitutiltest.Repo, rel string) {
			patchTicket(t, repo, rel, "  - cmd/**", "  - bad/")
		}, nil, "非法"},
		{"writable_paths 为空", func(repo *gitutiltest.Repo, rel string) {
			patchTicket(t, repo, rel, "writable_paths:\n  - cmd/**\n  - internal/**\n  - README.md\n", "writable_paths: []\n")
		}, nil, "缺少 writable_paths"},
		{"--commits 注入选项", nil, func(o *Options) { o.Commits = []string{"--output=x"} }, "无效 Git 引用"},
		{"--commits 不存在", nil, func(o *Options) { o.Commits = []string{"deadbeef"} }, "不存在"},
		{"工单引用不存在", nil, func(o *Options) { o.Ticket = "nope" }, "工单不存在"},
		{"环境变量工单不存在", nil, func(o *Options) { o.EnvTicket = "nope" }, "工单不存在"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, rel, _ := scopedSandbox(t)
			if c.patch != nil {
				c.patch(repo, rel)
			}
			opts, _, _ := defOpts(repo)
			if c.set != nil {
				c.set(&opts)
			}
			ok, err, out := runScope(&opts)
			if err == nil || !strings.Contains(err.Error(), c.wantEr) {
				t.Fatalf("应报含 %q 的用法错误，实际 (%v, %v)", c.wantEr, ok, err)
			}
			if strings.Contains(out, "[OK] 写锁自检通过") {
				t.Errorf("用法错误不应输出通过: %q", out)
			}
		})
	}
	// 显式指向无法解析的工单文件
	repo, _, _ := scopedSandbox(t)
	repo.Write(t, "handoffs/active/broken.md", "not a ticket\n")
	opts, _, _ := defOpts(repo)
	opts.Ticket = "handoffs/active/broken.md"
	if _, err, _ := runScope(&opts); err == nil {
		t.Error("无法解析的工单应报错")
	}
}

// Planner 同批次签发/归档的多张工单落在 base_commit..HEAD 中时，默认 scope 自动忽略非本工单文件；
// 但工作区修改同级工单、--commits 指定提交含同级工单、或非工单文件（如 TEMPLATE.md）仍必须拦截。
func TestScopeSiblingTicketsInHistory(t *testing.T) {
	repo := newSandbox(t)
	// 1) Planner 在同一个 base 上同时签发 w-001 与 w-002，再一起提交（模拟批次发单）
	rel1 := writeTicket(t, repo, "w-001", "OPEN", nil, []string{"cmd/**"}, "")
	rel2 := writeTicket(t, repo, "w-002", "OPEN", nil, []string{"docs/**"}, "")
	repo.Commit(t, "issue w-001 and w-002", rel1, rel2)

	// 另一次归档提交也进入历史（handoffs/archive/old-001.md）
	repo.Write(t, "handoffs/archive/old-001.md", "---\nid: old-001\nstatus: CLOSED\nowner: test\nbase_commit: "+repo.HEAD(t)+"\nwritable_paths:\n  - x/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n")
	repo.Commit(t, "archive old-001", "handoffs/archive/old-001.md")

	// Worker 领取 w-001 并在自己写锁内改动：默认 scope 必须通过，且打印忽略提示
	patchTicket(t, repo, rel1, "status: OPEN", "status: IN_PROGRESS")
	repo.Write(t, "cmd/ok.go", "package cmd\n")
	opts, _, _ := defOpts(repo)
	ok, err, out := runScope(&opts)
	if err != nil || !ok {
		t.Fatalf("批次发单后干净施工默认 scope 应通过: (%v, %v)\n%s", ok, err, out)
	}
	if !strings.Contains(out, "[INFO] 已忽略 base_commit..HEAD 中的其他工单记录 (2):") ||
		!strings.Contains(out, rel2) || !strings.Contains(out, "handoffs/archive/old-001.md") {
		t.Errorf("应提示已忽略的其他工单记录:\n%s", out)
	}

	// 2) 但若 Worker 在工作区改动了同级工单 w-002：即使它也出现在 base..HEAD 中，工作区改动仍须严格拦截
	patchTicket(t, repo, rel2, "status: OPEN", "status: BLOCKED")
	ok, err, out = runScope(&opts)
	if err != nil || ok || !strings.Contains(out, "- "+rel2) {
		t.Fatalf("工作区改动同级工单必须拦截: (%v, %v)\n%s", ok, err, out)
	}
	if strings.Contains(out, "已忽略 base_commit..HEAD 中的其他工单记录 (2)") || strings.Contains(out, "其他工单记录 (1): "+rel2) {
		t.Errorf("已在工作区改动的同级工单不应被报告为已忽略:\n%s", out)
	}
	// 还原 w-002
	patchTicket(t, repo, rel2, "status: BLOCKED", "status: OPEN")

	// 3) 显式 --commits 仍对同级工单严格拦检（审计单次提交是否越界改了别人工单）
	repo.Commit(t, "worker commits ok", "cmd/ok.go", rel1)
	patchTicket(t, repo, rel2, "status: OPEN", "status: BLOCKED")
	badCommit := repo.Commit(t, "worker touches sibling ticket", rel2)
	opts, _, _ = defOpts(repo)
	opts.Commits = []string{badCommit}
	if ok, err, out := runScope(&opts); err != nil || ok || !strings.Contains(out, "- "+rel2) {
		t.Fatalf("--commits 应严格拦截同级工单改动: (%v, %v)\n%s", ok, err, out)
	}

	// 4) handoffs/TEMPLATE.md 等非工单文件绝不在豁免之列
	repo.Write(t, "handoffs/TEMPLATE.md", "modified\n")
	repo.Commit(t, "touch template", "handoffs/TEMPLATE.md")
	opts, _, _ = defOpts(repo)
	if ok, err, out := runScope(&opts); err != nil || ok || !strings.Contains(out, "- handoffs/TEMPLATE.md") {
		t.Fatalf("handoffs/TEMPLATE.md 不应被豁免: (%v, %v)\n%s", ok, err, out)
	}
}

func TestScopeWorktreeBindingPriority(t *testing.T) {
	repo := newSandbox(t)
	relA := writeTicket(t, repo, "w-001", "IN_PROGRESS", nil, []string{"cmd/**"}, "")
	relB := writeTicket(t, repo, "w-002", "IN_PROGRESS", nil, []string{"docs/**"}, "")
	repo.Commit(t, "issue two tickets", relA, relB)

	// 无绑定、无环境变量、无显式参数 → 多张 IN_PROGRESS 报错
	opts, _, _ := defOpts(repo)
	if _, err, _ := runScope(&opts); err == nil || !strings.Contains(err.Error(), "存在 2 张 IN_PROGRESS 工单") {
		t.Fatalf("无绑定时多张 IN_PROGRESS 应报错: %v", err)
	}

	// 优先级 3：写入 git-dir/exdevai_ticket 绑定 w-001 后，免传参数与环境变量即可锁定 w-001
	if _, err := BindTicket(repo.Root, "w-001"); err != nil {
		t.Fatalf("BindTicket 失败: %v", err)
	}
	repo.Write(t, "cmd/ok.go", "package cmd\n")
	opts, _, _ = defOpts(repo)
	if ok, err, out := runScope(&opts); err != nil || !ok || !strings.Contains(out, "工单 w-001") {
		t.Fatalf("绑定 w-001 后 scope 应自动选中 w-001 并通过: (%v, %v)\n%s", ok, err, out)
	}
	repo.Write(t, "docs/cross.md", "x\n")
	if ok, err, out := runScope(&opts); err != nil || ok || !strings.Contains(out, "- docs/cross.md") {
		t.Fatalf("绑定 w-001 时 docs/cross.md 应越界: (%v, %v)\n%s", ok, err, out)
	}

	// 优先级 2：EXDEVAI_TICKET 优先于绑定文件
	opts, _, _ = defOpts(repo)
	opts.EnvTicket = "w-002"
	if ok, err, out := runScope(&opts); err != nil || ok || !strings.Contains(out, "工单 w-002") || !strings.Contains(out, "- cmd/ok.go") {
		t.Fatalf("EXDEVAI_TICKET 应优先于 exdevai_ticket 绑定: (%v, %v)\n%s", ok, err, out)
	}

	// 优先级 1：显式工单参数优先于 EXDEVAI_TICKET 与绑定文件
	repo.Remove(t, "docs/cross.md")
	opts, _, _ = defOpts(repo)
	opts.Ticket = relA
	opts.EnvTicket = "w-002"
	if ok, err, out := runScope(&opts); err != nil || !ok || !strings.Contains(out, "工单 w-001") {
		t.Fatalf("显式 Ticket 应优先于 EnvTicket 与绑定文件: (%v, %v)\n%s", ok, err, out)
	}

	// 绑定文件同样接受 PARTIAL_VERIFIED 状态
	patchTicket(t, repo, relA, "status: IN_PROGRESS", "status: PARTIAL_VERIFIED")
	opts, _, _ = defOpts(repo)
	if ok, err, out := runScope(&opts); err != nil || !ok || !strings.Contains(out, "工单 w-001（status=PARTIAL_VERIFIED") {
		t.Fatalf("绑定文件应识别 PARTIAL_VERIFIED 工单: (%v, %v)\n%s", ok, err, out)
	}

	// 绑定文件指向非 IN_PROGRESS/PARTIAL_VERIFIED（如 READY_FOR_REVIEW）或不存在工单时，回退至优先级 4（唯一 IN_PROGRESS = w-002）
	patchTicket(t, repo, relA, "status: PARTIAL_VERIFIED", "status: READY_FOR_REVIEW")
	repo.Remove(t, "cmd/ok.go")
	opts, _, _ = defOpts(repo)
	if ok, err, out := runScope(&opts); err != nil || ok || !strings.Contains(out, "工单 w-002") {
		t.Fatalf("绑定工单已非 IN_PROGRESS/PARTIAL_VERIFIED 时应回退到唯一 IN_PROGRESS 工单 w-002: (%v, %v)\n%s", ok, err, out)
	}
	if _, err := BindTicket(repo.Root, "gone-999"); err != nil {
		t.Fatal(err)
	}
	opts, _, _ = defOpts(repo)
	if ok, err, out := runScope(&opts); err != nil || ok || !strings.Contains(out, "工单 w-002") {
		t.Fatalf("绑定工单不存在时应回退到唯一 IN_PROGRESS 工单 w-002: (%v, %v)\n%s", ok, err, out)
	}
}

func TestResolveVerifyBaseCommit(t *testing.T) {
	repo := newSandbox(t)
	sha1 := repo.HEAD(t)
	repo.Write(t, "f2.txt", "2\n")
	sha2 := repo.Commit(t, "second", "f2.txt")

	// 1) 无活跃工单 → ""
	if got := ResolveVerifyBaseCommit(repo.Root, ""); got != "" {
		t.Fatalf("无活跃工单应返回空串，实际 %q", got)
	}

	// 2) 唯一一张 IN_PROGRESS 工单 → 返回其 base_commit
	relA := writeTicket(t, repo, "t-a", "IN_PROGRESS", nil, []string{"cmd/**"}, "")
	patchTicket(t, repo, relA, "base_commit: "+sha2, "base_commit: "+sha1)
	if got := ResolveVerifyBaseCommit(repo.Root, ""); got != sha1 {
		t.Fatalf("唯一 IN_PROGRESS 工单期望 %q，实际 %q", sha1, got)
	}

	// 3) 多张 IN_PROGRESS 且无绑定/无 env → 静默返回 ""（绝不报错）
	relB := writeTicket(t, repo, "t-b", "IN_PROGRESS", nil, []string{"docs/**"}, "")
	if got := ResolveVerifyBaseCommit(repo.Root, ""); got != "" {
		t.Fatalf("多张 IN_PROGRESS 无绑定应静默返回空串，实际 %q", got)
	}

	// 4) 工作树绑定 t-a → 返回 sha1；绑定工单处于 PARTIAL_VERIFIED / READY_FOR_REVIEW 同样命中
	if _, err := BindTicket(repo.Root, "t-a"); err != nil {
		t.Fatal(err)
	}
	if got := ResolveVerifyBaseCommit(repo.Root, ""); got != sha1 {
		t.Fatalf("绑定 t-a 期望 %q，实际 %q", sha1, got)
	}
	for _, st := range []string{"PARTIAL_VERIFIED", "READY_FOR_REVIEW"} {
		patchTicket(t, repo, relA, "status: IN_PROGRESS", "status: "+st)
		if got := ResolveVerifyBaseCommit(repo.Root, ""); got != sha1 {
			t.Errorf("绑定工单状态为 %s 时应命中 %q，实际 %q", st, sha1, got)
		}
		patchTicket(t, repo, relA, "status: "+st, "status: IN_PROGRESS")
	}

	// 5) 绑定工单为 OPEN 时忽略绑定，回退到唯一 IN_PROGRESS（t-b -> sha2）
	patchTicket(t, repo, relA, "status: IN_PROGRESS", "status: OPEN")
	if got := ResolveVerifyBaseCommit(repo.Root, ""); got != sha2 {
		t.Fatalf("绑定工单为 OPEN 时应回退到唯一 IN_PROGRESS(t-b=%q)，实际 %q", sha2, got)
	}
	patchTicket(t, repo, relA, "status: OPEN", "status: IN_PROGRESS")

	// 6) envTicket 优先于绑定文件；envTicket 指向不存在工单时静默返回 ""（不穿透到绑定工单）
	if got := ResolveVerifyBaseCommit(repo.Root, "t-b"); got != sha2 {
		t.Fatalf("envTicket=t-b 应优先返回 %q，实际 %q", sha2, got)
	}
	if got := ResolveVerifyBaseCommit(repo.Root, "nonexistent-ticket"); got != "" {
		t.Fatalf("envTicket 指向不存在工单应静默返回空串，实际 %q", got)
	}

	// 7) 非法 SHA 或仓库中不存在的 SHA 均返回 ""
	patchTicket(t, repo, relB, "base_commit: "+sha2, "base_commit: deadbeef")
	if got := ResolveVerifyBaseCommit(repo.Root, "t-b"); got != "" {
		t.Errorf("不存在的 commit SHA 应返回空串，实际 %q", got)
	}
	patchTicket(t, repo, relB, "base_commit: deadbeef", "base_commit: --evil")
	if got := ResolveVerifyBaseCommit(repo.Root, "t-b"); got != "" {
		t.Errorf("非法 SHA 应返回空串，实际 %q", got)
	}
}
