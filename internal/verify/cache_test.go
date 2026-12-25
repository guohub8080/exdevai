package verify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
	"github.com/guohub8080/exdevai/internal/governance"
)

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func writeActiveTicket(t *testing.T, repoRoot, id, status, baseCommit string) {
	t.Helper()
	dir := filepath.Join(repoRoot, "handoffs", "active")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("---\nid: %s\nstatus: %s\nowner: worker\nbase_commit: %s\nwritable_paths:\n  - src/**\n---\n\n## 1. ORDER\n\n## 2. RECEIPT\n", id, status, baseCommit)
	if err := os.WriteFile(filepath.Join(dir, id+".md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyCacheHitMissAndFileMutations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "src/a.go", "package src\nfunc A() int { return 1 }\n")
	repo.Write(t, "src/del.go", "package src\nfunc Del() {}\n")
	repo.Write(t, "docs/note.md", "# note\n")
	repo.Commit(t, "init", ".gitignore", "src/a.go", "src/del.go", "docs/note.md")

	counter := filepath.Join(t.TempDir(), "runs.log")
	cfg := mustConfig(t, fmt.Sprintf(`
[verify.go]
steps = [
  { cmd = "echo ran >> '%s'", inputs = ["src/**/*.go"] },
]
`, counter))

	runOnce := func() string {
		var out, errBuf bytes.Buffer
		code, err := Run(repo.Root, cfg, "go", &out, &errBuf)
		if err != nil || code != 0 {
			t.Fatalf("Run = (%d, %v)\nout:\n%s\nerr:\n%s", code, err, out.String(), errBuf.String())
		}
		return out.String()
	}

	// 1) 首次运行未命中，执行一次并落盘缓存到 <git-common-dir>/exdevai/verify-cache.json
	out1 := runOnce()
	if strings.Contains(out1, "CACHED") || !strings.Contains(out1, "==> [1] OK (") {
		t.Fatalf("首次运行应执行命令:\n%s", out1)
	}
	if n := countLines(t, counter); n != 1 {
		t.Fatalf("首次运行后计数 = %d, 期望 1", n)
	}
	commonDir, err := gitutil.GitCommonDir(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	cacheFile := filepath.Join(commonDir, "exdevai", verifyCacheFileName)
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("应生成共享缓存文件 %s: %v", cacheFile, err)
	}

	// 2) 未改动二次运行直接命中 CACHED，0 次子进程执行
	out2 := runOnce()
	if !strings.Contains(out2, "] CACHED (") {
		t.Fatalf("未改动二次运行应命中 CACHED:\n%s", out2)
	}
	if n := countLines(t, counter); n != 1 {
		t.Fatalf("命中缓存不应执行子进程，计数 = %d, 期望 1", n)
	}

	// 3) 改动未匹配 inputs 的文件（docs/note.md）仍命中 CACHED
	repo.Write(t, "docs/note.md", "# note updated\n")
	out3 := runOnce()
	if !strings.Contains(out3, "] CACHED (") || countLines(t, counter) != 1 {
		t.Fatalf("改动未匹配文件应仍命中 CACHED: count=%d\n%s", countLines(t, counter), out3)
	}

	// 4) 改动匹配文件（src/a.go）失配重跑
	repo.Write(t, "src/a.go", "package src\nfunc A() int { return 2 }\n")
	out4 := runOnce()
	if strings.Contains(out4, "CACHED") || countLines(t, counter) != 2 {
		t.Fatalf("改动匹配文件应失配重跑: count=%d\n%s", countLines(t, counter), out4)
	}

	// 5) 新增未跟踪的匹配文件（src/new.go）失配重跑
	repo.Write(t, "src/new.go", "package src\nfunc New() {}\n")
	out5 := runOnce()
	if strings.Contains(out5, "CACHED") || countLines(t, counter) != 3 {
		t.Fatalf("新增未跟踪匹配文件应失配重跑: count=%d\n%s", countLines(t, counter), out5)
	}

	// 6) 删除已跟踪的匹配文件（src/del.go）失配重跑
	if err := os.Remove(filepath.Join(repo.Root, "src", "del.go")); err != nil {
		t.Fatal(err)
	}
	out6 := runOnce()
	if strings.Contains(out6, "CACHED") || countLines(t, counter) != 4 {
		t.Fatalf("删除已跟踪匹配文件应失配重跑: count=%d\n%s", countLines(t, counter), out6)
	}

	// 7) 破坏缓存 JSON：静默降级为未命中、重跑并在通过后自愈
	if err := os.WriteFile(cacheFile, []byte("{corrupted json"), 0o644); err != nil {
		t.Fatal(err)
	}
	out7 := runOnce()
	if strings.Contains(out7, "CACHED") || countLines(t, counter) != 5 {
		t.Fatalf("缓存损坏应静默降级重跑: count=%d\n%s", countLines(t, counter), out7)
	}
	out8 := runOnce()
	if !strings.Contains(out8, "] CACHED (") || countLines(t, counter) != 5 {
		t.Fatalf("重跑后应自愈并重新命中 CACHED: count=%d\n%s", countLines(t, counter), out8)
	}
}

func TestVerifyCacheSharedAcrossRealGitWorktrees(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "pkg/lib.go", "package pkg\nfunc Val() int { return 42 }\n")
	repo.Commit(t, "init", ".gitignore", "pkg/lib.go")

	counter := filepath.Join(t.TempDir(), "wt-runs.log")
	cfg := mustConfig(t, fmt.Sprintf(`
[verify.go]
steps = [
  { cmd = "echo ran >> '%s'", inputs = ["pkg/**/*.go"] },
]
`, counter))

	// 主工作树跑绿
	var out1, err1 bytes.Buffer
	code, err := Run(repo.Root, cfg, "go", &out1, &err1)
	if err != nil || code != 0 || countLines(t, counter) != 1 {
		t.Fatalf("主工作树首次运行失败: (%d, %v) count=%d\n%s", code, err, countLines(t, counter), out1.String())
	}

	// 拉出新的真实 git worktree：同一源码快照首跑必须直接命中 CACHED（0 次子进程执行）
	wt := filepath.Join(t.TempDir(), "wt-worker")
	repo.Git(t, "worktree", "add", "-q", "-b", "work/cache-test", wt)

	var out2, err2 bytes.Buffer
	code, err = Run(wt, cfg, "go", &out2, &err2)
	if err != nil || code != 0 {
		t.Fatalf("新 worktree 首跑失败: (%d, %v)\nout:\n%s\nerr:\n%s", code, err, out2.String(), err2.String())
	}
	if !strings.Contains(out2.String(), "] CACHED (") {
		t.Fatalf("新 worktree 首跑应命中跨 worktree 共享缓存:\n%s", out2.String())
	}
	if n := countLines(t, counter); n != 1 {
		t.Fatalf("新 worktree 首跑不应启动子进程，计数 = %d, 期望 1", n)
	}

	// 在 worktree 中修改匹配文件：失配重跑并写入缓存，再切回另一个新快照验证互不污染
	if err := os.WriteFile(filepath.Join(wt, "pkg", "lib.go"), []byte("package pkg\nfunc Val() int { return 99 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out3, err3 bytes.Buffer
	code, err = Run(wt, cfg, "go", &out3, &err3)
	if err != nil || code != 0 || strings.Contains(out3.String(), "CACHED") || countLines(t, counter) != 2 {
		t.Fatalf("worktree 修改后应失配重跑: (%d, %v) count=%d\n%s", code, err, countLines(t, counter), out3.String())
	}
	// 主工作树未改文件：仍命中主干原来的快照缓存
	var out4, err4 bytes.Buffer
	code, err = Run(repo.Root, cfg, "go", &out4, &err4)
	if err != nil || code != 0 || !strings.Contains(out4.String(), "] CACHED (") || countLines(t, counter) != 2 {
		t.Fatalf("主工作树仍应命中原快照缓存: (%d, %v) count=%d\n%s", code, err, countLines(t, counter), out4.String())
	}
}

func TestVerifyAsymmetricSoundnessAndChangedCmd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "src/app.ts", "export const v = 1\n")
	baseSHA := repo.Commit(t, "init", ".gitignore", "src/app.ts")

	logFile := filepath.Join(t.TempDir(), "exec.log")
	cfg := mustConfig(t, fmt.Sprintf(`
[verify.ts]
steps = [
  { cmd = "printf 'FULL:%%s\\n' \"$EXDEVAI_BASE_COMMIT\" >> '%s'", changed_cmd = "printf 'INC:{{base_commit}}:%%s\\n' \"$EXDEVAI_BASE_COMMIT\" >> '%s'", inputs = ["src/**/*.ts"] },
]
`, logFile, logFile))

	readLog := func() []string {
		data, err := os.ReadFile(logFile)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			t.Fatal(err)
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return nil
		}
		return strings.Split(trimmed, "\n")
	}

	// 1) 在活跃工单下跑增量 changed_cmd：替换 {{base_commit}} 并注入 $EXDEVAI_BASE_COMMIT
	writeActiveTicket(t, repo.Root, "t-inc", "IN_PROGRESS", baseSHA)
	var out1, err1 bytes.Buffer
	code, err := Run(repo.Root, cfg, "ts", &out1, &err1)
	if err != nil || code != 0 {
		t.Fatalf("活跃工单首跑失败: (%d, %v)\n%s\n%s", code, err, out1.String(), err1.String())
	}
	if !strings.Contains(out1.String(), "INC:"+baseSHA+":") {
		t.Errorf("步骤打印应包含替换后的 base_commit:\n%s", out1.String())
	}
	if got := readLog(); len(got) != 1 || got[0] != "INC:"+baseSHA+":"+baseSHA {
		t.Fatalf("changed_cmd 执行日志不符: %v", got)
	}

	// 2) 同工单二次运行命中 incKey -> CACHED
	var out2, err2 bytes.Buffer
	code, err = Run(repo.Root, cfg, "ts", &out2, &err2)
	if err != nil || code != 0 || !strings.Contains(out2.String(), "] CACHED (") || len(readLog()) != 1 {
		t.Fatalf("同工单二次运行应命中 incKey: (%d, %v) log=%v\n%s", code, err, readLog(), out2.String())
	}

	// 3) 非对称核心验证：移除工单回到主干（切回 cmd），绝不能误命中 incKey，必须真跑一次 FULL cmd！
	if err := os.Remove(filepath.Join(repo.Root, "handoffs", "active", "t-inc.md")); err != nil {
		t.Fatal(err)
	}
	var out3, err3 bytes.Buffer
	code, err = Run(repo.Root, cfg, "ts", &out3, &err3)
	if err != nil || code != 0 {
		t.Fatalf("主干切回 cmd 运行失败: (%d, %v)\n%s\n%s", code, err, out3.String(), err3.String())
	}
	if strings.Contains(out3.String(), "CACHED") {
		t.Fatalf("增量 incKey 绝不可冒充主干全量 fullKey 命中 CACHED:\n%s", out3.String())
	}
	if got := readLog(); len(got) != 2 || got[1] != "FULL:" {
		t.Fatalf("主干应真实执行 cmd（且无 EXDEVAI_BASE_COMMIT）: %v", got)
	}

	// 4) 反向非对称验证：主干 fullKey 已跑绿后，新工单（哪怕不同 base_commit）下的 changed_cmd 直接 0ms 命中 fullKey！
	writeActiveTicket(t, repo.Root, "t-new", "IN_PROGRESS", baseSHA)
	if _, err := governance.BindTicket(repo.Root, "t-new"); err != nil {
		t.Fatal(err)
	}
	var out4, err4 bytes.Buffer
	code, err = Run(repo.Root, cfg, "ts", &out4, &err4)
	if err != nil || code != 0 || !strings.Contains(out4.String(), "] CACHED (") || len(readLog()) != 2 {
		t.Fatalf("主干全量已绿时，新工单 changed_cmd 应直接命中 fullKey CACHED: (%d, %v) log=%v\n%s", code, err, readLog(), out4.String())
	}
}

func TestVerifyFullFlagEnvRefreshAndFailureDoesNotCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "main.go", "package main\nfunc main() {}\n")
	baseSHA := repo.Commit(t, "init", ".gitignore", "main.go")
	writeActiveTicket(t, repo.Root, "t-full", "IN_PROGRESS", baseSHA)

	cacheDir := filepath.Join(t.TempDir(), "custom-cache")
	t.Setenv(VerifyCacheDirEnv, cacheDir)

	logFile := filepath.Join(t.TempDir(), "full.log")
	cfg := mustConfig(t, fmt.Sprintf(`
[verify.go]
steps = [
  { cmd = "printf 'CMD:%%s\\n' \"$EXDEVAI_VERIFY_FULL\" >> '%s'", changed_cmd = "printf 'CHANGED\\n' >> '%s'", full_cmd = "printf 'FULL_CMD:%%s\\n' \"$EXDEVAI_VERIFY_FULL\" >> '%s'", inputs = ["**/*.go"] },
]
`, logFile, logFile, logFile))

	readLog := func() []string {
		data, err := os.ReadFile(logFile)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}

	// 1) --full：跳过缓存、忽略 changed_cmd、优先执行 full_cmd、注入 EXDEVAI_VERIFY_FULL=1，且通过后写入 fullKey
	var out1, err1 bytes.Buffer
	code, err := RunWithOptions(repo.Root, cfg, "go", Options{Full: true}, &out1, &err1)
	if err != nil || code != 0 {
		t.Fatalf("--full 运行失败: (%d, %v)\n%s\n%s", code, err, out1.String(), err1.String())
	}
	if strings.Contains(out1.String(), "CACHED") {
		t.Fatalf("--full 不应命中缓存:\n%s", out1.String())
	}
	if got := readLog(); len(got) != 1 || got[0] != "FULL_CMD:1" {
		t.Fatalf("--full 应执行 full_cmd 并注入 EXDEVAI_VERIFY_FULL=1: %v", got)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, verifyCacheFileName)); err != nil {
		t.Fatalf("EXDEVAI_VERIFY_CACHE_DIR 应落盘缓存文件: %v", err)
	}

	// 2) --full 刷新 fullKey 后，普通运行（即使有活跃工单切到 changed_cmd）直接命中 CACHED
	var out2, err2 bytes.Buffer
	code, err = RunWithOptions(repo.Root, cfg, "go", Options{}, &out2, &err2)
	if err != nil || code != 0 || !strings.Contains(out2.String(), "] CACHED (") || len(readLog()) != 1 {
		t.Fatalf("--full 通过后普通运行应直接命中 CACHED: (%d, %v) log=%v\n%s", code, err, readLog(), out2.String())
	}

	// 3) 环境变量 EXDEVAI_VERIFY_FULL=1 等价于 --full：强制跳过缓存重跑 full_cmd
	t.Setenv("EXDEVAI_VERIFY_FULL", "1")
	var out3, err3 bytes.Buffer
	code, err = Run(repo.Root, cfg, "go", &out3, &err3)
	if err != nil || code != 0 || strings.Contains(out3.String(), "CACHED") {
		t.Fatalf("EXDEVAI_VERIFY_FULL=1 应强制全量重跑: (%d, %v)\n%s", code, err, out3.String())
	}
	if got := readLog(); len(got) != 2 || got[1] != "FULL_CMD:1" {
		t.Fatalf("EXDEVAI_VERIFY_FULL=1 执行日志不符: %v", got)
	}
	t.Setenv("EXDEVAI_VERIFY_FULL", "")

	// 4) 失败步骤绝不写入缓存（再次运行必须继续失败、绝不命中 CACHED）
	failCfg := mustConfig(t, `
[verify.fail]
steps = [
  { cmd = "exit 7", inputs = ["**/*.go"] },
]
`)
	for i := 1; i <= 2; i++ {
		var o, e bytes.Buffer
		code, err := Run(repo.Root, failCfg, "fail", &o, &e)
		if err != nil || code != 7 || strings.Contains(o.String(), "CACHED") {
			t.Fatalf("第 %d 次失败步骤不应写入或命中缓存: (%d, %v)\n%s\n%s", i, code, err, o.String(), e.String())
		}
	}
}

func TestVerifyCachePruneAndSymlinkDigest(t *testing.T) {
	// 1) 超过 512 条自动按 UpdatedAt 裁剪保留最新的 512 条
	dir := t.TempDir()
	cache := &verifyCache{
		dir:      dir,
		filePath: filepath.Join(dir, verifyCacheFileName),
		lockPath: filepath.Join(dir, verifyCacheLockName),
	}
	seed := verifyCacheFile{Version: 1, Entries: make(map[string]verifyCacheEntry, 520)}
	for i := 0; i < 520; i++ {
		seed.Entries[fmt.Sprintf("k-%03d", i)] = verifyCacheEntry{UpdatedAt: int64(i + 1)}
	}
	raw, err := json.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache.filePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cache.put("go", "go test ./...", "k-new")
	cf := cache.loadUnlocked()
	if len(cf.Entries) != verifyCacheMaxEntries {
		t.Fatalf("裁剪后条数 = %d, 期望 %d", len(cf.Entries), verifyCacheMaxEntries)
	}
	if _, ok := cf.Entries["k-new"]; !ok {
		t.Error("新写入条目应保留")
	}
	if _, ok := cf.Entries["k-000"]; ok {
		t.Error("最旧条目 k-000 应被裁剪")
	}

	// 2) 符号链接目标变更必须改变 inputsDigest（跨平台非 Windows 验证）
	if runtime.GOOS != "windows" {
		repo := gitutiltest.NewRepo(t)
		repo.Write(t, "a.txt", "a\n")
		repo.Write(t, "b.txt", "b\n")
		link := filepath.Join(repo.Root, "cur.link")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Fatal(err)
		}
		repo.Commit(t, "init", "a.txt", "b.txt", "cur.link")
		cands, err := gitutil.CandidateInputFiles(repo.Root)
		if err != nil {
			t.Fatal(err)
		}
		d1, err := computeInputsDigest(repo.Root, runtime.GOOS, "", []string{"cur.link"}, config.VerifyTarget{}, cands)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("b.txt", link); err != nil {
			t.Fatal(err)
		}
		d2, err := computeInputsDigest(repo.Root, runtime.GOOS, "", []string{"cur.link"}, config.VerifyTarget{}, cands)
		if err != nil {
			t.Fatal(err)
		}
		if d1 == d2 {
			t.Errorf("符号链接目标变更后 inputsDigest 必须变化: %s", d1)
		}
	}
}

func TestVerifyBaseCommitPriority(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "1\n")
	sha1 := repo.Commit(t, "c1", "a.txt")
	repo.Write(t, "a.txt", "2\n")
	sha2 := repo.Commit(t, "c2", "a.txt")
	repo.Write(t, "a.txt", "3\n")
	sha3 := repo.Commit(t, "c3", "a.txt")
	writeActiveTicket(t, repo.Root, "t-pri", "IN_PROGRESS", sha1)

	// 1) 无环境变量时取活跃工单 sha1
	t.Setenv("EXDEVAI_BASE_COMMIT", "")
	if got := resolveBaseCommit(repo.Root, nil, ""); got != sha1 {
		t.Fatalf("活跃工单优先级应返回 %q，实际 %q", sha1, got)
	}
	// 2) 宿主 EXDEVAI_BASE_COMMIT 优先于活跃工单
	t.Setenv("EXDEVAI_BASE_COMMIT", sha2)
	if got := resolveBaseCommit(repo.Root, nil, ""); got != sha2 {
		t.Fatalf("宿主 EXDEVAI_BASE_COMMIT 应返回 %q，实际 %q", sha2, got)
	}
	// 3) target.Env["EXDEVAI_BASE_COMMIT"] 最高优先级
	if got := resolveBaseCommit(repo.Root, map[string]string{"EXDEVAI_BASE_COMMIT": sha3}, ""); got != sha3 {
		t.Fatalf("target.Env EXDEVAI_BASE_COMMIT 应返回 %q，实际 %q", sha3, got)
	}
	// 4) 非法 SHA 降级回落
	if got := resolveBaseCommit(repo.Root, map[string]string{"EXDEVAI_BASE_COMMIT": "deadbeef"}, ""); got != sha2 {
		t.Fatalf("target.Env 无效 SHA 应回落至宿主有效 SHA %q，实际 %q", sha2, got)
	}
}
