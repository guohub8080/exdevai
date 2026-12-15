package verify

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

// captureProcess 在 fn 执行期间把进程级 stdout / stderr 换成管道，用以验证步骤子进程确实直接继承了它们。
func captureProcess(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	savedOut, savedErr := os.Stdout, os.Stderr
	var wg sync.WaitGroup
	var outBuf, errBuf bytes.Buffer
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&outBuf, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errBuf, errR) }()
	os.Stdout, os.Stderr = outW, errW
	func() {
		defer func() {
			os.Stdout, os.Stderr = savedOut, savedErr
			_ = outW.Close()
			_ = errW.Close()
		}()
		fn()
	}()
	wg.Wait()
	return outBuf.String(), errBuf.String()
}

func mustConfig(t *testing.T, src string) *config.Config {
	t.Helper()
	cfg, err := config.Parse([]byte(src))
	if err != nil {
		t.Fatalf("解析测试配置失败: %v", err)
	}
	return cfg
}

func TestUndefinedTargetListsAvailable(t *testing.T) {
	cfg := mustConfig(t, "[verify.go]\nsteps = [ { cmd = \"true\" } ]\n[verify.docs]\nsteps = []\n")
	var out, errBuf bytes.Buffer
	code, err := Run(t.TempDir(), cfg, "nope", &out, &errBuf)
	if err == nil || code != 2 {
		t.Fatalf("未定义 target 应返回 (2, err)，实际 (%d, %v)", code, err)
	}
	if !strings.Contains(out.String(), "[INFO] 可用 targets: go, docs\n") {
		t.Errorf("应列出可用 targets: %q", out.String())
	}
	var none bytes.Buffer
	if _, err := Run(t.TempDir(), &config.Config{}, "x", &none, &none); err == nil || !strings.Contains(none.String(), "可用 targets: （无）") {
		t.Errorf("无任何 target 时也应提示: %q, %v", none.String(), err)
	}
}

func TestEnvStampAndSteps(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写；Windows 上 verify 走 cmd /C，参数拆分见 TestSplitWindowsArgs")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	head := repo.Commit(t, "init", "a.txt")
	repo.Write(t, "sub/inner.txt", "x\n")
	cfg := mustConfig(t, `
[verify.all]
steps = [
  { cmd = "echo out-one; echo err-one 1>&2" },
  { cmd = "pwd", dir = "sub" },
  { cmd = "pwd", dir = "" },
]
`)
	var out, errBuf bytes.Buffer
	var procOut, procErr string
	var code int
	var err error
	procOut, procErr = captureProcess(t, func() { code, err = Run(repo.Root, cfg, "all", &out, &errBuf) })
	if err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v)", code, err)
	}
	re := regexp.MustCompile(`(?m)^\[env\] os=` + regexp.QuoteMeta(runtime.GOOS+"/"+runtime.GOARCH) + ` git=` + regexp.QuoteMeta(head) + `$`)
	if !re.MatchString(out.String()) {
		t.Errorf("首行应为环境印章，实际:\n%s", out.String())
	}
	if lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n"); len(lines) < 3 || !strings.HasPrefix(lines[0], "[env] os=") ||
		!strings.Contains(lines[1], "==> [1. echo out-one; echo err-one 1>&2]") {
		t.Errorf("印章应为首行且步骤行格式正确:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "==> [1] OK (") || !strings.Contains(out.String(), "==> [3] OK (") || errBuf.String() != "" {
		t.Errorf("成功步骤应有 OK 行且 stderr 为空: out=%q err=%q", out.String(), errBuf.String())
	}
	// 步骤子进程直接继承进程级 stdout / stderr，顺序执行
	if procOut != "out-one\n"+repo.Abs("sub")+"\n"+repo.Root+"\n" {
		t.Errorf("子进程 stdout 不符: %q", procOut)
	}
	if procErr != "err-one\n" {
		t.Errorf("子进程 stderr 不符: %q", procErr)
	}
}

func TestStepFailureStopsAndPropagatesCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写；Windows 上 verify 走 cmd /C，参数拆分见 TestSplitWindowsArgs")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	cfg := mustConfig(t, `
[verify.gate]
steps = [
  { cmd = "echo before" },
  { cmd = "echo failing 1>&2; exit 3" },
  { cmd = "echo never" },
]
`)
	var out, errBuf bytes.Buffer
	var code int
	var err error
	procOut, procErr := captureProcess(t, func() { code, err = Run(repo.Root, cfg, "gate", &out, &errBuf) })
	if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Fatalf("应原样返回步骤退出码 3，实际 %d", code)
	}
	if procOut != "before\n" || procErr != "failing\n" {
		t.Errorf("失败步骤前的输出应透传、之后的步骤不应执行: out=%q err=%q", procOut, procErr)
	}
	re := regexp.MustCompile(`(?m)^==> \[2\] rc=3 FAILED \([0-9]+(ms|s)\)$`)
	if !re.MatchString(errBuf.String()) {
		t.Errorf("stderr 应含真实退出码的 FAILED 行，实际: %q", errBuf.String())
	}
	if strings.Contains(out.String(), "never") || strings.Contains(out.String(), "[3.") {
		t.Errorf("失败后不应继续执行后续步骤:\n%s", out.String())
	}

	// 退出码 1 与 2 同样原样透传
	for _, n := range []string{"1", "2", "127", "255"} {
		cfg := mustConfig(t, "[verify.x]\nsteps = [ { cmd = \"exit "+n+"\" } ]\n")
		var o, e bytes.Buffer
		code, err := Run(repo.Root, cfg, "x", &o, &e)
		if err != nil || strconv.Itoa(code) != n {
			t.Errorf("exit %s 应透传为 %s，实际 (%d, %v)", n, n, code, err)
		}
	}
	// 命令不存在：shell 返回 127，同样如实透传
	cfg127 := mustConfig(t, "[verify.x]\nsteps = [ { cmd = \"definitely-not-a-command-xyz\" } ]\n")
	var o, e bytes.Buffer
	if code, _ := Run(repo.Root, cfg127, "x", &o, &e); code != 127 {
		t.Errorf("命令不存在应透传 127，实际 %d", code)
	}
}

func TestStepDirMissingIsUsageError(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	cfg := mustConfig(t, "[verify.x]\nsteps = [ { cmd = \"echo hi\", dir = \"nope\" } ]\n")
	var out, errBuf bytes.Buffer
	code, err := Run(repo.Root, cfg, "x", &out, &errBuf)
	if err == nil || code != 2 {
		t.Fatalf("工作目录不存在应为用法/环境错误 (2, err)，实际 (%d, %v)", code, err)
	}
	if strings.Contains(out.String(), "echo hi") && strings.Contains(out.String(), "OK") {
		t.Errorf("目录不存在时步骤不应执行: %q", out.String())
	}
	// 指向文件同样报错
	cfg = mustConfig(t, "[verify.x]\nsteps = [ { cmd = \"echo hi\", dir = \"a.txt\" } ]\n")
	if _, err := Run(repo.Root, cfg, "x", &out, &errBuf); err == nil {
		t.Error("dir 指向文件时应报错")
	}
}

func TestEmptyStepsAndStampWithoutHead(t *testing.T) {
	repo := gitutiltest.NewRepo(t) // 尚无提交
	cfg := mustConfig(t, "[verify.x]\nsteps = []\n")
	var out, errBuf bytes.Buffer
	code, err := Run(repo.Root, cfg, "x", &out, &errBuf)
	if err != nil || code != 0 {
		t.Fatalf("空 steps 应通过: (%d, %v)", code, err)
	}
	if !strings.HasPrefix(out.String(), "[env] os=") || !strings.Contains(out.String(), " git=none\n") {
		t.Errorf("空仓库印章应为 git=none: %q", out.String())
	}
	if _, err := Run(t.TempDir(), cfg, "x", &out, &errBuf); err == nil {
		t.Error("非 Git 目录应报环境错误")
	}
}

func TestFormatDuration(t *testing.T) {
	cases := map[time.Duration]string{
		350 * time.Millisecond:  "350ms",
		999 * time.Millisecond:  "999ms",
		1500 * time.Millisecond: "1s",
		3 * time.Second:         "3s",
		62 * time.Second:        "1m2s",
		0:                       "0s",
	}
	for d, want := range cases {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%v) = %q, 期望 %q", d, got, want)
		}
	}
}

func TestSplitWindowsArgs(t *testing.T) {
	got := splitWindowsArgs(`go test -count=1 "./cmd/exdevai"  `)
	want := []string{"go", "test", "-count=1", "./cmd/exdevai"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("splitWindowsArgs = %q, 期望 %q", got, want)
	}
	if got := splitWindowsArgs(`  `); len(got) != 0 {
		t.Errorf("空白输入应为空: %q", got)
	}
	if got := splitWindowsArgs(`echo "a b"`); strings.Join(got, "|") != "echo|a b" {
		t.Errorf("双引号参数 = %q", got)
	}
}

func TestStepDirRelativeToRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := stepDir(root, "d"); err != nil || got != filepath.Join(root, "d") {
		t.Errorf("相对 dir = (%q, %v)", got, err)
	}
	if got, _ := stepDir(root, ""); got != root {
		t.Errorf("空 dir 应为仓库根: %q", got)
	}
}

func TestStepOSFilter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写；Windows 跳过逻辑见下方 TestStepOSFilterAllSkipped")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	otherOS := "windows"
	if runtime.GOOS == "windows" {
		otherOS = "linux"
	}
	cfg := mustConfig(t, `
[verify.cross]
steps = [
  { cmd = "echo common" },
  { cmd = "exit 9", dir = "nonexistent-os-dir", os = "`+otherOS+`" },
  { cmd = "echo matched", os = ["`+runtime.GOOS+`", "`+otherOS+`"] },
]
`)
	var out, errBuf bytes.Buffer
	var code int
	var err error
	procOut, procErr := captureProcess(t, func() { code, err = Run(repo.Root, cfg, "cross", &out, &errBuf) })
	if err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v)\nout:\n%s\nerr:\n%s", code, err, out.String(), errBuf.String())
	}
	if procOut != "common\nmatched\n" || procErr != "" {
		t.Errorf("仅应执行命中的步骤: procOut=%q procErr=%q", procOut, procErr)
	}
	wantSkip := "==> [2. exit 9] SKIPPED (os=" + otherOS + ", current=" + runtime.GOOS + ")\n"
	if !strings.Contains(out.String(), wantSkip) {
		t.Errorf("输出应含跳过行 %q，实际:\n%s", wantSkip, out.String())
	}
	if !strings.Contains(out.String(), "==> [3. echo matched]\n") || !strings.Contains(out.String(), "==> [3] OK (") {
		t.Errorf("跳过步骤后，后续步骤编号应保持原序:\n%s", out.String())
	}
}

func TestStepOSFilterAllSkipped(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	cfg := mustConfig(t, `
[verify.mac]
steps = [
  { cmd = "never-run-1", dir = "nope", os = "macos" },
  { cmd = "never-run-2", os = ["darwin", "linux"] },
]
`)
	var out, errBuf bytes.Buffer
	code, err := runWithOS(repo.Root, cfg, "mac", "windows", &out, &errBuf)
	if err != nil || code != 0 {
		t.Fatalf("全部步骤被跳过时应返回 (0, nil)，实际 (%d, %v)", code, err)
	}
	for _, want := range []string{
		"[env] os=windows/",
		"==> [1. never-run-1] SKIPPED (os=darwin, current=windows)",
		"==> [2. never-run-2] SKIPPED (os=darwin,linux, current=windows)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("输出应含 %q:\n%s", want, out.String())
		}
	}
}

func TestMergeEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "CARGO_BUILD_JOBS=16", "KEEP=1"}
	got := mergeEnv(base, map[string]string{"CARGO_BUILD_JOBS": "4", "RUST_TEST_THREADS": "1"}, []string{"CARGO_BUILD_JOBS", "RUST_TEST_THREADS"})
	want := "PATH=/usr/bin|KEEP=1|CARGO_BUILD_JOBS=4|RUST_TEST_THREADS=1"
	if strings.Join(got, "|") != want {
		t.Errorf("mergeEnv = %q, 期望 %q", strings.Join(got, "|"), want)
	}
	if base[1] != "CARGO_BUILD_JOBS=16" {
		t.Error("mergeEnv 不应修改原切片")
	}
}

func TestPrependPathEnvAndResolveExecutable(t *testing.T) {
	sep := string(os.PathListSeparator)
	pathKey := "PATH"
	if runtime.GOOS == "windows" {
		pathKey = "Path"
	}
	base := []string{"KEEP=1", pathKey + "=/sys/bin"}
	got := prependPathEnv(base, []string{"/first/bin", "/second/bin"})
	want := "KEEP=1|" + pathKey + "=/first/bin" + sep + "/second/bin" + sep + "/sys/bin"
	if strings.Join(got, "|") != want {
		t.Errorf("prependPathEnv = %q, 期望 %q", strings.Join(got, "|"), want)
	}
	if base[1] != pathKey+"=/sys/bin" {
		t.Error("prependPathEnv 不应修改原切片")
	}
	// 无 PATH 时新增 PATH
	noPath := prependPathEnv([]string{"A=1"}, []string{"/only/bin"})
	if strings.Join(noPath, "|") != "A=1|PATH=/only/bin" {
		t.Errorf("无 PATH 时应追加 PATH: %v", noPath)
	}

	// resolvePrependPaths 支持相对与绝对路径
	root := t.TempDir()
	absDir := t.TempDir()
	resolved := resolvePrependPaths(root, []string{"tools/bin", absDir})
	if len(resolved) != 2 || resolved[0] != filepath.Join(root, "tools", "bin") || resolved[1] != filepath.Clean(absDir) {
		t.Errorf("resolvePrependPaths = %v", resolved)
	}

	// resolveExecutableInDirs 在前置目录中命中可执行脚本，并通过 guardSummary 验证不泄露原始路径
	binDir := filepath.Join(root, "tools", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	toolName := "exdevai-fake-tool"
	toolFile := filepath.Join(binDir, toolName)
	content := "#!/bin/sh\necho ok\n"
	if runtime.GOOS == "windows" {
		toolFile += ".cmd"
		content = "@echo ok\r\n"
	}
	if err := os.WriteFile(toolFile, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	found, ok := resolveExecutableInDirs(toolName, []string{binDir})
	matched := found == toolFile || (runtime.GOOS == "windows" && strings.EqualFold(found, toolFile))
	if !ok || !matched {
		t.Errorf("resolveExecutableInDirs = (%q, %v), 期望 (%q, true)", found, ok, toolFile)
	}
	summary := guardSummary(config.VerifyTarget{
		PrependPath:   []string{binDir},
		LocalOverride: true,
	})
	if summary != "prepend_path=1, local=dev_temp/exdevai.local.toml" {
		t.Errorf("guardSummary = %q", summary)
	}
	if strings.Contains(summary, binDir) {
		t.Errorf("guardSummary 不得泄露本机原始路径: %q", summary)
	}
}

func TestVerifyEnvAndLowPriority(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写；Windows 优先级与环境变量见 TestMergeEnv")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	t.Setenv("EXDEVAI_TEST_JOBS", "99")
	cfg := mustConfig(t, `
[verify.rust]
low_priority = true
env = { EXDEVAI_TEST_JOBS = "4", EXDEVAI_SECRET = "s3cr3t-value" }
steps = [
  { cmd = "echo $EXDEVAI_TEST_JOBS:$EXDEVAI_SECRET" },
]
`)
	var out, errBuf bytes.Buffer
	var code int
	var err error
	procOut, procErr := captureProcess(t, func() { code, err = Run(repo.Root, cfg, "rust", &out, &errBuf) })
	if err != nil || code != 0 {
		t.Fatalf("Run = (%d, %v)\nout:\n%s\nerr:\n%s", code, err, out.String(), errBuf.String())
	}
	if procOut != "4:s3cr3t-value\n" || procErr != "" {
		t.Errorf("子进程应收到覆盖后的 env: out=%q err=%q", procOut, procErr)
	}
	if !strings.Contains(out.String(), "[INFO] 资源保护: low_priority=true, env=[EXDEVAI_TEST_JOBS, EXDEVAI_SECRET]\n") {
		t.Errorf("输出应含资源保护摘要:\n%s", out.String())
	}
	if strings.Contains(out.String(), "s3cr3t-value") {
		t.Errorf("资源保护日志不得泄露 env 值:\n%s", out.String())
	}
}

func TestVerifyTimeoutKillsProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	cfg := mustConfig(t, `
[verify.slow]
timeout = "10s"
steps = [
  { cmd = "sleep 30", timeout = "150ms" },
  { cmd = "echo never" },
]
`)
	var out, errBuf bytes.Buffer
	start := time.Now()
	code, err := Run(repo.Root, cfg, "slow", &out, &errBuf)
	elapsed := time.Since(start)
	if err != nil || code != TimeoutExitCode {
		t.Fatalf("超时应返回 (%d, nil)，实际 (%d, %v)\nout:\n%s\nerr:\n%s", TimeoutExitCode, code, err, out.String(), errBuf.String())
	}
	if elapsed > 5*time.Second {
		t.Errorf("超时熔断耗时过长: %v", elapsed)
	}
	if !strings.Contains(errBuf.String(), "==> [1] rc=timeout FAILED (") || !strings.Contains(errBuf.String(), "limit=150ms") {
		t.Errorf("stderr 应含超时失败详情: %q", errBuf.String())
	}
	if strings.Contains(out.String(), "[2.") {
		t.Errorf("超时后不应继续执行后续步骤:\n%s", out.String())
	}
}

func TestVerifyLockSerializesConcurrentRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	locksDir := t.TempDir()
	t.Setenv(LocksDirEnv, locksDir)
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")

	var firstOut, firstErr bytes.Buffer
	unlock, lcode, err := acquireLock(context.Background(), 0, "gpu", "holder", repo.Root, &firstOut, &firstErr)
	if err != nil || lcode != 0 {
		t.Fatalf("首次加锁失败: (%d, %v)", lcode, err)
	}
	cfg := mustConfig(t, `
[verify.gpu]
lock = "gpu"
steps = [
  { cmd = "echo got-lock" },
]
`)
	done := make(chan struct{})
	var out, errBuf bytes.Buffer
	var code int
	var runErr error
	go func() {
		defer close(done)
		code, runErr = Run(repo.Root, cfg, "gpu", &out, &errBuf)
	}()

	// 给等待方一点时间撞到锁并进入阻塞排队，然后释放先持有的锁
	time.Sleep(120 * time.Millisecond)
	select {
	case <-done:
		unlock()
		t.Fatal("锁尚未释放时，第二个 verify 不应提前完成")
	default:
	}
	unlock()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("释放锁后等待方未能及时恢复执行")
	}
	if runErr != nil || code != 0 {
		t.Fatalf("排队后的 Run 应成功: (%d, %v)\nout:\n%s\nerr:\n%s", code, runErr, out.String(), errBuf.String())
	}
	for _, want := range []string{"[INFO] 等待资源锁 gpu（已被 pid=", "[INFO] 已获取资源锁 gpu"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("输出应含 %q:\n%s", want, out.String())
		}
	}
}

func TestVerifyLockTimeoutAndCancel(t *testing.T) {
	locksDir := t.TempDir()
	t.Setenv(LocksDirEnv, locksDir)
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")

	var holdOut, holdErr bytes.Buffer
	unlock, lcode, err := acquireLock(context.Background(), 0, "busy", "holder", repo.Root, &holdOut, &holdErr)
	if err != nil || lcode != 0 {
		t.Fatalf("首次加锁失败: (%d, %v)", lcode, err)
	}
	defer unlock()

	// 1) 等锁超时返回 124 并附带持锁者信息
	cfg := mustConfig(t, `
[verify.busy]
lock = "busy"
lock_timeout = "120ms"
steps = [ { cmd = "echo never" } ]
`)
	var out, errBuf bytes.Buffer
	code, err := Run(repo.Root, cfg, "busy", &out, &errBuf)
	if err != nil || code != TimeoutExitCode {
		t.Fatalf("等锁超时应返回 (%d, nil)，实际 (%d, %v)\nout:\n%s\nerr:\n%s", TimeoutExitCode, code, err, out.String(), errBuf.String())
	}
	for _, want := range []string{"[FAIL] 等待资源锁 busy 超时（limit=120ms", "当前持有者: pid="} {
		if !strings.Contains(errBuf.String(), want) {
			t.Errorf("stderr 应含 %q，实际:\n%s", want, errBuf.String())
		}
	}
	if !strings.Contains(out.String(), "lock_timeout=120ms") {
		t.Errorf("资源保护摘要应含 lock_timeout:\n%s", out.String())
	}

	// 2) 等锁期间被信号（ctx 取消）打断立即退出返回 1
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	var cOut, cErr bytes.Buffer
	code, err = runWithContext(ctx, repo.Root, cfg, "busy", runtime.GOOS, nil, &cOut, &cErr)
	if err != nil || code != 1 {
		t.Fatalf("等锁被中断应返回 (1, nil)，实际 (%d, %v)\nerr:\n%s", code, err, cErr.String())
	}
	if !strings.Contains(cErr.String(), "[FAIL] 等待资源锁 busy 被信号中断") {
		t.Errorf("stderr 应标明等锁被信号中断:\n%s", cErr.String())
	}
}

func TestVerifyRunExecReusesTargetGuards(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 POSIX sh 命令验证参数与 env 注入")
	}
	locksDir := t.TempDir()
	t.Setenv(LocksDirEnv, locksDir)
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "sub/marker.txt", "ok\n")
	repo.Commit(t, "init", "sub/marker.txt")

	cfg := mustConfig(t, `
[verify.rust]
lock = "rust-exec"
lock_timeout = "2s"
low_priority = true
timeout = "5s"
env = { EXDEVAI_EXEC_JOBS = "3" }
steps = [
  { cmd = "exit 99" },
]
`)
	var out, errBuf bytes.Buffer
	var code int
	var err error
	procOut, procErr := captureProcess(t, func() {
		code, err = RunExec(repo.Root, cfg, "rust", "sub",
			[]string{"sh", "-c", `printf '%s|%s|%s|%s\n' "$EXDEVAI_EXEC_JOBS" "$1" "$2" "$(pwd)"`, "--", "--nocapture", "a b"},
			&out, &errBuf)
	})
	if err != nil || code != 0 {
		t.Fatalf("RunExec = (%d, %v)\nout:\n%s\nerr:\n%s", code, err, out.String(), errBuf.String())
	}
	wantSub := repo.Abs("sub")
	if resolved, rerr := filepath.EvalSymlinks(wantSub); rerr == nil {
		wantSub = resolved
	}
	if procErr != "" || procOut != "3|--nocapture|a b|"+wantSub+"\n" {
		t.Errorf("RunExec 输出不符: procOut=%q procErr=%q wantSub=%q", procOut, procErr, wantSub)
	}
	for _, want := range []string{
		"[INFO] 资源保护: lock=rust-exec, lock_timeout=2s, low_priority=true, timeout=5s, env=[EXDEVAI_EXEC_JOBS]",
		"[INFO] 已获取资源锁 rust-exec",
		"==> [1] OK (",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("RunExec 输出应含 %q:\n%s", want, out.String())
		}
	}
}
