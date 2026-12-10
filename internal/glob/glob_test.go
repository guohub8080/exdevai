package glob

import (
	"os"
	"path/filepath"
	"testing"
)

func mustCompile(t *testing.T, p string) *Pattern {
	t.Helper()
	pat, err := Compile(p)
	if err != nil {
		t.Fatalf("Compile(%q) 意外报错: %v", p, err)
	}
	return pat
}

func TestCompileRejectsInvalid(t *testing.T) {
	for _, p := range []string{"", "   ", "/cmd/**", "cmd/", "a//b", "a/**b", "**go", "a/../b", "./..", "C:/x", `\\server\share`, "//x"} {
		if _, err := Compile(p); err == nil {
			t.Errorf("Compile(%q) 应报错", p)
		}
	}
}

func TestCompileNormalizesWindowsSeparators(t *testing.T) {
	pat := mustCompile(t, `.\cmd\**`)
	if got := pat.String(); got != "cmd/**" {
		t.Fatalf("归一化结果 = %q, 期望 cmd/**", got)
	}
	if !pat.Match(`cmd\a\b.go`) || !pat.Match("cmd/a/b.go") || pat.Match(`cmdx\a`) {
		t.Errorf("Windows 风格路径归一化匹配失败")
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		want    bool
	}{
		// 字面路径
		{"README.md", "README.md", true},
		{"README.md", "readme.md", false},
		{"README.md", "docs/README.md", false},
		{"cmd/exdevai/main.go", "cmd/exdevai/main.go", true},
		// * 不跨 /
		{"*.go", "a.go", true},
		{"*.go", "cmd/a.go", false},
		{"cmd/*", "cmd/a", true},
		{"cmd/*", "cmd/a/b", false},
		{"cmd/*.go", "cmd/a.go", true},
		{"cmd/*.go", "cmd/a/b.go", false},
		{"a*c", "ac", true},
		{"a*c", "abbbc", true},
		{"a*c", "abc/d", false},
		{"src/*/*.go", "src/a/b.go", true},
		{"src/*/*.go", "src/b.go", false},
		// ? 不跨 /
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"a?c", "abbc", false},
		{"a?c", "a/c", false},
		{"?.go", "a.go", true},
		{"?.go", "ab.go", false},
		{"中文?.go", "中文好.go", true}, // ? 按 rune 匹配
		{"中文?.go", "中文.go", false},
		// **/ 匹配 0+ 段
		{"**/a.go", "a.go", true},
		{"**/a.go", "x/a.go", true},
		{"**/a.go", "x/y/z/a.go", true},
		{"**/a.go", "a.go/x", false},
		{"**/a.go", "b.go", false},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/b", true},
		{"a/**/b", "a/x/y/b", true},
		{"a/**/b", "a/x/y", false},
		{"a/**/b", "b", false},
		// /** 匹配后代
		{"src/**", "src/x", true},
		{"src/**", "src/x/y/z", true},
		{"src/**", "src", false}, // 不含目录自身
		{"src/**", "srcx/a", false},
		{"src/**", "s/src/a", false},
		// 整体 **
		{"**", "a", true},
		{"**", "a/b/c.go", true},
		{"**/**", "a", true},
		{"a/**/**", "a/b", true},
		{"a/**/**", "a", false},
		// 特殊字符按字面处理
		{"a.b+c(d)", "a.b+c(d)", true},
		{"a[1]", "a[1]", true},
	}
	for _, c := range cases {
		got := mustCompile(t, c.pattern).Match(c.path)
		if got != c.want {
			t.Errorf("Match(%q, %q) = %v, 期望 %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestMatchAny(t *testing.T) {
	pats, err := CompileAll([]string{"cmd/**", "internal/**", "README.md"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"cmd/a.go", "internal/x/y.go", "README.md"} {
		if !MatchAny(pats, p) {
			t.Errorf("MatchAny 应命中 %q", p)
		}
	}
	for _, p := range []string{"AGENTS.md", "cmdx/a.go", "internal", "cmd/"} {
		if MatchAny(pats, p) {
			t.Errorf("MatchAny 不应命中 %q", p)
		}
	}
}

func TestCompileAllPropagatesError(t *testing.T) {
	if _, err := CompileAll([]string{"cmd/**", "bad/"}); err == nil {
		t.Fatal("含非法 glob 时 CompileAll 应报错")
	}
}

func TestIntersect(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		// 完全相同
		{"cmd/**", "cmd/**", true},
		{"README.md", "README.md", true},
		{"*", "*", true},
		// 一方字面路径匹配另一方 glob
		{"cmd/**", "cmd/exdevai/main.go", true},
		{"cmd/exdevai/main.go", "cmd/**", true},
		{"**/*.go", "internal/a/b.go", true},
		{"*.md", "README.md", true},
		{"*.md", "README.txt", false},
		{"cmd/*.go", "cmd/a/b.go", false},
		{"cmd/*.go", "cmd/b.go", true},
		// 静态目录前缀互相包含
		{"src/**", "src/app/**", true},
		{"src/app/**", "src/**", true},
		{"src/**", "srv/**", false},
		{"a/b/**", "a/bc/**", false},
		{"a/**/b/**", "a/x/b/c/d.go", true},
		{"internal/**", "internal/**", true},
		// 完全不相交
		{"cmd/**", "internal/**", false},
		{"cmd/**", "README.md", false},
		{"a/*", "a/b/**", false}, // * 不跨 /
		{"a/*", "a/*", true},
		{"?a", "ab", false},
		{"?b", "ab", true},
		{"src/**", "src", false}, // /** 不含目录自身
		{"**/*.go", "**/*.md", false},
		{"**", "x/y/z", true},
		{"a/**", "**/a", true}, // a/a 同时命中两者
		{"a/**", "**/b", true},
		{"x/**/*.go", "x/**/a/*.md", false},
		{"x/**/*.go", "x/**/a/*.go", true},
		{"*.go", "cmd/x.go", false},
		{"cmd/*.go", "**/x.go", true},
	}
	for _, c := range cases {
		got := Intersect(mustCompile(t, c.a), mustCompile(t, c.b))
		if got != c.want {
			t.Errorf("Intersect(%q, %q) = %v, 期望 %v", c.a, c.b, got, c.want)
		}
	}
}

// enumerate 枚举字母表上长度 1..maxLen 的全部字符串。
func enumerate(alphabet []string, maxLen int) []string {
	var out []string
	var rec func(prefix string, depth int)
	rec = func(prefix string, depth int) {
		if depth == 0 {
			return
		}
		for _, a := range alphabet {
			s := prefix + a
			out = append(out, s)
			rec(s, depth-1)
		}
	}
	rec("", maxLen)
	return out
}

// TestIntersectAgreesWithMatch 用穷举做交叉验证：对有限字母表上的全部短模式对，
// “存在同时命中二者的路径” 必须与 Intersect 的结论一致。
func TestIntersectAgreesWithMatch(t *testing.T) {
	paths := enumerate([]string{"a", "b", "/"}, 7)
	var pats []*Pattern
	for _, p := range enumerate([]string{"a", "b", "/", "*", "?", "**"}, 3) {
		pat, err := Compile(p)
		if err != nil {
			continue // 含空段、首尾 / 等非法模式
		}
		pats = append(pats, pat)
	}
	if len(pats) < 100 || len(paths) < 3000 {
		t.Fatalf("穷举规模异常: pats=%d paths=%d", len(pats), len(paths))
	}
	// matches[i][j] = pats[i] 命中 paths[j]
	matches := make([][]bool, len(pats))
	for i, p := range pats {
		row := make([]bool, len(paths))
		for j, s := range paths {
			row[j] = p.Match(s)
		}
		matches[i] = row
	}
	checked := 0
	for i, a := range pats {
		for j, b := range pats {
			want := false
			for k := range paths {
				if matches[i][k] && matches[j][k] {
					want = true
					break
				}
			}
			if got := Intersect(a, b); got != want {
				t.Errorf("Intersect(%q, %q) = %v, 穷举结论 = %v", a, b, got, want)
			}
			checked++
		}
	}
	if checked != len(pats)*len(pats) {
		t.Fatalf("交叉验证数量不符: %d", checked)
	}
}

func TestOverlapLists(t *testing.T) {
	as := mustCompileAll(t, []string{"cmd/**", "README.md", "docs/*"})
	bs := mustCompileAll(t, []string{"cmd/a.go", "internal/**", "*.md", "docs/a/b"})
	got := OverlapLists(as, bs)
	want := [][2]string{{"cmd/**", "cmd/a.go"}, {"README.md", "*.md"}}
	if len(got) != len(want) {
		t.Fatalf("OverlapLists = %v, 期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("OverlapLists[%d] = %v, 期望 %v", i, got[i], want[i])
		}
	}
}

func mustCompileAll(t *testing.T, ps []string) []*Pattern {
	t.Helper()
	pats, err := CompileAll(ps)
	if err != nil {
		t.Fatal(err)
	}
	return pats
}

func TestRel(t *testing.T) {
	cases := []struct {
		name       string
		root, base string
		target     string
		wantRel    string
		wantInRepo bool
	}{
		{"相对路径基于根", "/repo", "/repo", "cmd/a.go", "cmd/a.go", true},
		{"相对路径基于 cwd", "/repo", "/repo/sub", "../cmd/a.go", "cmd/a.go", true},
		{"cwd 不在仓库内时退回根", "/repo", "/elsewhere", "cmd/a.go", "cmd/a.go", true},
		{"绝对路径", "/repo", "/repo", "/repo/cmd/a.go", "cmd/a.go", true},
		{"仓库根本身", "/repo", "/repo", "/repo", ".", true},
		{"仓库外", "/repo", "/repo", "/elsewhere/a.go", "", false},
		{"同前缀兄弟目录", "/repo", "/repo", "/repox/a.go", "", false},
		{".. 逃逸仓库", "/repo", "/repo/sub", "../../etc/passwd", "", false},
		{"Windows 绝对路径", `C:\repo`, `C:\repo`, `C:\repo\cmd\a.go`, "cmd/a.go", true},
		{"Windows 相对路径", `C:\repo`, `C:\repo`, `cmd\a.go`, "cmd/a.go", true},
		{"Windows 其他盘符", `C:\repo`, `C:\repo`, `D:\x\a.go`, "", false},
		{"大小写不敏感前缀", "/Repo", "/Repo", "/repo/cmd/a.go", "cmd/a.go", true},
		{"无 cwd", "/repo", "", "x/y", "x/y", true},
	}
	for _, c := range cases {
		rel, ok := Rel(c.root, c.base, c.target)
		if ok != c.wantInRepo || rel != c.wantRel {
			t.Errorf("%s: Rel(%q, %q, %q) = (%q, %v), 期望 (%q, %v)", c.name, c.root, c.base, c.target, rel, ok, c.wantRel, c.wantInRepo)
		}
	}
}

// 符号链接与大小写差异在路径真实存在时应被解析后重新比对。
func TestRelResolvesSymlinks(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("Windows 上创建符号链接需要特权")
	}
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	rel, ok := Rel(filepath.ToSlash(link), "", filepath.ToSlash(real)+"/a.go")
	if !ok || rel != "a.go" {
		t.Errorf("经符号链接的仓库根: Rel = (%q, %v), 期望 (a.go, true)", rel, ok)
	}
	// 不存在的路径不会误判为仓库内
	if _, ok := Rel(filepath.ToSlash(link), "", filepath.ToSlash(real)+"-x/a.go"); ok {
		t.Error("不存在的兄弟目录不应被判定为仓库内")
	}
}
