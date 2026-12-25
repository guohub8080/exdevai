package gitutil

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

func TestFindRoot(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	deep := filepath.Join(repo.Root, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	got, ok, err := FindRoot(deep)
	if err != nil || !ok || got != repo.Root {
		t.Fatalf("FindRoot = (%q, %v, %v)", got, ok, err)
	}
	// 相对路径起点
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(deep); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	// macOS 的 /var 是 /private/var 的符号链接；Windows CI 的 TEMP 含 RUNNER~1 8.3 短路径，
	// 双侧统一 EvalSymlinks 后再比较真实目录。
	real, err := filepath.EvalSymlinks(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err = FindRoot(".")
	if err != nil || !ok {
		t.Fatalf("相对起点 FindRoot = (%q, %v, %v)", got, ok, err)
	}
	gotReal, err := filepath.EvalSymlinks(got)
	if err != nil || gotReal != real {
		t.Errorf("相对起点 FindRoot = (%q -> %q), 期望 %q (err=%v)", got, gotReal, real, err)
	}
	// 不在仓库内
	if _, ok, err := FindRoot(t.TempDir()); ok || err != nil {
		t.Errorf("临时目录不应被识别为仓库: ok=%v err=%v", ok, err)
	}
}

// git worktree 的 .git 是文件而非目录。
func TestFindRootWorktree(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	wt := filepath.Join(t.TempDir(), "wt")
	repo.Git(t, "worktree", "add", "-q", wt)
	got, ok, err := FindRoot(wt)
	if err != nil || !ok || got != wt {
		t.Fatalf("worktree 根 = (%q, %v, %v)", got, ok, err)
	}
	if sha, err := ShortSHA(wt); err != nil || sha != repo.HEAD(t) {
		t.Errorf("worktree 内 ShortSHA = (%q, %v)", sha, err)
	}
	mainGitDir, err := GitDir(repo.Root)
	if err != nil {
		t.Fatalf("主仓 GitDir 失败: %v", err)
	}
	wtGitDir, err := GitDir(wt)
	if err != nil {
		t.Fatalf("worktree GitDir 失败: %v", err)
	}
	if mainGitDir == wtGitDir || !strings.Contains(filepath.ToSlash(wtGitDir), "/.git/worktrees/") {
		t.Errorf("worktree GitDir 应独立于主仓: main=%q wt=%q", mainGitDir, wtGitDir)
	}
}

func TestShortSHAAndCommitExists(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	sha, err := ShortSHA(repo.Root)
	if err == nil {
		t.Fatalf("空仓库不应有 HEAD SHA: %q", sha)
	}
	var ge *Error
	if !errors.As(err, &ge) || ge.Code == 0 {
		t.Errorf("错误应携带非零退出码: %v", err)
	}
	repo.Write(t, "a.txt", "a\n")
	head := repo.Commit(t, "init", "a.txt")
	if got, err := ShortSHA(repo.Root); err != nil || got != head {
		t.Fatalf("ShortSHA = (%q, %v), 期望 %q", got, err, head)
	}
	if ok, err := CommitExists(repo.Root, head); !ok || err != nil {
		t.Errorf("CommitExists(%q) = (%v, %v)", head, ok, err)
	}
	if ok, err := CommitExists(repo.Root, "deadbeef"); ok || err != nil {
		t.Errorf("不存在的 commit 应为 (false, nil)，实际 (%v, %v)", ok, err)
	}
	// 非 Git 目录：如实返回 (false, nil)，不 panic、不报环境错误
	if ok, err := IsRepo(t.TempDir()); ok || err != nil {
		t.Errorf("普通目录应为 (false, nil)，实际 (%v, %v)", ok, err)
	}
	if ok, err := IsRepo(repo.Root); !ok || err != nil {
		t.Errorf("IsRepo = (%v, %v)", ok, err)
	}
}

func TestDiffStatusStagedTrackedNames(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "keep.txt", "k\n")
	repo.Write(t, "old.txt", "o\n")
	base := repo.Commit(t, "base", "keep.txt", "old.txt")
	repo.Remove(t, "old.txt")
	repo.Write(t, "new.txt", "n\n")
	head := repo.Commit(t, "second", "old.txt", "new.txt")

	if got, err := DiffNames(repo.Root, base); err != nil || !reflect.DeepEqual(got, []string{"new.txt", "old.txt"}) {
		t.Errorf("DiffNames = (%q, %v)", got, err)
	}
	if got, err := DiffNames(repo.Root, head); err != nil || len(got) != 0 {
		t.Errorf("同一提交 DiffNames 应为空: (%q, %v)", got, err)
	}
	if _, err := DiffNames(repo.Root, "deadbeef"); err == nil {
		t.Error("无效 base 应报错")
	}

	// 工作区：修改、删除、未跟踪文件（含子目录）、暂存的重命名
	repo.Write(t, "keep.txt", "changed\n")
	repo.Write(t, "untracked.txt", "u\n")
	repo.Write(t, "sub/dir/deep.txt", "d\n")
	repo.Write(t, "staged.txt", "s\n")
	repo.Add(t, "staged.txt")
	repo.Git(t, "mv", "new.txt", "renamed.txt")
	got, err := StatusNames(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"keep.txt", "renamed.txt", "new.txt", "staged.txt", "sub/dir/deep.txt", "untracked.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StatusNames = %q, 期望 %q（重命名两侧都要纳入）", got, want)
	}
	got, err = StagedNames(repo.Root)
	if err != nil || !reflect.DeepEqual(got, []string{"new.txt", "renamed.txt", "staged.txt"}) {
		t.Errorf("StagedNames = (%q, %v)", got, err)
	}
	got, err = TrackedNames(repo.Root, "sub")
	if err != nil || len(got) != 0 {
		t.Errorf("未跟踪目录 TrackedNames = (%q, %v)", got, err)
	}
	repo.Add(t, "sub")
	if got, err = TrackedNames(repo.Root, "sub"); err != nil || !reflect.DeepEqual(got, []string{"sub/dir/deep.txt"}) {
		t.Errorf("TrackedNames = (%q, %v)", got, err)
	}
}

// TrackedRegularFiles 只返回已跟踪的普通文件：符号链接与子模块 gitlink 不在内，仅暂存未提交的文件同样算已跟踪。
func TestTrackedRegularFiles(t *testing.T) {
	// 解析器：普通文件（100644 / 100755）、符号链接（120000）、gitlink（160000）与同一文件的冲突暂存记录
	out := []byte("100644 a1 0\tsrc/a.txt\x00" +
		"100755 b2 0\tbin/tool\x00" +
		"120000 c3 0\tlink.txt\x00" +
		"160000 d4 0\tvendor/lib\x00" +
		"100644 e5 1\tconflict.txt\x00" +
		"100644 e6 2\tconflict.txt\x00" +
		"\x00")
	if got := ParseLsFilesStageZ(out); !reflect.DeepEqual(got, []string{"src/a.txt", "bin/tool", "conflict.txt"}) {
		t.Errorf("ParseLsFilesStageZ = %q", got)
	}

	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Write(t, "dir/b.txt", "b\n")
	repo.Commit(t, "seed", "a.txt", "dir/b.txt")
	fullSHA := repo.Git(t, "rev-parse", "HEAD")
	repo.Write(t, "untracked.txt", "u\n")
	want := []string{"a.txt", "dir/b.txt"}
	if got, err := TrackedRegularFiles(repo.Root); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("TrackedRegularFiles = (%q, %v), 期望 %q", got, err, want)
	}
	// 已暂存未提交的普通文件算已跟踪；符号链接与 gitlink（以 HEAD 模拟子模块提交）不算
	repo.Write(t, "staged.txt", "s\n")
	repo.Git(t, "add", "--", "staged.txt")
	want = []string{"a.txt", "dir/b.txt", "staged.txt"}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(repo.Root, "a.txt"), filepath.Join(repo.Root, "link.txt")); err != nil {
			t.Fatal(err)
		}
		repo.Git(t, "add", "--", "link.txt")
	}
	repo.Git(t, "update-index", "--add", "--cacheinfo", "160000,"+fullSHA+",vendor/lib")
	if got, err := TrackedRegularFiles(repo.Root); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("TrackedRegularFiles = (%q, %v), 期望 %q", got, err, want)
	}
	if _, err := TrackedRegularFiles(t.TempDir()); err == nil {
		t.Error("非 Git 目录应报错")
	}
}

func TestCommitNames(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Write(t, "dir/b.txt", "b\n")
	root := repo.Commit(t, "root", "a.txt", "dir/b.txt")
	got, err := CommitNames(repo.Root, root)
	if err != nil || !reflect.DeepEqual(got, []string{"a.txt", "dir/b.txt"}) {
		t.Errorf("根提交 CommitNames = (%q, %v)", got, err)
	}
	repo.Write(t, "c.txt", "c\n")
	first := repo.Commit(t, "first", "c.txt")
	trunk := repo.Git(t, "symbolic-ref", "--short", "HEAD")
	repo.Git(t, "checkout", "-q", "-b", "feature", root)
	repo.Write(t, "d.txt", "d\n")
	second := repo.Commit(t, "second", "d.txt")
	repo.Git(t, "checkout", "-q", trunk)
	repo.Git(t, "merge", "-q", "--no-ff", "-m", "merge", "feature")
	merge := repo.HEAD(t)
	// 合并提交对每个父提交各输出一次（-m）
	got, err = CommitNames(repo.Root, merge)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"c.txt", "d.txt"}) {
		t.Errorf("合并提交 CommitNames = %q", got)
	}
	if got, _ := CommitNames(repo.Root, first); !reflect.DeepEqual(got, []string{"c.txt"}) {
		t.Errorf("first CommitNames = %q", got)
	}
	if got, _ := CommitNames(repo.Root, second); !reflect.DeepEqual(got, []string{"d.txt"}) {
		t.Errorf("second CommitNames = %q", got)
	}
	// 短 SHA 全部可解析
	for _, sha := range []string{first, second, merge} {
		names, err := CommitNames(repo.Root, sha)
		if err != nil || len(names) == 0 {
			t.Errorf("CommitNames(%q) = (%q, %v)", sha, names, err)
		}
	}
	if _, err := CommitNames(repo.Root, "deadbeef"); err == nil {
		t.Error("无效 commit 应报错")
	}
}

func TestParseStatusZ(t *testing.T) {
	// 形如 "XY path" ；R/C 记录后随原路径
	out := []byte("M  a.go\x00R  new name.txt\x00old.txt\x00?? untracked dir/x.go\x00 R wt-renamed.txt\x00wt-old.txt\x00UU c.txt\x00\x00")
	want := []string{"a.go", "new name.txt", "old.txt", "untracked dir/x.go", "wt-renamed.txt", "wt-old.txt", "c.txt"}
	if got := ParseStatusZ(out); !reflect.DeepEqual(got, want) {
		t.Errorf("ParseStatusZ = %q, 期望 %q", got, want)
	}
	if got := ParseStatusZ([]byte("")); len(got) != 0 {
		t.Errorf("空输入应为空: %q", got)
	}
	if got := ParseZNames([]byte("a\x00b/c\x00\x00")); !reflect.DeepEqual(got, []string{"a", "b/c"}) {
		t.Errorf("ParseZNames = %q", got)
	}
}

func TestGitignoreHas(t *testing.T) {
	yes := []string{
		"dev_temp/\n",
		"# 注释\ndev_temp\n",
		"/dev_temp/\n",
		"node_modules\ndev_temp/   \n",
		"dev_temp/\r\n.DS_Store\r\n",
	}
	no := []string{
		"",
		"# dev_temp/\n",
		"!dev_temp/\n",
		"dev_temp_extra/\n",
		"dev_temp/*\n",
		"node_modules\n",
	}
	for _, s := range yes {
		if !GitignoreHas([]byte(s), "dev_temp") {
			t.Errorf("GitignoreHas(%q) 应为 true", s)
		}
	}
	for _, s := range no {
		if GitignoreHas([]byte(s), "dev_temp") {
			t.Errorf("GitignoreHas(%q) 应为 false", s)
		}
	}
}

func TestSetConfig(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	if err := SetConfig(repo.Root, "core.hooksPath", ".githooks"); err != nil {
		t.Fatal(err)
	}
	if got := repo.Git(t, "config", "--get", "core.hooksPath"); got != ".githooks" {
		t.Errorf("core.hooksPath = %q", got)
	}
}

func TestErrorMentionsExitCode(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	_, err := New(repo.Root).Output("rev-parse", "--short", "HEAD")
	var ge *Error
	if !errors.As(err, &ge) || ge.ExitCode() != 128 || !strings.Contains(err.Error(), "退出码 128") {
		t.Errorf("空仓库 rev-parse HEAD 应返回 *Error(128): %v", err)
	}
}

func TestIsValidSHA(t *testing.T) {
	for _, s := range []string{"4b8ebbf", "deadBEEF", strings.Repeat("a", 40), strings.Repeat("b", 64)} {
		if !IsValidSHA(s) {
			t.Errorf("%q 应是合法 SHA", s)
		}
	}
	for _, s := range []string{"", "abc", "--output=x", "HEAD", "main..dev", "abc ", "0x11", strings.Repeat("a", 65), "zzzzz"} {
		if IsValidSHA(s) {
			t.Errorf("%q 不应是合法 SHA", s)
		}
	}
}

func TestWorktreeListRemovePruneAndBranches(t *testing.T) {
	// 解析器纯单测
	porcelain := "worktree /repo\nHEAD 1111111111111111111111111111111111111111\nbranch refs/heads/main\n\n" +
		"worktree /repo/dev_temp/worktrees/w-1\nHEAD 2222222222222222222222222222222222222222\nbranch refs/heads/work/w-1\nlocked reason\n\n" +
		"worktree /repo/dev_temp/worktrees/gone\nHEAD 3333333333333333333333333333333333333333\ndetached\nprunable gitdir file points to non-existent location\n"
	parsed := ParseWorktreePorcelain([]byte(porcelain))
	if len(parsed) != 3 || !parsed[0].Main || parsed[0].Branch != "main" ||
		parsed[1].Main || parsed[1].Branch != "work/w-1" || !parsed[1].Locked ||
		!parsed[2].Detached || !parsed[2].Prunable {
		t.Fatalf("ParseWorktreePorcelain 不符: %+v", parsed)
	}

	// 真实 Git 仓库测试
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	base := repo.Commit(t, "init", "a.txt")
	if ts, err := LastCommitUnix(repo.Root); err != nil || ts <= 0 {
		t.Fatalf("LastCommitUnix = (%d, %v)", ts, err)
	}

	wt1 := filepath.Join(repo.Root, "dev_temp", "worktrees", "w-1")
	if err := os.MkdirAll(filepath.Dir(wt1), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WorktreeAdd(repo.Root, wt1, "work/w-1"); err != nil {
		t.Fatalf("WorktreeAdd 失败: %v", err)
	}
	list, err := WorktreeList(repo.Root)
	if err != nil || len(list) != 2 || !SamePath(list[0].Path, repo.Root) || !SamePath(list[1].Path, wt1) || list[1].Branch != "work/w-1" {
		t.Fatalf("WorktreeList = (%+v, %v)", list, err)
	}
	branches, err := LocalBranches(repo.Root, "work/")
	if err != nil || !reflect.DeepEqual(branches, []string{"work/w-1"}) {
		t.Fatalf("LocalBranches(work/) = (%v, %v)", branches, err)
	}
	if cur, err := CurrentBranch(wt1); err != nil || cur != "work/w-1" {
		t.Errorf("CurrentBranch(wt1) = (%q, %v)", cur, err)
	}

	// 在 wt1 提交一个新 commit，验证 IsAncestor 与 CommitsAhead
	if err := os.WriteFile(filepath.Join(wt1, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddPaths(wt1, "b.txt"); err != nil {
		t.Fatal(err)
	}
	repo.Git(t, "-C", wt1, "commit", "-q", "-m", "wip")
	ahead, err := CommitsAhead(wt1, base, "HEAD")
	if err != nil || ahead != 1 {
		t.Errorf("CommitsAhead = (%d, %v), 期望 1", ahead, err)
	}
	if merged, err := IsAncestor(repo.Root, "work/w-1", "HEAD"); err != nil || merged {
		t.Errorf("未合入分支 IsAncestor 应为 false: (%v, %v)", merged, err)
	}

	// 干净 worktree 可安全移除；未合入分支 -d 拒绝、-D 删除
	if err := WorktreeRemove(repo.Root, wt1, false); err != nil {
		t.Fatalf("WorktreeRemove 失败: %v", err)
	}
	if err := DeleteBranch(repo.Root, "work/w-1", false); err == nil {
		t.Error("未合入分支 force=false 应拒绝删除")
	}
	if err := DeleteBranch(repo.Root, "work/w-1", true); err != nil {
		t.Fatalf("DeleteBranch force=true 失败: %v", err)
	}
	if left, err := LocalBranches(repo.Root, "work/"); err != nil || len(left) != 0 {
		t.Errorf("删除后不应残留 work/* 分支: (%v, %v)", left, err)
	}

	// 手动删掉 worktree 目录后 WorktreeList 报告 Prunable，WorktreePrune 清理
	wt2 := filepath.Join(repo.Root, "dev_temp", "worktrees", "w-2")
	if err := WorktreeAdd(repo.Root, wt2, "work/w-2"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt2); err != nil {
		t.Fatal(err)
	}
	list, err = WorktreeList(repo.Root)
	if err != nil || len(list) != 2 || !list[1].Prunable {
		t.Fatalf("目录丢失后应报告 Prunable: (%+v, %v)", list, err)
	}
	if err := WorktreePrune(repo.Root); err != nil {
		t.Fatalf("WorktreePrune 失败: %v", err)
	}
	if list, err = WorktreeList(repo.Root); err != nil || len(list) != 1 {
		t.Errorf("Prune 后应仅剩主工作树: (%+v, %v)", list, err)
	}
}

func TestDiffAddedLines(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "src/a.go", "package src\n\nfunc a() {}\n")
	base := repo.Commit(t, "seed", "src/a.go")

	repo.Write(t, "src/a.go", "package src\n\nfunc a() {\n\tpanic(\"TODO\")\n}\n")
	repo.Write(t, "src/中文.rs", "fn f() {\n    todo!()\n}\n")
	repo.Commit(t, "add stubs", "src/a.go", "src/中文.rs")

	got, err := DiffAddedLines(repo.Root, base)
	if err != nil {
		t.Fatalf("DiffAddedLines 失败: %v", err)
	}
	want := []AddedLine{
		{File: "src/a.go", Line: 3, Text: "func a() {"},
		{File: "src/a.go", Line: 4, Text: "\tpanic(\"TODO\")"},
		{File: "src/a.go", Line: 5, Text: "}"},
		{File: "src/中文.rs", Line: 1, Text: "fn f() {"},
		{File: "src/中文.rs", Line: 2, Text: "    todo!()"},
		{File: "src/中文.rs", Line: 3, Text: "}"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DiffAddedLines 不符:\n got: %+v\nwant: %+v", got, want)
	}

	// 工作区未提交新增行
	repo.Write(t, "src/a.go", "package src\n\nfunc a() {\n\tpanic(\"TODO\")\n}\nfunc b() { panic(\"WIP\") }\n")
	wtGot, err := WorktreeAddedLines(repo.Root)
	if err != nil {
		t.Fatalf("WorktreeAddedLines 失败: %v", err)
	}
	wantWT := []AddedLine{{File: "src/a.go", Line: 6, Text: "func b() { panic(\"WIP\") }"}}
	if !reflect.DeepEqual(wtGot, wantWT) {
		t.Errorf("WorktreeAddedLines 不符:\n got: %+v\nwant: %+v", wtGot, wantWT)
	}
}

func TestGitCommonDirWorktree(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")

	wt := filepath.Join(t.TempDir(), "wt-common")
	repo.Git(t, "worktree", "add", "-q", "-b", "feat/common", wt)

	mainGitDir, err := GitDir(repo.Root)
	if err != nil {
		t.Fatalf("主仓 GitDir 失败: %v", err)
	}
	mainCommon, err := GitCommonDir(repo.Root)
	if err != nil {
		t.Fatalf("主仓 GitCommonDir 失败: %v", err)
	}
	wtGitDir, err := GitDir(wt)
	if err != nil {
		t.Fatalf("worktree GitDir 失败: %v", err)
	}
	wtCommon, err := GitCommonDir(wt)
	if err != nil {
		t.Fatalf("worktree GitCommonDir 失败: %v", err)
	}
	if !SamePath(mainCommon, mainGitDir) {
		t.Errorf("主仓 GitCommonDir 应与主仓 GitDir 相同: common=%q gitDir=%q", mainCommon, mainGitDir)
	}
	if !SamePath(mainCommon, wtCommon) {
		t.Errorf("主仓与 worktree 的 GitCommonDir 应指向同一公共目录: main=%q wt=%q", mainCommon, wtCommon)
	}
	if SamePath(wtGitDir, wtCommon) {
		t.Errorf("worktree 的私有 GitDir 不应等于公共 GitCommonDir: gitDir=%q common=%q", wtGitDir, wtCommon)
	}
	if _, err := GitCommonDir(t.TempDir()); err == nil {
		t.Error("非 Git 目录调用 GitCommonDir 应报错")
	}
}

func TestCandidateInputFiles(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\ntarget/\nnode_modules/\n*.log\n")
	repo.Write(t, "src/b.go", "package src\n")
	repo.Write(t, "src/deleted.go", "package src\n")
	repo.Write(t, "a.go", "package main\n")
	repo.Commit(t, "init", ".gitignore", "src/b.go", "src/deleted.go", "a.go")

	// 未被忽略的新增未跟踪文件
	repo.Write(t, "src/new_untracked.go", "package src\n")
	// 被 .gitignore 忽略的目录与文件
	repo.Write(t, "dev_temp/cache.txt", "ignored\n")
	repo.Write(t, "target/debug/app", "ignored\n")
	repo.Write(t, "node_modules/pkg/index.js", "ignored\n")
	repo.Write(t, "run.log", "ignored\n")
	// 已跟踪但在工作区被删除的文件（仍在 git index 中，应由 CandidateInputFiles 返回以便指纹检测缺失）
	if err := os.Remove(filepath.Join(repo.Root, "src", "deleted.go")); err != nil {
		t.Fatal(err)
	}

	got, err := CandidateInputFiles(repo.Root)
	if err != nil {
		t.Fatalf("CandidateInputFiles 失败: %v", err)
	}
	want := []string{
		".gitignore",
		"a.go",
		"src/b.go",
		"src/deleted.go",
		"src/new_untracked.go",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CandidateInputFiles = %q, 期望 %q", got, want)
	}
	if _, err := CandidateInputFiles(t.TempDir()); err == nil {
		t.Error("非 Git 目录调用 CandidateInputFiles 应报错")
	}
}
