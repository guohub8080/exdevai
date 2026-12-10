// Package gitutiltest 提供仅供单元测试使用的真实 Git 沙箱：在 t.TempDir() 内 `git init`
// 并隔离宿主机的全局配置与 GIT_* 环境，保证零污染主仓库、测试结束自动清理。
package gitutiltest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Repo 是一个临时 Git 仓库沙箱。
type Repo struct {
	Root string   // 仓库根（绝对路径，使用宿主机分隔符）
	Env  []string // 叠加到子进程环境的沙箱变量
}

// NewRepo 在 t.TempDir() 中创建一个已 `git init` 的空仓库；宿主机没有 git 时跳过测试。
func NewRepo(t testing.TB) *Repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("未找到 git，跳过真实 Git 沙箱测试")
	}
	// 伪全局配置单独放一个临时目录，避免落进仓库成为未跟踪文件
	home := t.TempDir()
	r := &Repo{Root: t.TempDir()}
	r.Env = []string{
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=exdevai-test",
		"GIT_AUTHOR_EMAIL=exdevai-test@example.invalid",
		"GIT_COMMITTER_NAME=exdevai-test",
		"GIT_COMMITTER_EMAIL=exdevai-test@example.invalid",
	}
	if out, code := r.Run(t, "init", "-q"); code != 0 {
		t.Fatalf("git init 失败 (rc=%d): %s", code, out)
	}
	return r
}

// Environ 返回运行沙箱内其他工具时应使用的环境（与 Run 相同的隔离规则）。
func (r *Repo) Environ() []string { return r.env() }

// env 构造沙箱环境：剔除继承的 GIT_*（防止在 Git Hook 内跑测试时 GIT_DIR 等指向主仓库），再叠加沙箱变量。
func (r *Repo) env() []string {
	out := make([]string, 0, len(os.Environ())+len(r.Env))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if strings.HasPrefix(key, "GIT_") && !strings.HasPrefix(key, "GIT_SSH") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, r.Env...)
}

// Run 在沙箱内执行 git，返回去除首尾换行的合并输出与真实退出码。
func (r *Repo) Run(t testing.TB, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Root
	cmd.Env = r.env()
	out, err := cmd.CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	if err == nil {
		return text, 0
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("无法执行 git %v: %v", args, err)
	}
	return text, ee.ExitCode()
}

// Git 在沙箱内执行 git，非零退出即判定测试失败；返回去除首尾换行的合并输出。
func (r *Repo) Git(t testing.TB, args ...string) string {
	t.Helper()
	out, code := r.Run(t, args...)
	if code != 0 {
		t.Fatalf("git %v 失败 (rc=%d): %s", args, code, out)
	}
	return out
}

// Write 以 UTF-8 写入相对路径的文件（自动创建父目录）。
func (r *Repo) Write(t testing.TB, rel, content string) {
	t.Helper()
	path := filepath.Join(r.Root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Read 读取相对路径文件的内容。
func (r *Repo) Read(t testing.TB, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", rel, err)
	}
	return string(data)
}

// Exists 报告相对路径是否存在。
func (r *Repo) Exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(r.Root, filepath.FromSlash(rel)))
	return err == nil
}

// Remove 删除相对路径指向的文件或目录。
func (r *Repo) Remove(t testing.TB, rel string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(r.Root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// Add 把路径加入暂存区。
func (r *Repo) Add(t testing.TB, paths ...string) {
	t.Helper()
	if len(paths) > 0 {
		r.Git(t, append([]string{"add", "--"}, paths...)...)
	}
}

// Commit 暂存 paths（可为空）并提交，返回新提交的短 SHA。
func (r *Repo) Commit(t testing.TB, msg string, paths ...string) string {
	t.Helper()
	r.Add(t, paths...)
	r.Git(t, "commit", "-q", "-m", msg)
	return r.HEAD(t)
}

// HEAD 返回当前 HEAD 的短 SHA；仓库尚无提交时返回 0000000。
func (r *Repo) HEAD(t testing.TB) string {
	t.Helper()
	out, code := r.Run(t, "rev-parse", "--short", "HEAD")
	if code != 0 {
		return "0000000"
	}
	return out
}

// Abs 返回相对路径对应的绝对路径。
func (r *Repo) Abs(rel string) string {
	return filepath.Join(r.Root, filepath.FromSlash(rel))
}

// Ticket 写入 handoffs/active/<id>.md 工单并返回其仓库根相对的 POSIX 路径。
// base_commit 取当前 HEAD（无提交时为 0000000）。
func (r *Repo) Ticket(t testing.TB, id, status string, writable ...string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("---\nid: " + id + "\nstatus: " + status + "\nowner: test\nbase_commit: " + r.HEAD(t) + "\n")
	b.WriteString("writable_paths:\n")
	for _, w := range writable {
		b.WriteString("  - " + w + "\n")
	}
	b.WriteString("---\n\n## 1. ORDER\n\n沙箱工单\n\n## 2. RECEIPT\n\n- **交付提交**：\n")
	rel := "handoffs/active/" + id + ".md"
	r.Write(t, rel, b.String())
	return rel
}
