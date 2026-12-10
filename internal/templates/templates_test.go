package templates

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

func runInit(t *testing.T, root string, opt InitOptions) string {
	t.Helper()
	var out bytes.Buffer
	if err := Init(root, opt, &out); err != nil {
		t.Fatalf("Init 失败: %v\n输出:\n%s", err, out.String())
	}
	return out.String()
}

func TestInitFresh(t *testing.T) {
	root := t.TempDir()
	got := runInit(t, root, InitOptions{})
	for _, rel := range []string{
		"exdevai.toml", "handoffs/README.md", "handoffs/TEMPLATE.md",
		"handoffs/active/.gitkeep", "handoffs/archive/.gitkeep", ".gitattributes", ".gitignore",
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("init 后应存在: %s", rel)
		}
		if !strings.Contains(got, "[OK] 已创建: "+rel) {
			t.Errorf("输出应含已创建 %s:\n%s", rel, got)
		}
	}
	for _, rel := range []string{".githooks/pre-commit", ".githooks/pre-push"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			t.Errorf("未传 --hooks 不应生成 %s", rel)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".gitignore")); string(data) != "dev_temp/\n" {
		t.Errorf(".gitignore = %q", data)
	}
	if !strings.HasSuffix(got, "[OK] exdevai 初始化完成: "+root+"\n") {
		t.Errorf("输出结尾不符:\n%s", got)
	}
	// 仓库无需是 Git 仓库也能初始化
	if strings.Contains(got, "[FAIL]") || strings.Contains(got, "[ERROR]") {
		t.Errorf("全新目录初始化不应有失败项:\n%s", got)
	}
}

func TestInitIdempotentNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	runInit(t, root, InitOptions{})
	custom := "# 我的本地规则\nnode_modules/\n"
	if err := os.WriteFile(filepath.Join(root, "exdevai.toml"), []byte("[agents]\nroot_max_lines = 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	got := runInit(t, root, InitOptions{Hooks: true})
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		if strings.HasPrefix(line, "[OK] 已创建") && !strings.Contains(line, ".githooks") {
			t.Errorf("二次 init 不应再创建文件: %s", line)
		}
	}
	if !strings.Contains(got, "[INFO] 已存在，跳过: exdevai.toml") || !strings.Contains(got, "[INFO] 已存在，跳过: handoffs/TEMPLATE.md") {
		t.Errorf("已存在文件应被跳过:\n%s", got)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "exdevai.toml")); string(data) != "[agents]\nroot_max_lines = 42\n" {
		t.Errorf("未传 --force 时 exdevai.toml 被覆盖: %q", data)
	}
	// .gitignore 已被改写为不含 dev_temp：应追加一行且保留原内容
	if data, _ := os.ReadFile(filepath.Join(root, ".gitignore")); string(data) != custom+"dev_temp/\n" {
		t.Errorf(".gitignore = %q", data)
	}
}

func TestInitGitignoreAppend(t *testing.T) {
	cases := map[string]struct{ before, want string }{
		"LF 无尾换行": {"node_modules/\n.DS_Store", "node_modules/\n.DS_Store\ndev_temp/\n"},
		"CRLF":    {"node_modules/\r\n", "node_modules/\r\ndev_temp/\r\n"},
		"已有规则":    {"dev_temp\n", "dev_temp\n"},
		"带斜杠规则":   {"/dev_temp/\n", "/dev_temp/\n"},
	}
	for name, c := range cases {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(c.before), 0o600); err != nil {
			t.Fatal(err)
		}
		runInit(t, root, InitOptions{})
		data, _ := os.ReadFile(filepath.Join(root, ".gitignore"))
		if string(data) != c.want {
			t.Errorf("%s: .gitignore = %q, 期望 %q", name, data, c.want)
		}
		if info, _ := os.Stat(filepath.Join(root, ".gitignore")); info.Mode().Perm() != 0o600 {
			t.Errorf("%s: 追加规则不应改动 .gitignore 权限: %v", name, info.Mode().Perm())
		}
	}
}

func TestInitHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 钩子脚本的可执行位仅在类 Unix 平台有意义")
	}
	root := t.TempDir()
	got := runInit(t, root, InitOptions{Hooks: true})
	for _, rel := range []string{".githooks/pre-commit", ".githooks/pre-push"} {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("应生成 %s: %v", rel, err)
		}
		if info.Mode().Perm()&0o755 != 0o755 {
			t.Errorf("%s 权限 = %v, 期望 0755", rel, info.Mode().Perm())
		}
	}
	if !strings.Contains(got, "[INFO] 请执行以激活 Git Hooks: git config core.hooksPath .githooks") {
		t.Errorf("未传 --activate-hooks 应提示激活命令:\n%s", got)
	}

	// --activate-hooks 直接写入本仓 git config
	repo := gitutiltest.NewRepo(t)
	got = runInit(t, repo.Root, InitOptions{ActivateHooks: true})
	if !strings.Contains(got, "[OK] 已激活 Git Hooks: git config core.hooksPath .githooks") {
		t.Errorf("输出应含激活结果:\n%s", got)
	}
	if hp := repo.Git(t, "config", "--get", "core.hooksPath"); hp != ".githooks" {
		t.Errorf("core.hooksPath = %q", hp)
	}

	// --force 覆盖已有钩子并恢复可执行位
	hook := filepath.Join(repo.Root, ".githooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runInit(t, repo.Root, InitOptions{Hooks: true})
	if data, _ := os.ReadFile(hook); string(data) != "#!/bin/sh\nexit 0\n" {
		t.Error("未传 --force 不应覆盖已有钩子")
	}
	got = runInit(t, repo.Root, InitOptions{Hooks: true, Force: true})
	data, _ := os.ReadFile(hook)
	if !strings.Contains(string(data), "exdevai hook pre-commit") || !strings.Contains(got, "[OK] 已覆盖: .githooks/pre-commit") {
		t.Errorf("--force 应覆盖钩子:\n%s\n%s", data, got)
	}
	if info, _ := os.Stat(hook); info.Mode().Perm()&0o755 != 0o755 {
		t.Errorf("--force 覆盖后钩子权限 = %v, 期望 0755", info.Mode().Perm())
	}
}

func TestInitActivateHooksNeedsGitRepo(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	if err := Init(root, InitOptions{ActivateHooks: true}, &out); err == nil {
		t.Error("非 Git 目录激活钩子应报错")
	}
	// 脚手架文件本身已生成，补上 git init 后可再次激活
	repo := &gitutiltest.Repo{Root: root, Env: []string{"GIT_CONFIG_NOSYSTEM=1"}}
	if out, code := repo.Run(t, "init", "-q"); code != 0 {
		t.Fatalf("git init 失败: %s", out)
	}
	runInit(t, root, InitOptions{ActivateHooks: true})
	if hp := repo.Git(t, "config", "--get", "core.hooksPath"); hp != ".githooks" {
		t.Errorf("core.hooksPath = %q", hp)
	}
}

// 内置模板自身必须合法：toml 可被解析器读取，工单模板可被 frontmatter 解析。
func TestEmbeddedTemplatesAreValid(t *testing.T) {
	cfg, err := config.Parse(TOML())
	if err != nil {
		t.Fatalf("内置 exdevai.toml 解析失败: %v", err)
	}
	if got := strings.Join(cfg.TargetNames(), ","); got != "go,docs" {
		t.Errorf("内置 targets = %q", got)
	}
	tk, err := frontmatter.ReadTicket(HandoffTemplate())
	if err != nil || len(tk.Missing()) != 0 || !tk.HasHeading("ORDER") || !tk.HasHeading("RECEIPT") {
		t.Fatalf("内置工单模板不合法: (%+v, %v)", tk, err)
	}
	for name, data := range map[string][]byte{
		"exdevai.toml": TOML(), ".gitattributes": Gitattributes(), "handoffs/README.md": HandoffREADME(),
		"handoffs/TEMPLATE.md": HandoffTemplate(), "pre-commit": PreCommit(), "pre-push": PrePush(),
	} {
		if len(data) == 0 {
			t.Errorf("内置模板 %s 为空", name)
		}
		if bytes.Contains(data, []byte("\r")) {
			t.Errorf("内置模板 %s 含 CR，应统一 LF", name)
		}
	}
	if !bytes.HasPrefix(PreCommit(), []byte("#!/bin/sh\n")) || !bytes.Contains(PreCommit(), []byte(`exec exdevai hook pre-commit "$@"`)) {
		t.Errorf("pre-commit 脚本不符:\n%s", PreCommit())
	}
	if !bytes.Contains(PrePush(), []byte("exec exdevai hook pre-push")) {
		t.Errorf("pre-push 脚本不符:\n%s", PrePush())
	}
	if !bytes.Contains(Gitattributes(), []byte("* text=auto eol=lf")) || !bytes.Contains(Gitattributes(), []byte("*.cmd text eol=crlf")) {
		t.Errorf(".gitattributes 模板不符:\n%s", Gitattributes())
	}
}

func TestInitFailsWhenPathIsDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "exdevai.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Init(root, InitOptions{Force: true}, &out); err == nil {
		t.Error("脚手架路径被目录占用时应报错")
	}
}
