package hooks

import (
	"strings"
	"testing"
)

func TestTokenize(t *testing.T) {
	cmd := `echo "a b" 'c d' e\ f 2>/tmp/err && FOO=bar grep -q x; cd /repo # 行内注释 | git push
git commit -m 'git push' | tee out.txt`
	segs := tokenize(cmd)
	var got [][]string
	for _, seg := range segs {
		var words []string
		for _, w := range seg.words {
			if w.quoted {
				words = append(words, `"`+w.text+`"`)
			} else {
				words = append(words, w.text)
			}
		}
		got = append(got, words)
	}
	want := [][]string{
		{"echo", `"a b"`, `"c d"`, "e f"},
		{"/tmp/err"},
		{"FOO=bar", "grep", "-q", "x"},
		{"cd", "/repo"},
		{"git", "commit", "-m", `"git push"`},
		{"tee", "out.txt"},
	}
	if len(got) != len(want) {
		t.Fatalf("分段数 = %d, 期望 %d:\n%q", len(got), len(want), got)
	}
	for i := range want {
		if strings.Join(got[i], "\x00") != strings.Join(want[i], "\x00") {
			t.Errorf("段 %d = %q, 期望 %q", i, got[i], want[i])
		}
	}
	if segs := tokenize(""); len(segs) != 0 {
		t.Errorf("空命令不应产生分段: %d", len(segs))
	}
	if segs := tokenize("   \n\t # only comment\n"); len(segs) != 0 {
		t.Errorf("仅注释不应产生分段: %d", len(segs))
	}
}

func TestInspectGitPush(t *testing.T) {
	yes := []string{
		"git push",
		"git push origin main",
		"git  push --force-with-lease",
		"git -C /repo push",
		"git -c core.hooksPath=/dev/null push",
		"git --git-dir .git --work-tree . push",
		"git-push",
		"sudo git push",
		"GIT_SSH_COMMAND='ssh -i k' git push",
		"go test ./... && git push",
		"git commit -m 'x'; git push",
		"echo y | git push",
		"cd /repo && git push",
		`sh -c "git push"`,
		"bash -c 'cd /repo && git push'",
		"eval 'git push'",
		`python3 -c "import subprocess; subprocess.run(['git', 'push'])"`,
		"nohup git push &",
		"$(git push)",
		"`git push`",
		"{ git push; }",
		"/usr/bin/git push",
		`"C:\Program Files\Git\cmd\git.exe" push`,
	}
	no := []string{
		"",
		"git status",
		"git checkout -b push",
		"git log push",
		"git remote add origin https://example.com/repo.git",
		"gh pr create --fill",
		"echo 'git push'",
		`git commit -m "git push"`,
		"# git push",
		"echo done # git push",
		"echo git push",
		"grep 'git push' file",
		"git config alias.pp push", // 只是把子命令名写进配置值
		"git log --oneline --grep=push",
		"git stash push -m wip", // stash push 不是推送
	}
	for _, c := range yes {
		if push, _ := inspect(c); !push {
			t.Errorf("应识别为 git push: %q", c)
		}
	}
	for _, c := range no {
		if push, _ := inspect(c); push {
			t.Errorf("不应识别为 git push: %q", c)
		}
	}
}

func TestInspectTmpWrite(t *testing.T) {
	yes := []string{
		"echo hi > /tmp/x.log",
		"cmd 2>> /tmp/err",
		"go test ./... 2>/tmp/t.log",
		"touch /tmp/a",
		"mkdir -p /tmp/work",
		"git worktree add /tmp/wt",
		"cp a /tmp/",
		"mv a /private/tmp/b",
		"curl -o /tmp/x https://example.com",
		"python script.py --out=/tmp/x",
		"FOO=/tmp/x cmd",
		"TMPDIR=/tmp go test ./...",
		"cd /tmp/x && make",
		"bash /tmp/x.sh",
		"docker run -v /tmp/x:/data img",
		`sh -c "echo > /tmp/x"`,
		"sed -i 's/a/b/' /tmp/f",
		"find /tmp -name x -delete",
		"rm -rf /tmp/x",
		"echo x | tee /tmp/x",
		"tar xf /tmp/a.tgz -C /tmp/out",
		"> /tmp/x",
		"/private/tmp/x/tool --flag",
		`node -e "require('fs').writeFileSync('/tmp/x', '')"`,
		"make -C /tmp/build",
	}
	no := []string{
		"cat /tmp/x",
		"ls /tmp",
		"ls -la /private/tmp",
		"head -n 5 /tmp/x",
		"grep foo /tmp/x",
		"echo /tmp/x",
		"echo 'write to /tmp/x'",
		"find /tmp -name x",
		"sed -n 1p /tmp/x",
		"test -f /tmp/x && echo yes",
		"wc -l /private/tmp/x",
		"cat /tmp/a > /dev/null",
		"go test ./...",
		"ls /var/tmp",
		"curl https://example.com/tmp/x",
		"git clone ssh://host/tmp/repo.git",
	}
	for _, c := range yes {
		if _, tmp := inspect(c); !tmp {
			t.Errorf("应识别为向 /tmp 写入: %q", c)
		}
	}
	for _, c := range no {
		if _, tmp := inspect(c); tmp {
			t.Errorf("不应识别为向 /tmp 写入: %q", c)
		}
	}
	// 两类判定互不干扰
	if push, tmp := inspect("git push && echo x > /tmp/log"); !push || !tmp {
		t.Errorf("复合命令应同时命中两类: (%v, %v)", push, tmp)
	}
	if push, tmp := inspect("echo ok"); push || tmp {
		t.Errorf("普通命令不应命中: (%v, %v)", push, tmp)
	}
}

func TestPatchPaths(t *testing.T) {
	text := "*** Begin Patch\n*** Update File: cmd/a.go\n@@\n-x\n+y\n*** Add File: docs/new.md\n+# hi\n*** Delete File: old.txt\n*** Move to: cmd/b.go\n*** End Patch\n"
	got := patchPaths(text)
	want := []string{"cmd/a.go", "docs/new.md", "old.txt", "cmd/b.go"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("patchPaths = %q, 期望 %q", got, want)
	}
	if p := patchPaths("no patch here"); len(p) != 0 {
		t.Errorf("无补丁标记时应为空: %q", p)
	}
}

func TestReadOnlyToolNames(t *testing.T) {
	for _, name := range []string{"Read", "read_file", "ReadFile", "read-multiple-files", "Grep", "Glob", "LS", "NotebookRead", "list_dir", "view_file"} {
		if !isReadOnlyTool(name) {
			t.Errorf("%q 应是只读工具", name)
		}
	}
	for _, name := range []string{"Write", "Edit", "MultiEdit", "write_to_file", "Bash", "search_and_replace", "replace_in_file", "create_file", "", "unknown"} {
		if isReadOnlyTool(name) {
			t.Errorf("%q 不应是只读工具", name)
		}
	}
	for _, name := range []string{"apply_patch", "ApplyPatch", "apply-patch"} {
		if !isPatchTool(name) {
			t.Errorf("%q 应是补丁工具", name)
		}
	}
	if isPatchTool("Write") {
		t.Error("Write 不应是补丁工具")
	}
}
