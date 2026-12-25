// Package gitutil 用纯 os/exec 封装 git 调用：统一走 `git -C <root>`，
// 解析 `-z` / `--no-renames` / `-uall` 输出（含重命名双路径），并统一返回 POSIX `/` 路径。
// 子进程退出码一律如实返回，绝不吞码。
package gitutil

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/guohub8080/exdevai/internal/glob"
)

// Runner 绑定一个仓库根。
type Runner struct{ Root string }

// New 创建绑定仓库根的 Runner。
func New(root string) *Runner { return &Runner{Root: root} }

// Error 是 git 非零退出；Code 为真实退出码。
type Error struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *Error) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("git %s 失败（退出码 %d）", strings.Join(e.Args, " "), e.Code)
	}
	return fmt.Sprintf("git %s 失败（退出码 %d）: %s", strings.Join(e.Args, " "), e.Code, e.Stderr)
}

// ExitCode 返回 git 的真实退出码。
func (e *Error) ExitCode() int { return e.Code }

// run 执行 git，返回真实退出码；仅在 git 无法启动或被信号终止时返回 error。
func (r *Runner) run(args []string, stdout, stderr *bytes.Buffer) (int, error) {
	cmd := exec.Command("git", append([]string{"-C", r.Root}, args...)...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// 只读型 git 命令不抢可选锁，避免在 Git Hook 内与正在提交的进程争抢 index.lock
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if code := ee.ExitCode(); code >= 0 {
			return code, nil
		}
		return -1, fmt.Errorf("git %s 被信号终止: %w", strings.Join(args, " "), err)
	}
	return -1, fmt.Errorf("无法执行 git %s: %w", strings.Join(args, " "), err)
}

// Output 执行 git 并返回 stdout；非零退出时返回携带退出码与 stderr 的 *Error。
func (r *Runner) Output(args ...string) ([]byte, error) {
	var out, errOut bytes.Buffer
	code, err := r.run(args, &out, &errOut)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return out.Bytes(), &Error{Args: args, Code: code, Stderr: strings.TrimSpace(errOut.String())}
	}
	return out.Bytes(), nil
}

// Exit 执行 git 并返回 stdout 与真实退出码；仅在 git 无法启动时返回 error。
func (r *Runner) Exit(args ...string) ([]byte, int, error) {
	var out, errOut bytes.Buffer
	code, err := r.run(args, &out, &errOut)
	if err != nil {
		return nil, -1, err
	}
	return out.Bytes(), code, nil
}

// FindRoot 从 start 逐级向上查找最近含 .git（目录或文件，兼容 git worktree）的目录。
// 未找到时返回 ("", false, nil)。
func FindRoot(start string) (string, bool, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", false, err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, nil
		}
		dir = parent
	}
}

var shaRe = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

// IsValidSHA 报告文本是否是十六进制的 commit SHA（短或全长）。
// 传给 git 的引用一律先过此校验，防止 frontmatter 或命令行里的任意文本被当作 git 选项注入。
func IsValidSHA(s string) bool { return shaRe.MatchString(s) }

// ShortSHA 返回 HEAD 的短 SHA。
func ShortSHA(root string) (string, error) {
	out, err := New(root).Output("rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// IsRepo 报告 root 是否是一个 Git 仓库（含 worktree）。
func IsRepo(root string) (bool, error) {
	_, code, err := New(root).Exit("rev-parse", "--git-dir")
	if err != nil {
		return false, err
	}
	return code == 0, nil
}

// GitDir 返回仓库（或当前 worktree）私有 git 目录的绝对路径：
// 主仓下为 <root>/.git，worktree 下为 <main>/.git/worktrees/<name>。
func GitDir(root string) (string, error) {
	out, err := New(root).Output("rev-parse", "--git-dir")
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", errors.New("git rev-parse --git-dir 返回空路径")
	}
	p := filepath.FromSlash(dir)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return filepath.Clean(p), nil
}

// GitCommonDir 返回仓库公共 git 目录的绝对路径：
// 主工作树与任意关联 git worktree 均指向同一个公共 .git 目录，用于跨 worktree 共享状态（如 verify 指纹缓存）。
func GitCommonDir(root string) (string, error) {
	out, err := New(root).Output("rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", errors.New("git rev-parse --git-common-dir 返回空路径")
	}
	p := filepath.FromSlash(dir)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return filepath.Clean(p), nil
}

// WorktreeAdd 基于当前 HEAD 创建新分支 branch 并检出到目录 dir。
func WorktreeAdd(root, dir, branch string) error {
	_, err := New(root).Output("worktree", "add", "-b", branch, dir, "HEAD")
	return err
}

// WorktreeInfo 描述 `git worktree list --porcelain` 中的一个工作树条目。
type WorktreeInfo struct {
	Path     string // 工作树绝对路径（filepath.Clean 后）
	HEAD     string // HEAD 完整 SHA（无提交仓库为空）
	Branch   string // 本地分支短名（去 refs/heads/ 前缀；detached 时为空）
	Bare     bool
	Detached bool
	Locked   bool
	Prunable bool
	Main     bool // 列表中首条为主工作树
}

// WorktreeList 列出仓库及全部关联 worktree 的状态。
func WorktreeList(root string) ([]WorktreeInfo, error) {
	out, err := New(root).Output("worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return ParseWorktreePorcelain(out), nil
}

// ParseWorktreePorcelain 解析 `git worktree list --porcelain` 输出。
func ParseWorktreePorcelain(out []byte) []WorktreeInfo {
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	var list []WorktreeInfo
	var cur *WorktreeInfo
	flush := func() {
		if cur != nil && cur.Path != "" {
			if len(list) == 0 {
				cur.Main = true
			}
			list = append(list, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			p := strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
			cur = &WorktreeInfo{Path: filepath.Clean(filepath.FromSlash(p))}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			h := strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
			if !strings.HasPrefix(h, "0000000000") {
				cur.HEAD = h
			}
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "detached":
			cur.Detached = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.Locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	return list
}

// WorktreeRemove 移除指定关联 worktree；force=true 时强制删除含未提交改动的工作树。
func WorktreeRemove(root, dir string, force bool) error {
	clean := filepath.Clean(dir)
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, clean)
	_, err := New(root).Output(args...)
	return err
}

// WorktreePrune 清理目录已丢失的残缺 worktree 元数据。
func WorktreePrune(root string) error {
	_, err := New(root).Output("worktree", "prune")
	return err
}

// LocalBranches 列出匹配前缀（如 "work/"，为空列全部）的本地分支短名（按字典序排序）。
func LocalBranches(root, prefix string) ([]string, error) {
	refPattern := "refs/heads"
	if p := strings.Trim(strings.TrimSpace(prefix), "/"); p != "" {
		refPattern = "refs/heads/" + p
	}
	out, err := New(root).Output("for-each-ref", "--format=%(refname:short)", refPattern)
	if err != nil {
		return nil, err
	}
	var branches []string
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		if b := strings.TrimSpace(line); b != "" {
			branches = append(branches, b)
		}
	}
	sort.Strings(branches)
	return branches, nil
}

// CurrentBranch 返回当前检出的本地分支短名；detached HEAD 或无提交时返回 ""。
func CurrentBranch(root string) (string, error) {
	out, code, err := New(root).Exit("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

// DeleteBranch 删除本地分支；force=false 用 -d（仅允许已合入分支），force=true 用 -D。
func DeleteBranch(root, name string, force bool) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("非法分支名 %q", name)
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := New(root).Output("branch", flag, name)
	return err
}

// IsAncestor 报告 ancestor 是否是 descendant 的祖先提交（等价于是否已合入）。
func IsAncestor(root, ancestor, descendant string) (bool, error) {
	_, code, err := New(root).Exit("merge-base", "--is-ancestor", ancestor, descendant)
	if err != nil {
		return false, err
	}
	if code == 0 {
		return true, nil
	}
	if code == 1 {
		return false, nil
	}
	return false, &Error{Args: []string{"merge-base", "--is-ancestor", ancestor, descendant}, Code: code}
}

// CommitsAhead 返回 ref 领先 base 的提交数（`git rev-list --count base..ref`）。
func CommitsAhead(root, base, ref string) (int, error) {
	out, err := New(root).Output("rev-list", "--count", base+".."+ref)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("解析提交数失败: %w", err)
	}
	return n, nil
}

// LastCommitUnix 返回 HEAD 最近一次提交的 Unix 秒级时间戳；空仓库报错。
func LastCommitUnix(root string) (int64, error) {
	out, err := New(root).Output("log", "-1", "--format=%ct")
	if err != nil {
		return 0, err
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("解析提交时间失败: %w", err)
	}
	return ts, nil
}

// AddedLine 是 unified diff 中的一条新增代码行（含仓库相对 POSIX 路径与目标文件 1-based 行号）。
type AddedLine struct {
	File string
	Line int
	Text string
}

// DiffAddedLines 返回 `<base>..HEAD` 中全部新增（`+`）行。
func DiffAddedLines(root, base string) ([]AddedLine, error) {
	out, err := New(root).Output("-c", "core.quotePath=false", "diff", "-U0", "--no-renames", "--no-color", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	return ParseUnifiedDiffAdded(out), nil
}

// WorktreeAddedLines 返回工作区（含已暂存与未暂存改动）相对 HEAD 的全部新增（`+`）行。
func WorktreeAddedLines(root string) ([]AddedLine, error) {
	out, err := New(root).Output("-c", "core.quotePath=false", "diff", "-U0", "--no-renames", "--no-color", "HEAD")
	if err != nil {
		return nil, err
	}
	return ParseUnifiedDiffAdded(out), nil
}

var hunkHeaderRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// ParseUnifiedDiffAdded 解析 `git diff -U0 --no-renames --no-color` 输出，提取全部新增行及其目标行号。
func ParseUnifiedDiffAdded(out []byte) []AddedLine {
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	var added []AddedLine
	curFile := ""
	curLine := 0
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			curFile = ""
			curLine = 0
		case strings.HasPrefix(line, "+++ "):
			p := strings.TrimPrefix(line, "+++ ")
			if p == "/dev/null" {
				curFile = ""
				continue
			}
			if strings.HasPrefix(p, `"`) && strings.HasSuffix(p, `"`) {
				if uq, err := strconv.Unquote(p); err == nil {
					p = uq
				}
			}
			curFile = strings.TrimPrefix(p, "b/")
		case strings.HasPrefix(line, "@@ "):
			if m := hunkHeaderRe.FindStringSubmatch(line); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					curLine = n
				}
			}
		case curFile != "" && curLine > 0 && strings.HasPrefix(line, "+"):
			added = append(added, AddedLine{File: curFile, Line: curLine, Text: line[1:]})
			curLine++
		case curFile != "" && curLine > 0 && strings.HasPrefix(line, " "):
			curLine++
		}
	}
	return added
}

// SamePath 判断两个文件系统路径是否指向同一目录或文件（兼容 macOS /var → /private/var 与 Windows 短路径）。
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	norm := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	return norm(a) == norm(b)
}

// AddPaths 显式暂存指定路径列表。
func AddPaths(root string, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"add", "--"}, paths...)
	_, err := New(root).Output(args...)
	return err
}

// CommitOnly 仅提交指定路径集合，不夹带暂存区中其他无关改动。
func CommitOnly(root, message string, paths ...string) error {
	args := []string{"commit", "-m", message, "--"}
	args = append(args, paths...)
	_, err := New(root).Output(args...)
	return err
}

// CommitExists 报告 SHA 是否指向仓库中存在的 commit。
func CommitExists(root, sha string) (bool, error) {
	_, code, err := New(root).Exit("cat-file", "-e", sha+"^{commit}")
	if err != nil {
		return false, err
	}
	return code == 0, nil
}

// DiffNames 返回 `<base>..HEAD` 之间改动过的路径（重命名拆为删除 + 新增两侧）。
func DiffNames(root, base string) ([]string, error) {
	out, err := New(root).Output("diff", "--name-only", "-z", "--no-renames", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	return ParseZNames(out), nil
}

// CommitNames 返回某个 commit 自身改动过的路径（合并提交对每个父提交各算一次，根提交也算）。
func CommitNames(root, sha string) ([]string, error) {
	out, err := New(root).Output("diff-tree", "--no-commit-id", "--name-only", "-r", "-m", "--root", "-z", sha)
	if err != nil {
		return nil, err
	}
	return ParseZNames(out), nil
}

// StatusNames 返回工作区状态涉及的路径（含全部未跟踪文件；重命名/复制的两侧路径均纳入）。
func StatusNames(root string) ([]string, error) {
	out, err := New(root).Output("status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return nil, err
	}
	return ParseStatusZ(out), nil
}

// StagedNames 返回暂存区相对 HEAD 改动过的路径（重命名拆为删除 + 新增两侧）。
func StagedNames(root string) ([]string, error) {
	out, err := New(root).Output("diff", "--cached", "--name-only", "-z", "--no-renames")
	if err != nil {
		return nil, err
	}
	return ParseZNames(out), nil
}

// TrackedNames 返回 prefix 之下被 git 跟踪的路径；prefix 为空时返回全部跟踪路径。
func TrackedNames(root, prefix string) ([]string, error) {
	args := []string{"ls-files", "-z"}
	if prefix != "" {
		args = append(args, "--", prefix)
	}
	out, err := New(root).Output(args...)
	if err != nil {
		return nil, err
	}
	return ParseZNames(out), nil
}

// TrackedRegularFiles 返回被 git 跟踪的普通文件路径（保持 git 输出顺序，通常即字典序），
// 跳过符号链接（mode 120000）与子模块 gitlink（mode 160000）。
func TrackedRegularFiles(root string) ([]string, error) {
	out, err := New(root).Output("ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	return ParseLsFilesStageZ(out), nil
}

// ParseLsFilesStageZ 解析 `git ls-files -z --stage` 输出：每条记录形如 `<mode> <object> <stage>\t<path>`，
// 仅保留普通文件（mode 100644 / 100755），同一路径的多条冲突暂存记录只算一次。
func ParseLsFilesStageZ(out []byte) []string {
	var names []string
	seen := map[string]bool{}
	for _, f := range bytes.Split(out, []byte{0}) {
		i := bytes.IndexByte(f, '\t')
		if i < 0 || !bytes.HasPrefix(f, []byte("100")) {
			continue
		}
		name := string(f[i+1:])
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// CandidateInputFiles 返回仓库内用于门禁输入指纹采集的候选文件路径列表：
// 覆盖全部已跟踪文件（含工作区已删除但仍在索引中的文件）与未被 .gitignore 忽略的新增未跟踪文件，
// 自动排除 target/、node_modules/、dev_temp/ 等忽略目录；统一 POSIX `/` 归一化、去重并按字典序排序。
func CandidateInputFiles(root string) ([]string, error) {
	out, err := New(root).Output("ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	raw := ParseZNames(out)
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	names := make([]string, 0, len(raw))
	for _, p := range raw {
		norm := glob.ToPOSIX(p)
		if !seen[norm] {
			seen[norm] = true
			names = append(names, norm)
		}
	}
	sort.Strings(names)
	return names, nil
}

// SetConfig 把 key 写入 root 仓库的本地 git config。
func SetConfig(root, key, value string) error {
	_, err := New(root).Output("config", key, value)
	return err
}

// ParseZNames 拆分 NUL 分隔的路径列表。
func ParseZNames(out []byte) []string {
	var names []string
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			names = append(names, string(f))
		}
	}
	return names
}

// ParseStatusZ 解析 `git status --porcelain=v1 -z` 输出。
// 每条记录形如 `XY <path>`；X 或 Y 为 R/C 时其后还有一条 NUL 分隔的原路径。
func ParseStatusZ(out []byte) []string {
	var names []string
	fields := bytes.Split(out, []byte{0})
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 3 {
			continue
		}
		names = append(names, string(f[3:]))
		if (f[0] == 'R' || f[0] == 'C' || f[1] == 'R' || f[1] == 'C') && i+1 < len(fields) {
			i++
			names = append(names, string(fields[i]))
		}
	}
	return names
}

// GitignoreHas 报告 .gitignore 内容是否含忽略目录 target 的有效规则：
// 非空、非注释、非否定行，去掉前导 `/` 后等于 target 或 target/。
func GitignoreHas(data []byte, target string) bool {
	return gitignoreHas(string(data), target)
}

func gitignoreHas(text, target string) bool {
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimRight(line, " \t\r")
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "!") {
			continue
		}
		s = strings.TrimPrefix(s, "/")
		if s == target || s == target+"/" {
			return true
		}
	}
	return false
}
