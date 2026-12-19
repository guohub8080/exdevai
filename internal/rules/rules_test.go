package rules

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

// seedRepo 建一个沙箱仓库：写入 files（键为相对路径）并全部提交，使其成为已跟踪文件。
func seedRepo(t *testing.T, files map[string]string) *gitutiltest.Repo {
	t.Helper()
	repo := gitutiltest.NewRepo(t)
	for rel, content := range files {
		repo.Write(t, rel, content)
	}
	repo.Git(t, "add", "--", ".")
	repo.Git(t, "commit", "-q", "-m", "seed")
	return repo
}

// runRules 执行 enabled 规则，返回是否通过与全部输出。
func runRules(t *testing.T, repo *gitutiltest.Repo, enabled ...string) (bool, string) {
	t.Helper()
	var out bytes.Buffer
	ok, err := Run(Options{Root: repo.Root, Out: &out}, enabled)
	if err != nil {
		t.Fatalf("Run(%v) 意外报错: %v\n输出:\n%s", enabled, err, out.String())
	}
	return ok, out.String()
}

var failLineRe = regexp.MustCompile(`(?m)^\[FAIL\] ([a-z0-9-]+): (.+?)(?::(\d+))?: `)

// failLocations 提取输出中每条 [FAIL] 的 "规则: 文件[: 行号]"，只比对命中位置与顺序，不比对提示全文。
func failLocations(out string) []string {
	var locs []string
	for _, m := range failLineRe.FindAllStringSubmatch(out, -1) {
		loc := m[1] + ": " + m[2]
		if m[3] != "" {
			loc += ":" + m[3]
		}
		locs = append(locs, loc)
	}
	return locs
}

func TestRegistry(t *testing.T) {
	want := []string{
		"git-lf", "no-tracked-bin", "py-utf8", "no-tmp-hardcode", "rust-no-unwrap",
		"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
		"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
		"ts-pkg-no-publish-registry", "ts-pkg-no-npmrc-registry", "ts-pkg-no-link",
		"ts-pkg-verdaccio", "ts-pkg-verdaccio-probe",
		"go-path-stdlib", "py-path-stdlib", "rust-path-stdlib", "ts-path-stdlib",
		"no-manual-path-concat", "no-unfinished-stub", "rust-sccache-probe",
	}
	if got := Names(); !reflect.DeepEqual(got, want) {
		t.Errorf("Names() = %v, 期望 %v", got, want)
	}
	for _, r := range All() {
		if !Valid(r.Name) {
			t.Errorf("规则 %s 应被判为合法", r.Name)
		}
		if got, ok := Lookup(r.Name); !ok || got.Description == "" {
			t.Errorf("Lookup(%q) = (%+v, %v)", r.Name, got, ok)
		}
	}
	if Valid("git_lf") || Valid("Git-LF") || Valid("") {
		t.Error("规则名必须精确匹配")
	}
	var out bytes.Buffer
	List(&out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(want)+2 || lines[0] != "| name | description |" || lines[1] != "|---|---|" {
		t.Fatalf("rules list 表格头不符:\n%s", out.String())
	}
	for i, name := range want {
		if !strings.HasPrefix(lines[i+2], "| "+name+" | ") || !strings.HasSuffix(lines[i+2], " |") {
			t.Errorf("第 %d 行应为 %s 的表格行: %q", i+3, name, lines[i+2])
		}
	}
}

func TestRunEmptyAndUnknown(t *testing.T) {
	repo := seedRepo(t, map[string]string{"a.go": "package a\n"})
	if ok, got := runRules(t, repo); !ok || got != "" {
		t.Errorf("未启用规则应零输出通过: (%v, %q)", ok, got)
	}
	var out bytes.Buffer
	if _, err := Run(Options{Root: repo.Root, Out: &out}, []string{"no-such-rule"}); err == nil || !strings.Contains(err.Error(), "no-such-rule") {
		t.Errorf("未知规则名应报错，实际: %v", err)
	}
	// 非 Git 目录：读取已跟踪文件失败属于环境错误
	if _, err := Run(Options{Root: t.TempDir(), Out: &out}, []string{"git-lf"}); err == nil {
		t.Error("非 Git 目录应报环境错误")
	}
}

func TestRunSummaryAndCap(t *testing.T) {
	repo := seedRepo(t, map[string]string{".gitattributes": "* text=auto eol=lf\n", "a.txt": "x\n"})
	ok, got := runRules(t, repo, "git-lf", "no-tracked-bin")
	if !ok || got != "[INFO] 已启用 2 条内置规则并全部通过: git-lf, no-tracked-bin\n" {
		t.Errorf("全部通过时应只打印一行汇总: (%v, %q)", ok, got)
	}

	var lines []string
	for i := 0; i < 60; i++ {
		lines = append(lines, fmt.Sprintf("let v%d = x%d.unwrap();", i, i))
	}
	big := seedRepo(t, map[string]string{"lib.rs": strings.Join(lines, "\n") + "\n"})
	var out bytes.Buffer
	ok, err := Run(Options{Root: big.Root, Out: &out, MaxFindings: 10}, []string{"rust-no-unwrap"})
	if err != nil || ok {
		t.Fatalf("Run = (%v, %v), 期望不通过", ok, err)
	}
	if n := strings.Count(out.String(), "[FAIL] rust-no-unwrap: lib.rs:"); n != 10 {
		t.Errorf("每条规则最多打印 MaxFindings 处命中，实际 %d 处:\n%s", n, out.String())
	}
	if !strings.Contains(out.String(), "[FAIL] rust-no-unwrap: 共 60 处命中，以上仅显示前 10 处\n") {
		t.Errorf("截断时应打印命中总数:\n%s", out.String())
	}
}

func TestGitLF(t *testing.T) {
	cases := []struct {
		name    string
		content string // 空串表示不创建 .gitattributes
		pass    bool
		wantMsg string
	}{
		{"缺少 .gitattributes", "", false, "仓库根缺少 .gitattributes"},
		{"只有注释行", "# * text=auto eol=lf\n", false, "缺少非注释的 eol=lf 声明"},
		{"只有 crlf 声明", "*.cmd text eol=crlf\n", false, "缺少非注释的 eol=lf 声明"},
		{"标准声明", "* text=auto eol=lf\n", true, ""},
		{"多行中任一非注释行声明", "# 换行规则\n*.cmd text eol=crlf\n*.sh text eol=lf\n", true, ""},
		{"CRLF 行尾与行首尾空白", "\r\n  * text=auto eol=lf  \r\n", true, ""},
	}
	for _, c := range cases {
		repo := gitutiltest.NewRepo(t)
		repo.Write(t, "seed.txt", "seed\n")
		repo.Commit(t, "seed", "seed.txt")
		// .gitattributes 刻意不提交：首次提交前它尚未入库，规则取工作区文件
		if c.content != "" {
			repo.Write(t, ".gitattributes", c.content)
		}
		ok, got := runRules(t, repo, "git-lf")
		if ok != c.pass {
			t.Errorf("%s: Run = %v, 期望 %v\n%s", c.name, ok, c.pass, got)
		}
		if c.wantMsg != "" && !strings.HasPrefix(got, "[FAIL] git-lf: .gitattributes: "+c.wantMsg) {
			t.Errorf("%s: 输出不符:\n%s", c.name, got)
		}
		if c.pass && got != "[INFO] 已启用 1 条内置规则并全部通过: git-lf\n" {
			t.Errorf("%s: 通过时输出不符:\n%s", c.name, got)
		}
	}
}

// peImage 构造最小 PE 映像：MZ 头 + 指向 0x40 处 PE 签名的 e_lfanew。
func peImage() []byte {
	b := make([]byte, 0x48)
	copy(b, "MZ")
	binary.LittleEndian.PutUint32(b[0x3c:], 0x40)
	copy(b[0x40:], "PE\x00\x00")
	return b
}

func TestTrackedBin(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	binaries := map[string][]byte{
		"bin/macho-be32": []byte("\xfe\xed\xfa\xce\x00\x00\x00\x01"),
		"bin/macho-le32": []byte("\xce\xfa\xed\xfe\x01"),
		"bin/macho-be64": []byte("\xfe\xed\xfa\xcf\x00"),
		"bin/debug":      append([]byte("\xcf\xfa\xed\xfe"), 0, 1, 2),
		"bin/universal":  []byte("\xca\xfe\xba\xbe\x00"),
		"lib/a.so":       []byte("\x7fELF\x02\x01"),
		"win/tool.exe":   []byte("MZ\x90\x00\x03"),
		"win/tool.dll":   []byte("MZ\x90\x00\x03"),
		"win/driver.sys": peImage(),
		"renamed-no-ext": peImage(),
		"App.class":      []byte("\xca\xfe\xba\xbe\x00\x00\x00\x34"),
	}
	texts := []string{
		"notes.txt", "empty.bin", "fake.dat", "源码/main.go",
	}
	for rel, data := range binaries {
		path := filepath.Join(repo.Root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range texts {
		repo.Write(t, rel, "MZ 是 DOS 头标记；没有 PE 签名也不是 .exe\n")
	}
	repo.Write(t, "empty.bin", "")
	repo.Git(t, "add", "--", ".")
	repo.Git(t, "commit", "-q", "-m", "seed")

	// 未跟踪的二进制不扫描（规则只看 git ls-files）
	repo.Write(t, "untracked.so", "\x7fELF\x02\x01")

	ok, got := runRules(t, repo, "no-tracked-bin")
	if ok {
		t.Fatalf("含已跟踪二进制时应不通过:\n%s", got)
	}
	for rel, data := range binaries {
		if !strings.Contains(got, "[FAIL] no-tracked-bin: "+rel+": 已跟踪的编译二进制（") {
			t.Errorf("应报出已跟踪二进制 %s:\n%s", rel, got)
		}
		if len(data) >= 4 && bytes.HasPrefix(data, []byte("MZ")) && !strings.Contains(got, "Windows PE") {
			t.Errorf("%s 应识别为 Windows PE:\n%s", rel, got)
		}
	}
	for _, rel := range texts {
		if strings.Contains(got, rel+":") {
			t.Errorf("文本文件 %s 不应被报出:\n%s", rel, got)
		}
	}
	if strings.Contains(got, "untracked.so") {
		t.Errorf("未跟踪文件不应被扫描:\n%s", got)
	}

	// 已跟踪但在工作区被删除的文件直接跳过；指向二进制的符号链接不是二进制本身
	repo.Remove(t, "lib/a.so")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(repo.Root, "bin", "debug"), filepath.Join(repo.Root, "debug-link")); err != nil {
			t.Fatal(err)
		}
		repo.Git(t, "add", "--", "debug-link")
	}
	_, got = runRules(t, repo, "no-tracked-bin")
	if strings.Contains(got, "lib/a.so") || strings.Contains(got, "debug-link") {
		t.Errorf("工作区缺失的文件与符号链接不应被报出:\n%s", got)
	}
	if !strings.Contains(got, "bin/debug") {
		t.Errorf("其余二进制仍应被报出:\n%s", got)
	}
}

func TestTmpHardcode(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"main.go":           "package main\n\nvar p = \"/tmp/a\" // exdevai:allow-tmp\nvar q = \"/tmp/b\"\n",
		"scripts/deploy.sh": "#!/bin/sh\ncp x /private/tmp/out\n",
		"src/app.ts":        "export const t = 1;\n",
		"src/UPPER.SH":      "echo /tmp/x\n",
		"doc.md":            "see /tmp/x\n",
		"main_test.go":      "var p = \"/tmp/test\"\n",
		"src/a.test.ts":     "const p = '/tmp/x';\n",
		"tests/a.py":        "P = '/tmp/x'\n",
		"src/tests/b.rs":    "let p = \"/tmp/x\";\n",
		"notes.txt":         "/tmp/whatever\n",
		"config.toml":       "path = \"/tmp/x\"\n",
	})
	// git ls-files 按路径字典序输出
	want := []string{
		"no-tmp-hardcode: main.go:4", "no-tmp-hardcode: scripts/deploy.sh:2", "no-tmp-hardcode: src/UPPER.SH:1",
	}
	if ok, got := runRules(t, repo, "no-tmp-hardcode"); ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Errorf("Run = (%v), 命中位置不符:\n%s\n期望: %v", ok, got, want)
	}
	// 未跟踪文件不扫描；排除之外的其余扩展名逐个命中并给出正确行号
	repo.Write(t, "untracked.js", "x = '/tmp/y'\n")
	ok, got := runRules(t, repo, "no-tmp-hardcode")
	if ok || strings.Contains(got, "untracked.js") {
		t.Errorf("未跟踪文件不应被扫描:\n%s", got)
	}
	var files []string
	for i, ext := range []string{"py", "ts", "mts", "js", "mjs", "rs", "sh", "go", "swift"} {
		files = append(files, fmt.Sprintf("src/%d.%s", i, ext))
	}
	for _, rel := range files {
		repo.Write(t, rel, "line1\nline2 /tmp/x\n/private/tmp/y\n")
	}
	repo.Git(t, "add", "--", "src")
	repo.Git(t, "commit", "-q", "-m", "more")
	_, got = runRules(t, repo, "no-tmp-hardcode")
	for _, rel := range files {
		// CRLF 不影响行号：第 2、3 行各报一次
		if n := strings.Count(got, "[FAIL] no-tmp-hardcode: "+rel+":"); n != 2 ||
			!strings.Contains(got, "[FAIL] no-tmp-hardcode: "+rel+":2:") || !strings.Contains(got, "[FAIL] no-tmp-hardcode: "+rel+":3:") {
			t.Errorf("%s 应在第 2、3 行各报一次:\n%s", rel, got)
		}
	}
}

func TestTmpHardcodeCRLFLineNumbers(t *testing.T) {
	repo := seedRepo(t, map[string]string{"crlf.py": "a = 1\r\nb = '/tmp/1'\r\nc = '/tmp/2'\r\n"})
	_, got := runRules(t, repo, "no-tmp-hardcode")
	if !strings.Contains(got, "crlf.py:2:") || !strings.Contains(got, "crlf.py:3:") {
		t.Errorf("CRLF 文件的行号应不受影响:\n%s", got)
	}
}

func TestRustUnwrap(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"src/lib.rs":       "fn main() {\n    let x: Result<i32, ()> = Ok(1);\n    let y = x.unwrap(); // exdevai:allow-unwrap\n    let z = x.unwrap();\n}\n",
		"src/util.rs":      "fn a() -> Option<u8> {\n    let v = Some(1).unwrap();\n}\n\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn t() {\n        let v = Some(1).unwrap();\n        let w = Some(2).unwrap();\n    }\n}\n",
		"src/edge.rs":      "fn b() { let v = vec![1].pop().unwrap(); }\n",
		"src/parser.rs":    "fn parse() {\n    let n = \"12\".parse::<u8>().unwrap();\n}\n\n#[cfg( test )]\nmod tests {\n    fn t() { let v = Some(1).unwrap(); }\n}\n",
		"src/gate_test.rs": "fn t() { let v = Some(1).unwrap(); }\n",
		"tests/it.rs":      "fn t() { let v = Some(1).unwrap(); }\n",
		"benches/b.rs":     "fn t() { let v = Some(1).unwrap(); }\n",
		"examples/e.rs":    "fn t() { let v = Some(1).unwrap(); }\n",
		"plain.txt":        "let v = x.unwrap();\n",
	})
	want := []string{
		"rust-no-unwrap: src/edge.rs:1", "rust-no-unwrap: src/lib.rs:4",
		"rust-no-unwrap: src/parser.rs:2", "rust-no-unwrap: src/util.rs:2",
	}
	if ok, got := runRules(t, repo, "rust-no-unwrap"); ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Errorf("Run = (%v), 命中位置不符:\n%s\n期望: %v", ok, got, want)
	}
}

func TestPyUTF8Integration(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"tool.py":   "import io\n\n\ndef read(p):\n    return open(p).read()\n",
		"ok.py":     "def read(p):\n    with open(p, encoding=\"utf-8\") as f:\n        return f.read()\n",
		"types.pyi": "def open(p): ...\n",
		"broken.py": "\xef\xbb\xbfwith open('a') as f:\n    pass\n",
	})
	want := []string{"py-utf8: broken.py:1", "py-utf8: tool.py:5"}
	if ok, got := runRules(t, repo, "py-utf8"); ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Errorf("Run = (%v), 命中位置不符:\n%s\n期望: %v", ok, got, want)
	}
	repo.Write(t, "untracked.py", "open('a')\n")
	if _, got := runRules(t, repo, "py-utf8"); strings.Contains(got, "untracked.py") {
		t.Errorf("未跟踪文件不应被扫描:\n%s", got)
	}
}

func TestMultipleRulesReportIndependently(t *testing.T) {
	repo := seedRepo(t, map[string]string{"a.txt": "x\n", "s.sh": "cp a /tmp/b\n"})
	want := []string{"no-tmp-hardcode: s.sh:1", "git-lf: .gitattributes"}
	if ok, got := runRules(t, repo, "no-tmp-hardcode", "git-lf", "no-tracked-bin"); ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Errorf("各规则应互不影响并按启用顺序输出: (%v)\n%s\n期望: %v", ok, got, want)
	}
}

func TestRunRulesExclude(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"dist/bundle.js":          "const x = a ?? '/tmp/build';\n",
		"dist/tool.elf":           "\x7fELF\x02\x01",
		"probes/legacy/script.py": "open('data.txt')\n",
		"src/app.ts":              "export const v = x ?? 1;\n",
	})
	var out bytes.Buffer
	ok, err := Run(Options{
		Root:    repo.Root,
		Out:     &out,
		Exclude: []string{"dist/**", "probes/**"},
	}, []string{"git-lf", "no-tracked-bin", "py-utf8", "no-tmp-hardcode", "ts-no-nullish"})
	if err != nil || ok {
		t.Fatalf("Run = (%v, %v)\n%s", ok, err, out.String())
	}
	want := []string{"git-lf: .gitattributes", "ts-no-nullish: src/app.ts:1"}
	if got := failLocations(out.String()); !reflect.DeepEqual(got, want) {
		t.Errorf("排除后命中位置不符: got=%v, want=%v\n输出:\n%s", got, want, out.String())
	}

	// 即使把 .gitattributes 或 ** 写进 Exclude，git-lf 仍不受 rules_exclude 影响
	out.Reset()
	ok, err = Run(Options{
		Root:    repo.Root,
		Out:     &out,
		Exclude: []string{".gitattributes", "**"},
	}, []string{"git-lf", "ts-no-nullish"})
	if err != nil || ok {
		t.Fatalf("git-lf 应不受 rules_exclude 影响: (%v, %v)\n%s", ok, err, out.String())
	}
	if got := failLocations(out.String()); !reflect.DeepEqual(got, []string{"git-lf: .gitattributes"}) {
		t.Errorf("仅应报 git-lf，实际: %v\n%s", got, out.String())
	}

	// 非法 exclude glob 直接报错
	out.Reset()
	if _, err := Run(Options{Root: repo.Root, Out: &out, Exclude: []string{"a/**b"}}, []string{"ts-no-nullish"}); err == nil {
		t.Error("非法 Exclude glob 应报错")
	}
}

func TestRunAllHits(t *testing.T) {
	var lines []string
	for i := 0; i < 60; i++ {
		lines = append(lines, fmt.Sprintf("let v%d = x%d.unwrap();", i, i))
	}
	repo := seedRepo(t, map[string]string{"lib.rs": strings.Join(lines, "\n") + "\n"})

	// 默认（AllHits: false）截断在 DefaultMaxFindings（50）处
	var capped bytes.Buffer
	ok, err := Run(Options{Root: repo.Root, Out: &capped}, []string{"rust-no-unwrap"})
	if err != nil || ok {
		t.Fatalf("默认 Run = (%v, %v)", ok, err)
	}
	if n := strings.Count(capped.String(), "[FAIL] rust-no-unwrap: lib.rs:"); n != DefaultMaxFindings {
		t.Errorf("默认应截断在 %d 处，实际 %d 处", DefaultMaxFindings, n)
	}
	if !strings.Contains(capped.String(), "[FAIL] rust-no-unwrap: 共 60 处命中，以上仅显示前 50 处\n") {
		t.Errorf("默认截断应输出汇总行:\n%s", capped.String())
	}

	// AllHits: true 打印全部 60 处不截断
	var all bytes.Buffer
	ok, err = Run(Options{Root: repo.Root, Out: &all, AllHits: true}, []string{"rust-no-unwrap"})
	if err != nil || ok {
		t.Fatalf("AllHits Run = (%v, %v)", ok, err)
	}
	if n := strings.Count(all.String(), "[FAIL] rust-no-unwrap: lib.rs:"); n != 60 {
		t.Errorf("AllHits 应打印全部 60 处，实际 %d 处", n)
	}
	if !strings.Contains(all.String(), "[FAIL] rust-no-unwrap: lib.rs:60:") {
		t.Errorf("AllHits 应包含第 60 行命中:\n%s", all.String())
	}
	if strings.Contains(all.String(), "以上仅显示前") || !strings.Contains(all.String(), "[FAIL] rust-no-unwrap: 共 60 处命中（已全量显示）\n") {
		t.Errorf("AllHits 汇总行不符:\n%s", all.String())
	}
}
