package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

// execCLI 直接调用 run，返回退出码与 stdout / stderr。
func execCLI(stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errBuf bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

// newRepo 建一个满足治理检查的沙箱仓库。
func newRepo(t *testing.T) *gitutiltest.Repo {
	t.Helper()
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")
	return repo
}

func writeTicket(t *testing.T, repo *gitutiltest.Repo, id, status string, writable ...string) string {
	t.Helper()
	return repo.Ticket(t, id, status, writable...)
}

func TestVersionAndHelp(t *testing.T) {
	for _, args := range [][]string{{"-v"}, {"--version"}, {"version"}} {
		code, out, errOut := execCLI("", args...)
		want := "exdevai " + Version + " " + runtime.GOOS + "/" + runtime.GOARCH + "\n"
		if code != 0 || out != want || errOut != "" {
			t.Errorf("%v = (%d, %q, %q), 期望 (0, %q, \"\")", args, code, out, errOut, want)
		}
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
		if code, out, _ := execCLI("", args...); code != 0 || !strings.HasPrefix(out, "exdevai —— 跨平台多 AI 工程协作与治理 CLI") {
			t.Errorf("%v 应打印帮助并返回 0，实际 (%d, %q)", args, code, out)
		}
	}
	// 子命令帮助
	for _, cmd := range []string{"init", "sync", "check", "scope", "verify", "handoff", "hook", "knowledgebase", "rules", "skill"} {
		if code, out, _ := execCLI("", cmd, "-h"); code != 0 || !strings.HasPrefix(out, "用法: exdevai "+cmd) {
			t.Errorf("%s -h = (%d, %q)", cmd, code, out)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	repo := newRepo(t)
	cases := []struct {
		name string
		args []string
	}{
		{"无参数", nil},
		{"未知子命令", []string{"bogus"}},
		{"init 位置参数", []string{"--root", repo.Root, "init", "x"}},
		{"未知选项", []string{"--root", repo.Root, "check", "--strict"}},
		{"check 位置参数", []string{"--root", repo.Root, "check", "x"}},
		{"布尔选项带值", []string{"--root", repo.Root, "check", "--no-strict-size=yes"}},
		{"取值选项缺值", []string{"--root", repo.Root, "scope", "--commits"}},
		{"取值选项空值", []string{"--root", repo.Root, "scope", "--commits", " "}},
		{"scope 多个位置参数", []string{"--root", repo.Root, "scope", "a", "b"}},
		{"verify 缺 target", []string{"--root", repo.Root, "verify"}},
		{"verify 多个 target", []string{"--root", repo.Root, "verify", "a", "b"}},
		{"handoff 缺子命令", []string{"--root", repo.Root, "handoff"}},
		{"handoff 未知子命令", []string{"--root", repo.Root, "handoff", "fly"}},
		{"handoff status 带参数", []string{"--root", repo.Root, "handoff", "status", "x"}},
		{"handoff new 缺 id", []string{"--root", repo.Root, "handoff", "new"}},
		{"handoff close 缺 id", []string{"--root", repo.Root, "handoff", "close"}},
		{"hook 缺类型", []string{"--root", repo.Root, "hook"}},
		{"hook 未知类型", []string{"--root", repo.Root, "hook", "post-commit"}},
		{"agent-guard 带参数", []string{"--root", repo.Root, "hook", "agent-guard", "x"}},
		{"--root 缺值", []string{"--root"}},
		{"--root 空值", []string{"--root", "=", "check"}},
		{"--root 不存在", []string{"--root", filepath.Join(t.TempDir(), "nope"), "check"}},
		{"--root 是文件", []string{"--root", repo.Abs(".gitignore"), "check"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, _, errOut := execCLI("", c.args...)
			if code != 2 || !strings.HasPrefix(errOut, "[ERROR] ") {
				t.Errorf("应返回 2 并输出 [ERROR]，实际 (%d, %q)", code, errOut)
			}
		})
	}
	// 非 Git 目录：除 hook 外一律 exit 2
	plain := t.TempDir()
	if code, _, errOut := execCLI("", "--root", plain, "check"); code != 2 || !strings.Contains(errOut, "[ERROR]") {
		t.Errorf("非 Git 目录 check 应为 2: (%d, %q)", code, errOut)
	}
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if err := os.Chdir(plain); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := execCLI("", "check"); code != 2 || !strings.Contains(errOut, "不在 Git 仓库内") {
		t.Errorf("不在仓库内且未指定 --root 应为 2: (%d, %q)", code, errOut)
	}
}

func TestRootFlagPositions(t *testing.T) {
	repo := newRepo(t)
	// --root 可出现在子命令之前、之后，或用 = 赋值；覆盖自动发现结果
	sub := filepath.Join(repo.Root, "handoffs")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--root", repo.Root, "handoff", "status"},
		{"handoff", "status", "--root", repo.Root},
		{"handoff", "--root=" + repo.Root, "status"},
	} {
		if code, out, errOut := execCLI("", args...); code != 0 || !strings.Contains(out, "[INFO] 无活跃工单") {
			t.Errorf("%v = (%d, %q, %q)", args, code, out, errOut)
		}
	}
	// 显式 --root 指向仓库子目录时以该目录为根（handoffs 不存在 → 同样是无活跃工单）
	if code, out, _ := execCLI("", "--root", sub, "handoff", "status"); code != 0 || !strings.Contains(out, "[INFO] 无活跃工单") {
		t.Errorf("--root 子目录 = (%d, %q)", code, out)
	}
}

func TestCheckExitCodes(t *testing.T) {
	repo := newRepo(t)
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	if code, out, _ := run("check"); code != 0 || !strings.Contains(out, "[OK] exdevai check 通过 (5/5)") {
		t.Errorf("干净的仓库应返回 0: (%d, %q)", code, out)
	}
	// 违规 → 1，且汇总输出全部失败项
	repo.Write(t, "AGENTS.md", strings.Repeat("x\n", 200))
	repo.Remove(t, ".gitignore")
	code, out, _ := run("check")
	if code != 1 {
		t.Errorf("存在违规应返回 1，实际 %d:\n%s", code, out)
	}
	for _, want := range []string{"[FAIL] AGENTS.md 超限", "[FAIL] 根 .gitignore 不存在", "[FAIL] exdevai check 未通过 (3/5 项通过)"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	// --no-strict-size 只降级尺寸项
	if code, out, _ := run("check", "--no-strict-size"); code != 1 || !strings.Contains(out, "[INFO] AGENTS.md 超限") || !strings.Contains(out, "未通过 (4/5") {
		t.Errorf("--no-strict-size 应仅降级尺寸项: (%d, %q)", code, out)
	}
	repo.Write(t, ".gitignore", "dev_temp/\n")
	if code, _, _ := run("check", "--no-strict-size"); code != 0 {
		t.Errorf("非严格模式下应通过: %d", code)
	}
	// 配置语法错误 / 未知键 → 2
	repo.Write(t, "exdevai.toml", "[agents]\nroot_max_lines = 1\nroot_max_lines = 2\n")
	if code, _, errOut := run("check"); code != 2 || !strings.Contains(errOut, "[ERROR] exdevai.toml: 第 3 行: 重复键") {
		t.Errorf("配置语法错误应为 2: (%d, %q)", code, errOut)
	}
	repo.Write(t, "exdevai.toml", "[guards]\nblock_push = true\n")
	if code, _, errOut := run("check"); code != 2 || !strings.Contains(errOut, "未知配置键 guards.block_push") {
		t.Errorf("未知配置键应为 2: (%d, %q)", code, errOut)
	}
	repo.Remove(t, "exdevai.toml")
	// 无配置文件时使用默认值
	repo.Remove(t, "AGENTS.md")
	if code, _, _ := run("check"); code != 0 {
		t.Errorf("缺失 exdevai.toml 应回落默认值并通过: %d", code)
	}
}

func TestScopeExitCodes(t *testing.T) {
	repo := newRepo(t)
	seed := repo.HEAD(t)
	relA := writeTicket(t, repo, "w-001", "IN_PROGRESS", "cmd/**")
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	if code, out, _ := run("scope"); code != 0 || !strings.Contains(out, "工单 w-001") {
		t.Errorf("写锁内应返回 0: (%d, %q)", code, out)
	}
	repo.Write(t, "AGENTS.md", "x\n")
	code, out, _ := run("scope", "handoffs/active/w-001.md")
	if code != 1 || !strings.Contains(out, "- AGENTS.md") {
		t.Errorf("越界应返回 1 并列出路径: (%d, %q)", code, out)
	}
	if code, _, errOut := run("scope", "w-001", "--commits", "deadbeef"); code != 2 || !strings.Contains(errOut, "[ERROR] 无效 Git 引用") {
		t.Errorf("无效引用应为 2: (%d, %q)", code, errOut)
	}
	// 多张 IN_PROGRESS：未指定 → 2；显式参数或 EXDEVAI_TICKET → 按指定工单校验
	// （先入库另一张工单，再把 w-001 的 base 同步到该提交，模拟 Planner 的真实时序）
	relB := writeTicket(t, repo, "w-002", "IN_PROGRESS", "docs/**")
	repo.Commit(t, "add ticket w-002", relB)
	repo.Write(t, relA, strings.Replace(repo.Read(t, relA), "base_commit: "+seed, "base_commit: "+repo.HEAD(t), 1))
	repo.Remove(t, "AGENTS.md")
	if code, _, errOut := run("scope", "w-001"); code != 0 {
		t.Errorf("显式指定工单后应通过: (%d, %q)", code, errOut)
	}
	t.Setenv("EXDEVAI_TICKET", "w-002")
	if code, out, _ := run("scope"); code != 1 || !strings.Contains(out, "- handoffs/active/w-001.md") {
		t.Errorf("EXDEVAI_TICKET 指定的工单写锁应生效: (%d, %q)", code, out)
	}
	t.Setenv("EXDEVAI_TICKET", "")
	if code, _, errOut := run("scope"); code != 2 || !strings.Contains(errOut, "存在 2 张 IN_PROGRESS 工单") {
		t.Errorf("多张 IN_PROGRESS 未指定应为 2: (%d, %q)", code, errOut)
	}
}

func TestVerifyExitCodes(t *testing.T) {
	repo := newRepo(t)
	badCmd := "echo boom; exit 3"
	if runtime.GOOS == "windows" {
		badCmd = "echo boom & exit /b 3"
	}
	repo.Write(t, "exdevai.toml", "[verify.ok]\nsteps = [ { cmd = \"echo fine\" } ]\n[verify.bad]\nsteps = [ { cmd = \""+badCmd+"\" }, { cmd = \"echo never\" } ]\n")
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	if code, out, _ := run("verify", "ok"); code != 0 || !strings.HasPrefix(out, "[env] os="+runtime.GOOS+"/"+runtime.GOARCH+" git="+repo.HEAD(t)+"\n") || !strings.Contains(out, "==> [1. echo fine]") {
		t.Errorf("verify ok = (%d, %q)", code, out)
	}
	code, out, errOut := run("verify", "bad")
	if code != 3 {
		t.Errorf("verify 应原样透传步骤退出码 3，实际 %d", code)
	}
	if !strings.Contains(errOut, "==> [1] rc=3 FAILED (") || !strings.Contains(out, "boom") || strings.Contains(out, "never") {
		t.Errorf("失败行应在 stderr 且不再执行后续步骤: out=%q err=%q", out, errOut)
	}
	if code, out, errOut := run("verify", "nope"); code != 2 || !strings.Contains(out, "[INFO] 可用 targets: ok, bad") || !strings.Contains(errOut, "[ERROR] 未定义的 verify target: nope") {
		t.Errorf("未定义 target 应为 2 并列出可用项: (%d, %q, %q)", code, out, errOut)
	}
}

func TestHandoffCommands(t *testing.T) {
	repo := newRepo(t)
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	if code, out, _ := run("handoff", "status"); code != 0 || out != "[INFO] 无活跃工单\n" {
		t.Errorf("status = (%d, %q)", code, out)
	}
	code, out, errOut := run("handoff", "new", "core-002-x", "--owner", "planner-bot", "--platforms", "macos, windows", "--write", "cmd/**, internal/**")
	if code != 0 || !strings.Contains(out, "[OK] 已创建工单: handoffs/active/core-002-x.md") {
		t.Fatalf("new = (%d, %q, %q)", code, out, errOut)
	}
	code, out, _ = run("handoff", "status")
	want := "| core-002-x | OPEN | planner-bot | macos,windows | cmd/**, internal/** |\n"
	if code != 0 || !strings.Contains(out, want) {
		t.Errorf("status 应列出新建工单: (%d, %q)", code, out)
	}
	if code, _, errOut := run("handoff", "new", "core-002-x"); code != 2 || !strings.Contains(errOut, "工单已存在") {
		t.Errorf("重复 new 应为 2: (%d, %q)", code, errOut)
	}
	// 选项写在 id 之前也可以
	if code, _, _ := run("handoff", "new", "--owner", "someone", "misc-001-y"); code != 0 {
		t.Errorf("选项在前应同样可用: %d", code)
	}
	if code, out, _ := run("handoff", "close", "handoffs/active/misc-001-y.md"); code != 0 || !strings.Contains(out, "工单已归档") {
		t.Errorf("close = (%d, %q)", code, out)
	}
	if code, _, errOut := run("handoff", "close", "misc-001-y"); code != 2 || !strings.Contains(errOut, "工单不存在") {
		t.Errorf("重复 close 应为 2: (%d, %q)", code, errOut)
	}
	// 归档后的工单 status 为 CLOSED，且剩余工单可通过治理检查
	tk, err := frontmatter.LoadTicket(repo.Abs("handoffs/archive/misc-001-y.md"))
	if err != nil || tk.Status != frontmatter.StatusClosed {
		t.Errorf("归档工单状态不符: (%+v, %v)", tk, err)
	}
	if code, _, _ := run("check"); code != 0 {
		t.Errorf("签发工单后 check 应通过: %d", code)
	}
	// --depends + close --refresh-dependents + sync-base CLI 闭环
	if code, out, errOut := run("handoff", "new", "core-003-down", "--depends", "core-002-x", "--write", "docs/**"); code != 0 || !strings.Contains(out, "core-003-down.md") {
		t.Fatalf("new --depends = (%d, %q, %q)", code, out, errOut)
	}
	if code, out, _ := run("handoff", "status"); code != 0 || !strings.Contains(out, "WAIT (core-002-x:OPEN)") {
		t.Errorf("status 应展示 WAIT 依赖: (%d, %q)", code, out)
	}
	repo.Write(t, "cmd/new.go", "package cmd\n")
	nextHead := repo.Commit(t, "advance head", "cmd/new.go")
	if code, out, errOut := run("handoff", "close", "core-002-x", "--refresh-dependents"); code != 0 || !strings.Contains(out, "已刷新工单 base_commit") {
		t.Fatalf("close --refresh-dependents = (%d, %q, %q)", code, out, errOut)
	}
	if code, out, _ := run("handoff", "status"); code != 0 || !strings.Contains(out, "READY (core-002-x)") {
		t.Errorf("close 后 status 应展示 READY: (%d, %q)", code, out)
	}
	if tk3, err := frontmatter.LoadTicket(repo.Abs("handoffs/active/core-003-down.md")); err != nil || tk3.BaseCommit != nextHead {
		t.Errorf("core-003-down base_commit = %q, 期望 %q (err=%v)", tk3.BaseCommit, nextHead, err)
	}
	repo.Write(t, "cmd/new2.go", "package cmd\n")
	head3 := repo.Commit(t, "advance head 2", "cmd/new2.go")
	if code, out, errOut := run("handoff", "sync-base", "--all"); code != 0 || !strings.Contains(out, head3) {
		t.Fatalf("handoff sync-base --all = (%d, %q, %q)", code, out, errOut)
	}
	if code, _, _ := run("handoff", "sync-base"); code != 2 {
		t.Errorf("sync-base 缺参数应返回 2，实际 %d", code)
	}
}

func TestSyncAndLocalVerifyCLI(t *testing.T) {
	repo := newRepo(t)
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	if code, _, errOut := run("init", "--all"); code != 0 {
		t.Fatalf("init --all = (%d, %q)", code, errOut)
	}
	const customTOML = "[verify.localtest]\nsteps = [ { cmd = \"exdevai-local-tool\" } ]\n"
	repo.Write(t, "exdevai.toml", customTOML)
	repo.Write(t, ".agents/skills/exdevai/SKILL.md", "stale skill\n")

	// sync 刷新 Skill 但绝不改写 exdevai.toml
	if code, out, errOut := run("sync"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已同步: .agents/skills/exdevai/SKILL.md") {
		t.Fatalf("sync = (%d, %q, %q)", code, out, errOut)
	}
	if repo.Read(t, "exdevai.toml") != customTOML {
		t.Fatalf("sync 不得改动 exdevai.toml")
	}
	if code, _, _ := run("sync", "extra"); code != 2 {
		t.Errorf("sync 带位置参数应返回 2，实际 %d", code)
	}

	// dev_temp/exdevai.local.toml 通过 prepend_path 注入临时工具目录并实际执行成功
	toolDir := filepath.Join(repo.Root, "dev_temp", "local_bin")
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	toolPath := filepath.Join(toolDir, "exdevai-local-tool")
	toolBody := "#!/bin/sh\necho local-ok\n"
	if runtime.GOOS == "windows" {
		toolPath += ".cmd"
		toolBody = "@echo local-ok\r\n"
	}
	if err := os.WriteFile(toolPath, []byte(toolBody), 0o755); err != nil {
		t.Fatal(err)
	}
	repo.Write(t, "dev_temp/exdevai.local.toml", "[verify.localtest]\nprepend_path = [\"dev_temp/local_bin\"]\n")
	code, out, errOut := run("verify", "localtest")
	if code != 0 || errOut != "" || !strings.Contains(out, "prepend_path=1, local=dev_temp/exdevai.local.toml") {
		t.Fatalf("verify 叠加 dev_temp/exdevai.local.toml 失败: (%d, %q, %q)", code, out, errOut)
	}
	if strings.Contains(out, "local_bin") {
		t.Errorf("verify 输出不应泄露本机路径: %q", out)
	}
}

func TestInitCommand(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	code, out, errOut := execCLI("", "--root", repo.Root, "init", "--hooks")
	if code != 0 || !strings.Contains(out, "[OK] 已创建: exdevai.toml") || !strings.Contains(out, "请执行以激活 Git Hooks") {
		t.Fatalf("init = (%d, %q, %q)", code, out, errOut)
	}
	if code, out, _ := execCLI("", "--root", repo.Root, "init"); code != 0 || !strings.Contains(out, "[INFO] 已存在，跳过: exdevai.toml") {
		t.Errorf("二次 init 应跳过已有文件: (%d, %q)", code, out)
	}
	// 初始化后仓库通过治理检查，且 verify.docs 可用
	if code, out, errOut := execCLI("", "--root", repo.Root, "check"); code != 0 {
		t.Errorf("init 后 check 应通过: (%d, %q, %q)", code, out, errOut)
	}
}

func TestHookExitCodes(t *testing.T) {
	repo := newRepo(t)
	run := func(stdin string, args ...string) (int, string, string) {
		return execCLI(stdin, append([]string{"--root", repo.Root}, args...)...)
	}
	writeTicket(t, repo, "w-001", "IN_PROGRESS", "cmd/**")
	repo.Write(t, "cmd/a.go", "a\n")
	repo.Add(t, "cmd/a.go")
	if code, _, _ := run("", "hook", "pre-commit"); code != 0 {
		t.Errorf("暂存区在写锁内应返回 0: %d", code)
	}
	repo.Write(t, "AGENTS.md", "x\n")
	repo.Add(t, "AGENTS.md")
	if code, _, errOut := run("", "hook", "pre-commit"); code != 1 || !strings.Contains(errOut, "[BLOCKED] 暂存区含越界路径") {
		t.Errorf("暂存区越界应返回 1 并输出 [BLOCKED]: (%d, %q)", code, errOut)
	}
	// check 不通过：同样是 1
	repo.Remove(t, ".gitignore")
	if code, _, _ := run("", "hook", "pre-commit"); code != 1 {
		t.Errorf("治理检查失败应返回 1: %d", code)
	}
	repo.Write(t, ".gitignore", "dev_temp/\n")

	if code, _, errOut := run("", "hook", "pre-push", "origin", "https://example.invalid/x.git"); code != 1 || !strings.Contains(errOut, "[BLOCKED] 禁止 AI 执行 git push") {
		t.Errorf("pre-push 应返回 1 并输出 [BLOCKED]: (%d, %q)", code, errOut)
	}
	t.Setenv("EXDEVAI_ALLOW_PUSH", "1")
	if code, out, _ := run("", "hook", "pre-push"); code != 0 || !strings.Contains(out, "已获人类放行") {
		t.Errorf("EXDEVAI_ALLOW_PUSH=1 应放行: (%d, %q)", code, out)
	}
	t.Setenv("EXDEVAI_ALLOW_PUSH", "")
	repo.Write(t, "exdevai.toml", "[guards]\nblock_ai_push = false\n")
	if code, _, _ := run("", "hook", "pre-push"); code != 0 {
		t.Errorf("guards.block_ai_push=false 应放行: %d", code)
	}
	repo.Remove(t, "exdevai.toml")

	// agent-guard：拦截固定 exit 2
	push := `{"tool_name":"Bash","tool_input":{"command":"git push"}}`
	if code, _, errOut := run(push, "hook", "agent-guard"); code != 2 || !strings.Contains(errOut, "[BLOCKED] 禁止 AI 执行 git push") {
		t.Errorf("agent-guard 拦截 git push 应返回 2: (%d, %q)", code, errOut)
	}
	write := `{"tool_name":"Write","tool_input":{"file_path":"AGENTS.md","content":"x"}}`
	if code, _, errOut := run(write, "hook", "agent-guard"); code != 2 || !strings.Contains(errOut, "[BLOCKED] 路径越过工单写锁: AGENTS.md") {
		t.Errorf("agent-guard 拦截越界写入应返回 2: (%d, %q)", code, errOut)
	}
	if code, _, errOut := run("", "hook", "agent-guard"); code != 2 || !strings.Contains(errOut, "[ERROR] stdin 为空") {
		t.Errorf("空 stdin 应返回 2: (%d, %q)", code, errOut)
	}
	if code, _, errOut := run("not json", "hook", "agent-guard"); code != 2 || !strings.Contains(errOut, "不是合法 JSON") {
		t.Errorf("非 JSON 应返回 2: (%d, %q)", code, errOut)
	}
	ok := `{"tool_name":"Write","tool_input":{"file_path":"cmd/b.go"}}`
	if code, out, errOut := run(ok, "hook", "agent-guard"); code != 0 || out != "" || errOut != "" {
		t.Errorf("放行时应静默返回 0: (%d, %q, %q)", code, out, errOut)
	}
	// 非 Git 目录：不做写锁检查，但命令守卫仍生效
	plain := t.TempDir()
	if code, _, _ := execCLI(write, "--root", plain, "hook", "agent-guard"); code != 0 {
		t.Errorf("非 Git 目录不应因写锁拦截: %d", code)
	}
	if code, _, _ := execCLI(push, "--root", plain, "hook", "agent-guard"); code != 2 {
		t.Errorf("非 Git 目录仍应拦截 git push: %d", code)
	}
}

// 端到端：用真实二进制在沙箱仓库里初始化并激活 Git Hooks，验证 git commit / pre-push 确实被物理拦截。
func TestGitHooksEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 钩子脚本仅在类 Unix 平台验证端到端行为")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("未找到 go 工具链，跳过端到端测试")
	}
	binDir := t.TempDir()
	bin := filepath.Join(binDir, "exdevai")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("构建 exdevai 失败: %v\n%s", err, out)
	}
	repo := gitutiltest.NewRepo(t)
	// 让钩子脚本中的 exdevai 解析到刚构建的二进制（只影响沙箱子进程，不改全局 PATH）
	repo.Env = append(repo.Env, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	exdevai := func(args ...string) (int, string) {
		cmd := exec.Command(bin, args...)
		cmd.Dir = repo.Root
		cmd.Env = repo.Environ()
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), string(out)
		}
		t.Fatalf("运行 exdevai 失败: %v", err)
		return -1, ""
	}

	if code, out := exdevai("init", "--hooks", "--activate-hooks"); code != 0 {
		t.Fatalf("init 失败 (%d):\n%s", code, out)
	}
	if hp := repo.Git(t, "config", "--get", "core.hooksPath"); hp != ".githooks" {
		t.Fatalf("core.hooksPath = %q", hp)
	}

	// 1) 尚无活跃工单：脚手架文件可正常提交（钩子执行 check 并放行）
	repo.Add(t, ".gitignore", ".gitattributes", "exdevai.toml", "handoffs")
	if out, code := repo.Run(t, "commit", "-q", "-m", "scaffold"); code != 0 || !strings.Contains(out, "exdevai check 通过 (5/5)") {
		t.Fatalf("无活跃工单时的提交应放行 (rc=%d):\n%s", code, out)
	}
	scaffold := repo.HEAD(t)

	// 2) 签发 IN_PROGRESS 工单并入库（工单自身可暂存）
	ticket := writeTicket(t, repo, "w-001", "IN_PROGRESS", "cmd/**")
	repo.Add(t, ticket)
	if out, code := repo.Run(t, "commit", "-q", "-m", "ticket"); code != 0 {
		t.Fatalf("工单提交应放行 (rc=%d):\n%s", code, out)
	}
	issued := repo.HEAD(t)

	// 3) 暂存写锁外的文件：git commit 被物理拦截，HEAD 不变
	repo.Write(t, "AGENTS.md", "宪法\n")
	repo.Add(t, "AGENTS.md")
	out, code := repo.Run(t, "commit", "-q", "-m", "evil")
	if code == 0 {
		t.Fatalf("越界提交应被 pre-commit 拦截:\n%s", out)
	}
	if !strings.Contains(out, "[BLOCKED] 暂存区含越界路径") || !strings.Contains(out, "- AGENTS.md") {
		t.Errorf("拦截输出不符:\n%s", out)
	}
	if repo.HEAD(t) != issued {
		t.Error("被拦截后 HEAD 不应前进")
	}

	// 4) 只暂存写锁内文件：放行
	repo.Git(t, "reset", "-q", "HEAD")
	repo.Remove(t, "AGENTS.md")
	repo.Write(t, "cmd/a.go", "package cmd\n")
	repo.Add(t, "cmd/a.go")
	if out, code := repo.Run(t, "commit", "-q", "-m", "feat"); code != 0 {
		t.Fatalf("写锁内提交应放行 (rc=%d):\n%s", code, out)
	}
	if repo.HEAD(t) == issued {
		t.Error("放行后 HEAD 应前进")
	}
	if scaffold == issued {
		t.Error("脚手架提交应已入库")
	}

	// 5) pre-push 钩子脚本：直接执行脚本验证拦截与人类放行（绝不真正 push）
	hook := filepath.Join(repo.Root, ".githooks", "pre-push")
	runHook := func(extraEnv ...string) (int, string) {
		cmd := exec.Command(hook, "origin", "https://example.invalid/repo.git")
		cmd.Dir = repo.Root
		cmd.Env = append(repo.Environ(), extraEnv...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), string(out)
		}
		t.Fatalf("运行 pre-push 钩子失败: %v", err)
		return -1, ""
	}
	if code, out := runHook(); code != 1 || !strings.Contains(out, "[BLOCKED] 禁止 AI 执行 git push（人类推送请设置 EXDEVAI_ALLOW_PUSH=1 或加 --no-verify）") {
		t.Errorf("pre-push 钩子应返回 1 并拦截 (rc=%d):\n%s", code, out)
	}
	if code, out := runHook("EXDEVAI_ALLOW_PUSH=1"); code != 0 {
		t.Errorf("EXDEVAI_ALLOW_PUSH=1 时 pre-push 钩子应放行 (rc=%d):\n%s", code, out)
	}
	// 未安装 exdevai 时钩子以 2 失败，不会静默放行
	noExdevai := exec.Command(hook, "origin", "url")
	noExdevai.Dir = repo.Root
	noExdevai.Env = append(repo.Environ(), "PATH="+filepath.Join(t.TempDir(), "empty"))
	if out, err := noExdevai.CombinedOutput(); err == nil {
		t.Errorf("缺少 exdevai 时钩子不应放行:\n%s", out)
	} else {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 2 {
			t.Errorf("缺少 exdevai 时钩子应返回 2，实际: %v\n%s", err, out)
		}
	}
}

func TestV053CLIFeatures(t *testing.T) {
	t.Run("agent-guard 原生文件写入工具 /tmp 硬拦截返回退出码 2", func(t *testing.T) {
		repo := newRepo(t)
		run := func(stdin string, args ...string) (int, string, string) {
			return execCLI(stdin, append([]string{"--root", repo.Root}, args...)...)
		}
		for _, payload := range []string{
			`{"tool_name":"Write","tool_input":{"file_path":"/tmp/x.txt","content":"a"}}`,
			`{"tool_name":"Edit","tool_input":{"file_path":"/private/tmp/ivtest.go","old_string":"a","new_string":"b"}}`,
			`{"tool_name":"NotebookEdit","tool_input":{"notebook_path":"/tmp/nb.ipynb"}}`,
			`{"tool_name":"write_file","tool_input":{"Path":"/tmp/a.txt"}}`,
		} {
			code, _, errOut := run(payload, "hook", "agent-guard")
			if code != 2 || !strings.Contains(errOut, "[BLOCKED]") || !strings.Contains(errOut, "dev_temp/") {
				t.Errorf("原生文件工具写 /tmp 应返回 exit 2 并提示 dev_temp/: payload=%s got=(%d, %q)", payload, code, errOut)
			}
		}
		// 仓库内 dev_temp/ 合法路径放行（exit 0）
		if code, _, errOut := run(`{"tool_name":"Write","tool_input":{"file_path":"dev_temp/ivtest.go"}}`, "hook", "agent-guard"); code != 0 || errOut != "" {
			t.Errorf("写仓库 dev_temp/ 应放行 (0): (%d, %q)", code, errOut)
		}
	})

	t.Run("handoff claim CLI 与 worktree 隔离绑定及用法校验", func(t *testing.T) {
		repo := newRepo(t)
		repo.Git(t, "config", "user.name", "exdevai-test")
		repo.Git(t, "config", "user.email", "exdevai-test@example.invalid")
		run := func(args ...string) (int, string, string) {
			return execCLI("", append([]string{"--root", repo.Root}, args...)...)
		}
		if code, _, errOut := run("handoff", "new", "c-001", "--write", "cmd/**"); code != 0 {
			t.Fatalf("new c-001 失败: (%d, %q)", code, errOut)
		}
		if code, _, errOut := run("handoff", "new", "c-002", "--write", "docs/**"); code != 0 {
			t.Fatalf("new c-002 失败: (%d, %q)", code, errOut)
		}
		repo.Commit(t, "issue tickets", "handoffs/active/c-001.md", "handoffs/active/c-002.md")

		// 用法错误一律返回 exit 2
		for _, badArgs := range [][]string{
			{"handoff", "claim"},
			{"handoff", "claim", "c-001", "extra"},
			{"handoff", "claim", "c-001", "--branch", "work/x"},
			{"handoff", "claim", "c-001", "--worktree="},
			{"handoff", "claim", "c-001", "--commit=yes"},
			{"handoff", "claim", "c-001", "--unknown"},
		} {
			if code, _, errOut := run(badArgs...); code != 2 || !strings.HasPrefix(errOut, "[ERROR]") {
				t.Errorf("%v 应报用法错误 exit 2，实际 (%d, %q)", badArgs, code, errOut)
			}
		}

		// --worktree 写在 <id> 之前（不带目录走默认 dev_temp/worktrees/c-001）+ --commit
		if code, out, errOut := run("handoff", "claim", "--worktree", "--owner", "ai-1", "--commit", "c-001"); code != 0 || errOut != "" || !strings.Contains(out, "dev_temp/worktrees/c-001") {
			t.Fatalf("claim c-001 --worktree 失败: (%d, %q, %q)", code, out, errOut)
		}
		// --worktree=<dir> + --branch + --commit
		if code, out, errOut := run("handoff", "claim", "c-002", "--worktree=dev_temp/worktrees/c2", "--branch", "feat/c2", "--commit"); code != 0 || errOut != "" || !strings.Contains(out, "feat/c2") {
			t.Fatalf("claim c-002 --worktree=dir 失败: (%d, %q, %q)", code, out, errOut)
		}

		// 在 worktree 1 中运行 scope 与 hook pre-commit（不传 EXDEVAI_TICKET）
		wt1 := filepath.Join(repo.Root, "dev_temp", "worktrees", "c-001")
		if code, out, errOut := execCLI("", "--root", wt1, "scope"); code != 0 || !strings.Contains(out, "工单 c-001") {
			t.Fatalf("wt1 scope 应自动选中 c-001: (%d, %q, %q)", code, out, errOut)
		}
		if code, out, errOut := execCLI("", "--root", wt1, "handoff", "close", "c-001"); code != 0 || !strings.Contains(out, "已清理当前工作树工单绑定: c-001") {
			t.Fatalf("wt1 close 应自动清理绑定: (%d, %q, %q)", code, out, errOut)
		}
	})

	t.Run("no-manual-path-concat 与 [rules.<name>] 目录过滤通过 CLI check 生效", func(t *testing.T) {
		repo := newRepo(t)
		repo.Write(t, "exdevai.toml", `
[guards]
rules = ["no-manual-path-concat"]

[rules.no-manual-path-concat]
exclude = ["legacy/**"]
`)
		repo.Write(t, "legacy/old.go", "package legacy\nimport \"os\"\nfunc f() { os.ReadFile(\"a/b\") }\n")
		repo.Write(t, "src/ok.go", "package src\nimport (\"os\"; \"path/filepath\")\nfunc f(d string) { os.ReadFile(filepath.Join(d, \"b\")) }\n")
		repo.Commit(t, "seed", "exdevai.toml", "legacy/old.go", "src/ok.go")
		if code, out, errOut := execCLI("", "--root", repo.Root, "check"); code != 0 || errOut != "" {
			t.Fatalf("排除 legacy/** 后 check 应通过: (%d, %q, %q)", code, out, errOut)
		}
		repo.Write(t, "src/bad.go", "package src\nimport \"os\"\nfunc g(d string) { os.ReadFile(d + \"/x\") }\n")
		repo.Add(t, "src/bad.go")
		if code, out, _ := execCLI("", "--root", repo.Root, "check"); code != 1 || !strings.Contains(out, "[FAIL] no-manual-path-concat: src/bad.go:3:") {
			t.Fatalf("src/bad.go 违规应返回 1: (%d, %q)", code, out)
		}
	})

	t.Run("sync --skill 同步新版内置 SKILL.md", func(t *testing.T) {
		repo := newRepo(t)
		if code, out, errOut := execCLI("", "--root", repo.Root, "sync", "--skill"); code != 0 || errOut != "" || !strings.Contains(out, "SKILL.md") {
			t.Fatalf("sync --skill 失败: (%d, %q, %q)", code, out, errOut)
		}
		got := repo.Read(t, ".agents/skills/exdevai/SKILL.md")
		if !strings.Contains(got, "exdevai handoff claim") || !strings.Contains(got, "no-manual-path-concat") {
			t.Errorf("sync --skill 落盘内容缺少 v0.5.3 新指引:\n%s", got)
		}
	})
}

func TestV054CLIFeatures(t *testing.T) {
	t.Run("handoff doctor / abort / next / status --json / close --unlock-dependents 端到端闭环", func(t *testing.T) {
		repo := newRepo(t)
		repo.Git(t, "config", "user.name", "exdevai-test")
		repo.Git(t, "config", "user.email", "exdevai-test@example.invalid")
		run := func(args ...string) (int, string, string) {
			return execCLI("", append([]string{"--root", repo.Root}, args...)...)
		}

		// 用法错误一律 exit 2
		for _, bad := range [][]string{
			{"handoff", "doctor", "extra"},
			{"handoff", "doctor", "--stale", "not-a-dur"},
			{"handoff", "doctor", "--stale", "0s"},
			{"handoff", "doctor", "--stale", "-1h"},
			{"handoff", "status", "--stale", "bad"},
			{"handoff", "next", "extra"},
			{"handoff", "abort"},
			{"handoff", "abort", "--orphans", "w-1"},
			{"handoff", "abort", "a", "b"},
		} {
			if code, _, errOut := run(bad...); code != 2 || !strings.HasPrefix(errOut, "[ERROR]") {
				t.Errorf("%v 应返回用法错误 exit 2，实际 (%d, %q)", bad, code, errOut)
			}
		}

		// 健康仓库：doctor 返回 0
		if code, out, errOut := run("handoff", "doctor"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] handoff doctor 检查通过") {
			t.Fatalf("健康仓库 doctor 应返回 0: (%d, %q, %q)", code, out, errOut)
		}

		// 签发两张并行工单 + 一张依赖 w-1 的 DRAFT 工单
		if code, _, errOut := run("handoff", "new", "w-1", "--write", "pkg1/**"); code != 0 {
			t.Fatalf("new w-1 失败: (%d, %q)", code, errOut)
		}
		if code, _, errOut := run("handoff", "new", "w-2", "--write", "pkg2/**"); code != 0 {
			t.Fatalf("new w-2 失败: (%d, %q)", code, errOut)
		}
		repo.Write(t, "handoffs/active/w-3-draft.md", "---\nid: w-3-draft\nstatus: DRAFT\nowner: unassigned\nbase_commit: "+repo.HEAD(t)+"\ndepends_on:\n  - w-1\nwritable_paths:\n  - pkg3/**\n---\n\n## 1. ORDER\n\n目标\n\n## 2. RECEIPT\n\n")
		repo.Commit(t, "issue tickets", "handoffs/active/w-1.md", "handoffs/active/w-2.md", "handoffs/active/w-3-draft.md")

		// next --json 列出 w-1 与 w-2 均可并行
		if code, out, errOut := run("handoff", "next", "--json"); code != 0 || errOut != "" || !strings.Contains(out, `"w-1"`) || !strings.Contains(out, `"w-2"`) {
			t.Fatalf("handoff next --json 失败: (%d, %q, %q)", code, out, errOut)
		}

		// 认领 w-1 到 worktree，并在 worktree 塞入未实现占位 + 脏改动 → doctor 返回 exit 1
		if code, _, errOut := run("handoff", "claim", "w-1", "--worktree", "--commit"); code != 0 {
			t.Fatalf("claim w-1 失败: (%d, %q)", code, errOut)
		}
		wt1 := filepath.Join(repo.Root, "dev_temp", "worktrees", "w-1")
		if err := os.MkdirAll(filepath.Join(wt1, "pkg1"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt1, "pkg1", "a.go"), []byte("package pkg1\nfunc f() { panic(\"TODO\") }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := run("handoff", "doctor", "--json"); code != 1 || errOut != "" || !strings.Contains(out, `"STUB_IN_DIFF"`) {
			t.Fatalf("含未实现占位时 doctor 应返回 exit 1: (%d, %q, %q)", code, out, errOut)
		}
		// status --json 展示关联 worktree 与实时 IN_PROGRESS
		if code, out, errOut := run("handoff", "status", "--json"); code != 0 || errOut != "" || !strings.Contains(out, `"worktree": "dev_temp/worktrees/w-1"`) || !strings.Contains(out, `"dirty": true`) {
			t.Fatalf("status --json 应反映 worktree 实时状态: (%d, %q, %q)", code, out, errOut)
		}

		// abort w-1 脏 worktree 未加 --force → 安全阻断 exit 1
		if code, _, errOut := run("handoff", "abort", "w-1"); code != 1 || !strings.Contains(errOut, "[BLOCKED]") {
			t.Fatalf("脏 worktree 未加 --force 应返回 exit 1: (%d, %q)", code, errOut)
		}
		// abort w-1 --delete-branch --force → exit 0 彻底回收
		if code, out, errOut := run("handoff", "abort", "w-1", "--delete-branch", "--force"); code != 0 || errOut != "" || !strings.Contains(out, "已退回工单") {
			t.Fatalf("abort --delete-branch --force 失败: (%d, %q, %q)", code, out, errOut)
		}
		// 回收后 doctor 恢复健康（exit 0）
		if code, _, errOut := run("handoff", "doctor"); code != 0 || errOut != "" {
			t.Fatalf("回收后 doctor 应返回 0: (%d, %q)", code, errOut)
		}

		// close w-1 --unlock-dependents 自动解锁 w-3-draft → OPEN
		if code, out, errOut := run("handoff", "close", "w-1", "--unlock-dependents"); code != 0 || errOut != "" || !strings.Contains(out, "DRAFT → OPEN") {
			t.Fatalf("close --unlock-dependents 失败: (%d, %q, %q)", code, out, errOut)
		}
		if tk3, err := frontmatter.LoadTicket(repo.Abs("handoffs/active/w-3-draft.md")); err != nil || tk3.Status != frontmatter.StatusOpen {
			t.Fatalf("w-3-draft 应被解锁为 OPEN: (%+v, %v)", tk3, err)
		}
	})

	t.Run("check 拦截 no-unfinished-stub 与 any 平台假交卷", func(t *testing.T) {
		repo := newRepo(t)
		repo.Write(t, "exdevai.toml", "[guards]\nrules = [\"no-unfinished-stub\"]\n")
		repo.Write(t, "src/wip.rs", "pub fn a() { todo!() }\n")
		repo.Commit(t, "seed stub", "exdevai.toml", "src/wip.rs")
		if code, out, _ := execCLI("", "--root", repo.Root, "check"); code != 1 || !strings.Contains(out, "[FAIL] no-unfinished-stub: src/wip.rs:1:") {
			t.Fatalf("no-unfinished-stub 违规应返回 1: (%d, %q)", code, out)
		}
		repo.Write(t, "src/wip.rs", "pub fn a() { todo!() } // exdevai:allow-stub\n")
		repo.Add(t, "src/wip.rs")
		if code, out, _ := execCLI("", "--root", repo.Root, "check"); code != 0 {
			t.Fatalf("行内 exdevai:allow-stub 豁免后 check 应通过: (%d, %q)", code, out)
		}

		// any 平台假交卷（PENDING + 未勾选任务）在 check 中被拦截（exit 1）
		repo.Write(t, "handoffs/active/f-1.md", "---\nid: f-1\nstatus: READY_FOR_REVIEW\nowner: ai\nbase_commit: "+repo.HEAD(t)+"\nplatforms_required:\n  - any\nwritable_paths:\n  - src/**\n---\n\n## 1. ORDER\n\n- [ ] 未完成任务\n\n## 2. RECEIPT\n\n| 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |\n|---|---|---|---|---|\n| any | `<os>/<arch>` | `<sha>` | `rc=0` | PENDING |\n")
		if code, out, _ := execCLI("", "--root", repo.Root, "check"); code != 1 || !strings.Contains(out, "ORDER 含 1 项未勾选验收项") || !strings.Contains(out, `平台 any 的结论为 "PENDING"`) {
			t.Fatalf("any 平台假交卷应被 check 拦截: (%d, %q)", code, out)
		}
	})
}
