package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
	"github.com/guohub8080/exdevai/internal/templates"
)

// treeFiles 返回 root 下的全部文件（相对路径，POSIX 分隔符，已排序），跳过 .git；用于比对两套脚手架是否等价。
func treeFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	return files
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return data
}

// init --skill / --agents / --all：随仓写入项目级 Skill 与 AGENTS.md 骨架；
// 已有文件一律跳过（绝不覆盖老项目宪法），--force 才覆盖，--all 不隐含 --activate-hooks。
func TestInitSkillAgentsAllCLI(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	skillPath := filepath.Join(repo.Root, filepath.FromSlash(templates.SkillRel))
	agentsPath := filepath.Join(repo.Root, templates.AgentsFile)
	specPath := filepath.Join(repo.Root, filepath.FromSlash(templates.SpecRel))
	hooksDir := filepath.Join(repo.Root, ".githooks")

	// --skill：只多出项目级 Skill，内容与内置 SKILL.md 逐字节一致
	code, out, errOut := run("init", "--skill")
	if code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已创建: "+templates.SkillRel+"\n") {
		t.Fatalf("init --skill = (%d, %q, %q)", code, out, errOut)
	}
	if data := readFile(t, skillPath); !bytes.Equal(data, templates.SkillMD()) {
		t.Error("项目级 Skill 应与内置 SKILL.md 逐字节一致")
	}
	for _, path := range []string{agentsPath, specPath, hooksDir} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("--skill 不应生成 %s: %v", path, err)
		}
	}

	// --agents：生成 AGENTS.md 骨架，不生成 spec/ 与 Git Hooks
	code, out, errOut = run("init", "--agents")
	if code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已创建: "+templates.AgentsFile+"\n") {
		t.Fatalf("init --agents = (%d, %q, %q)", code, out, errOut)
	}
	if data := readFile(t, agentsPath); !bytes.Equal(data, templates.AgentsMD()) {
		t.Error("AGENTS.md 骨架应与内置模板逐字节一致")
	}
	for _, path := range []string{specPath, hooksDir} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("--agents 不应生成 %s: %v", path, err)
		}
	}

	// --spec：生成 spec/README.md 骨架，不生成 Git Hooks
	code, out, errOut = run("init", "--spec")
	if code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已创建: "+templates.SpecRel+"\n") {
		t.Fatalf("init --spec = (%d, %q, %q)", code, out, errOut)
	}
	if data := readFile(t, specPath); !bytes.Equal(data, templates.SpecREADME()) {
		t.Error("spec/README.md 骨架应与内置模板逐字节一致")
	}
	if _, err := os.Stat(hooksDir); !os.IsNotExist(err) {
		t.Errorf("--spec 不应生成 Git Hooks: %v", err)
	}

	// --all：在已初始化的仓库上重跑，已有文件一律跳过且一字不改，只补齐缺失的钩子
	const constitution = "# 老项目的宪法\n"
	const existingSpec = "# 老项目的技术规格\n"
	if err := os.WriteFile(agentsPath, []byte(constitution), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specPath, []byte(existingSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = run("init", "--all")
	for _, want := range []string{
		"[INFO] 已存在，跳过: " + templates.AgentsFile + "\n",
		"[INFO] 已存在，跳过: " + templates.SpecRel + "\n",
		"[INFO] 已存在，跳过: " + templates.SkillRel + "\n",
		"[OK] 已创建: .githooks/pre-commit\n", "[OK] 已创建: .githooks/pre-push\n",
	} {
		if code != 0 || errOut != "" || !strings.Contains(out, want) {
			t.Errorf("init --all 输出缺少 %q: (%d, %q, %q)", want, code, out, errOut)
		}
	}
	if data := readFile(t, agentsPath); string(data) != constitution {
		t.Errorf("--all 不得覆盖已有的 AGENTS.md: %q", data)
	}
	if data := readFile(t, specPath); string(data) != existingSpec {
		t.Errorf("--all 不得覆盖已有的 spec/README.md: %q", data)
	}
	if hooksPath, rc := repo.Run(t, "config", "--get", "core.hooksPath"); rc == 0 {
		t.Errorf("--all 不应改动 git config，core.hooksPath = %q", hooksPath)
	}

	// --force：显式要求时才覆盖
	code, out, errOut = run("init", "--all", "--force")
	if code != 0 || errOut != "" ||
		!strings.Contains(out, "[OK] 已覆盖: "+templates.AgentsFile+"\n") ||
		!strings.Contains(out, "[OK] 已覆盖: "+templates.SpecRel+"\n") ||
		!strings.Contains(out, "[OK] 已覆盖: "+templates.SkillRel+"\n") {
		t.Errorf("init --all --force = (%d, %q, %q)", code, out, errOut)
	}
	if data := readFile(t, agentsPath); !bytes.Equal(data, templates.AgentsMD()) {
		t.Error("--force 后 AGENTS.md 应为内置骨架")
	}
	if data := readFile(t, specPath); !bytes.Equal(data, templates.SpecREADME()) {
		t.Error("--force 后 spec/README.md 应为内置骨架")
	}

	// 用法错误一律 exit 2
	for name, args := range map[string][]string{
		"布尔选项带值": {"init", "--all=yes"},
		"未知选项":   {"init", "--skills"},
		"位置参数":   {"init", "--all", "x"},
	} {
		code, out, errOut := run(args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai init")
	}
}

// --all 与 --hooks --skill --agents --spec 生成的文件集合完全一致；--all 本身不激活钩子，
// 叠加 --activate-hooks 才写入 git config。
func TestInitAllEquivalentToHooksSkillAgentsCLI(t *testing.T) {
	all := gitutiltest.NewRepo(t)
	explicit := gitutiltest.NewRepo(t)
	if code, _, errOut := execCLI("", "--root", all.Root, "init", "--all"); code != 0 {
		t.Fatalf("init --all = (%d, %q)", code, errOut)
	}
	if code, _, errOut := execCLI("", "--root", explicit.Root, "init", "--hooks", "--skill", "--agents", "--spec"); code != 0 {
		t.Fatalf("init --hooks --skill --agents --spec = (%d, %q)", code, errOut)
	}
	want := []string{
		".gitattributes", ".gitignore", "exdevai.toml",
		"handoffs/README.md", "handoffs/TEMPLATE.md", "handoffs/active/.gitkeep", "handoffs/archive/.gitkeep",
		".githooks/pre-commit", ".githooks/pre-push", templates.SkillRel, templates.AgentsFile, templates.SpecRel,
	}
	sort.Strings(want)
	for name, repo := range map[string]*gitutiltest.Repo{"--all": all, "--hooks --skill --agents --spec": explicit} {
		if got := treeFiles(t, repo.Root); !reflect.DeepEqual(got, want) {
			t.Errorf("init %s 生成的文件集合不符:\n实际: %v\n期望: %v", name, got, want)
		}
	}
	if hooksPath, rc := all.Run(t, "config", "--get", "core.hooksPath"); rc == 0 {
		t.Errorf("--all 不应激活 Git Hooks，core.hooksPath = %q", hooksPath)
	}
	code, out, errOut := execCLI("", "--root", all.Root, "init", "--all", "--activate-hooks")
	if code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已激活 Git Hooks: git config core.hooksPath .githooks\n") {
		t.Errorf("init --all --activate-hooks = (%d, %q, %q)", code, out, errOut)
	}
	if hooksPath := all.Git(t, "config", "--get", "core.hooksPath"); hooksPath != ".githooks" {
		t.Errorf("core.hooksPath = %q", hooksPath)
	}
}

// 用 init --all 接入的仓库，exdevai check 必须 100% 通过：生成的 AGENTS.md 骨架是合法的根宪法，
// 脚手架入库前后都全绿。
func TestInitAllThenCheckPassesCLI(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	if code, _, errOut := run("init", "--all"); code != 0 {
		t.Fatalf("init --all = (%d, %q)", code, errOut)
	}

	// 骨架的尺寸明细应出现在第 4 项里（行数按 wc -l 语义，字节为 LF 规范化后的 UTF-8 字节数）
	skeleton := templates.AgentsMD()
	sizeLine := fmt.Sprintf("[INFO] AGENTS.md: 行数 %d/180，LF 字节 %d/16384\n", bytes.Count(skeleton, []byte("\n")), len(skeleton))
	for _, phase := range []string{"脚手架入库前", "脚手架入库后"} {
		if phase == "脚手架入库后" {
			repo.Git(t, "add", "--", ".")
			repo.Git(t, "commit", "-q", "-m", "scaffold")
		}
		code, out, errOut := run("check")
		if code != 0 || errOut != "" || !strings.Contains(out, "[OK] exdevai check 通过 (5/5)") {
			t.Fatalf("%s check 应通过: (%d, %q, %q)", phase, code, out, errOut)
		}
		for i := 1; i <= 5; i++ {
			if !strings.Contains(out, fmt.Sprintf("[OK] [%d/5]", i)) {
				t.Errorf("%s: 缺少第 %d 项 OK 汇总:\n%s", phase, i, out)
			}
		}
		if !strings.Contains(out, sizeLine) {
			t.Errorf("%s: 应打印骨架的尺寸明细 %q:\n%s", phase, sizeLine, out)
		}
	}
}

// 帮助文本同步 init / handoff / upgrade / verify 的新选项，版本号为 0.5.6。
func TestHelpMentionsInitOptionsAndVersion(t *testing.T) {
	if Version != "0.5.6" {
		t.Errorf("Version = %q, 期望 0.5.6", Version)
	}
	code, out, errOut := execCLI("", "init", "-h")
	if code != 0 || errOut != "" {
		t.Fatalf("init -h = (%d, %q, %q)", code, out, errOut)
	}
	for _, want := range []string{"--hooks", "--activate-hooks", "--skill", "--agents", "--spec", "--all", "--force"} {
		if !strings.Contains(out, want) {
			t.Errorf("init 用法应包含 %q: %q", want, out)
		}
	}
	code, out, errOut = execCLI("", "verify", "-h")
	if code != 0 || errOut != "" {
		t.Fatalf("verify -h = (%d, %q, %q)", code, out, errOut)
	}
	for _, want := range []string{"--full", "EXDEVAI_VERIFY_FULL", "--dir"} {
		if !strings.Contains(out, want) {
			t.Errorf("verify 用法应包含 %q: %q", want, out)
		}
	}
	code, out, errOut = execCLI("", "handoff", "-h")
	if code != 0 || errOut != "" {
		t.Fatalf("handoff -h = (%d, %q, %q)", code, out, errOut)
	}
	for _, want := range []string{"claim <id-or-path>", "--worktree", "--branch", "--commit", "doctor", "abort", "next", "--unlock-dependents", "--json"} {
		if !strings.Contains(out, want) {
			t.Errorf("handoff 用法应包含 %q: %q", want, out)
		}
	}
	code, out, errOut = execCLI("", "upgrade", "-h")
	if code != 0 || errOut != "" {
		t.Fatalf("upgrade -h = (%d, %q, %q)", code, out, errOut)
	}
	for _, want := range []string{"--check", "--force", "--repo", "--proxy", "--no-proxy"} {
		if !strings.Contains(out, want) {
			t.Errorf("upgrade 用法应包含 %q: %q", want, out)
		}
	}
	// --no-proxy 与 --proxy <url> 冲突报 exit 2
	code, _, errOut = execCLI("", "upgrade", "--no-proxy", "--proxy", "http://127.0.0.1:7897")
	if code != 2 || !strings.Contains(errOut, "不可同时指定") {
		t.Errorf("upgrade 代理冲突应报 exit 2: (%d, %q)", code, errOut)
	}
	_, out, _ = execCLI("", "--help")
	for _, want := range []string{
		"--all 等价于 --hooks --skill --agents --spec", "激活钩子仍需显式 --activate-hooks",
		"--agents 生成极简 AGENTS.md 骨架", "--spec 生成极简 spec/README.md 规格骨架",
		"claim <id-or-path>", "exdevai_ticket", "doctor", "abort", "--unlock-dependents",
		"EXDEVAI_PROXY", "--no-proxy",
		"verify <target> [--full]", "EXDEVAI_VERIFY_FULL", "EXDEVAI_BASE_COMMIT", "EXDEVAI_VERIFY_CACHE_DIR",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("总帮助应说明 %q:\n%s", want, out)
		}
	}
}

func TestVerifyFullAndCacheCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("步骤命令按 POSIX shell 语法编写")
	}
	repo := gitutiltest.NewRepo(t)
	logFile := filepath.Join(t.TempDir(), "cli-verify.log")
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, "main.go", "package main\nfunc main() {}\n")
	repo.Write(t, "exdevai.toml", fmt.Sprintf(`
[verify.go]
steps = [
  { cmd = "echo CMD >> '%s'", full_cmd = "echo FULL >> '%s'", inputs = ["**/*.go"] },
]
`, logFile, logFile))
	repo.Commit(t, "init", ".gitignore", "main.go", "exdevai.toml")

	// 1) 首跑执行 cmd
	code, out, errOut := execCLI("", "--root", repo.Root, "verify", "go")
	if code != 0 || errOut != "" || strings.Contains(out, "CACHED") || !strings.Contains(out, "==> [1] OK (") {
		t.Fatalf("首跑 verify go = (%d, %q, %q)", code, out, errOut)
	}
	// 2) 二次跑命中 CACHED
	code, out, errOut = execCLI("", "--root", repo.Root, "verify", "go")
	if code != 0 || errOut != "" || !strings.Contains(out, "] CACHED (") {
		t.Fatalf("二次 verify go 应命中 CACHED: (%d, %q, %q)", code, out, errOut)
	}
	// 3) --full 强制重跑 full_cmd
	code, out, errOut = execCLI("", "--root", repo.Root, "verify", "go", "--full")
	if code != 0 || errOut != "" || strings.Contains(out, "CACHED") || !strings.Contains(out, "echo FULL >>") {
		t.Fatalf("verify go --full = (%d, %q, %q)", code, out, errOut)
	}
	if data := strings.TrimSpace(string(readFile(t, logFile))); data != "CMD\nFULL" {
		t.Errorf("CLI 执行日志 = %q, 期望 %q", data, "CMD\nFULL")
	}
	// 4) --full 为布尔选项，带值报 exit 2
	code, out, errOut = execCLI("", "--root", repo.Root, "verify", "go", "--full=1")
	expectUsage(t, "verify --full 带值", code, out, errOut, "用法: exdevai verify")
}
