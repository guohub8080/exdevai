package templates

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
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
		if runtime.GOOS != "windows" { // Windows 上可写文件恒报 0666，没有 Unix 权限位
			if info, _ := os.Stat(filepath.Join(root, ".gitignore")); info.Mode().Perm() != 0o600 {
				t.Errorf("%s: 追加规则不应改动 .gitignore 权限: %v", name, info.Mode().Perm())
			}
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

// 内置 AGENTS.md 骨架：不超过 45 行、LF 行尾，覆盖核心红线、工单协议与 exdevai 各入口。
func TestAgentsMDTemplate(t *testing.T) {
	data := AgentsMD()
	text := string(data)
	n := bytes.Count(data, []byte("\n"))
	if n == 0 || n > 45 || n != len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) {
		t.Errorf("AGENTS.md 骨架行数超限（≤ 45）或末尾缺少换行: %d 行\n%s", n, text)
	}
	if bytes.Contains(data, []byte("\r")) {
		t.Error("AGENTS.md 骨架应统一 LF 行尾")
	}
	for _, want := range []string{
		"严禁 `git push`", "`git add -A`", "dev_temp/", "writable_paths",
		"`handoffs/` 工单区", "`ORDER`", "`RECEIPT`",
		"exdevai handoff status", "exdevai check", "exdevai scope", "exdevai verify",
		"exdevai knowledgebase index", "exdevai knowledgebase search", "exdevai knowledgebase add",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("AGENTS.md 骨架应包含 %q:\n%s", want, text)
		}
	}
	// 骨架必须落在 check 的尺寸上限内：既满足根 AGENTS.md 的上限（180 行 / 16384 字节），
	// 也满足本仓库把它当作子目录 AGENTS.md 时的子目录上限（100 行 / 8192 字节）
	if size := len(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))); n > 100 || size > 8192 {
		t.Errorf("AGENTS.md 骨架超出子目录上限: %d 行 / %d 字节", n, size)
	}
}

// --skill：把内置 SKILL.md 随仓写入 .agents/skills/exdevai/；已存在时跳过，--force 才覆盖。
func TestInitSkill(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, filepath.FromSlash(SkillRel))
	if got := runInit(t, root, InitOptions{}); strings.Contains(got, SkillRel) {
		t.Errorf("未传 --skill 不应写入项目级 Skill:\n%s", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("未传 --skill 不应创建 %s: %v", SkillRel, err)
	}

	got := runInit(t, root, InitOptions{Skill: true})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("应创建 %s: %v", SkillRel, err)
	}
	if !bytes.Equal(data, SkillMD()) {
		t.Error("项目级 Skill 应与内置 SKILL.md 逐字节一致")
	}
	if !strings.Contains(got, "[OK] 已创建: "+SkillRel+"\n") {
		t.Errorf("输出不符:\n%s", got)
	}

	// 幂等：项目里已经定制过的 Skill 不被覆盖
	custom := []byte("# 项目自己改过的 Skill\n")
	if err := os.WriteFile(path, custom, 0o644); err != nil {
		t.Fatal(err)
	}
	got = runInit(t, root, InitOptions{Skill: true})
	if !strings.Contains(got, "[INFO] 已存在，跳过: "+SkillRel+"\n") {
		t.Errorf("已存在的 Skill 应跳过:\n%s", got)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, custom) {
		t.Error("未传 --force 时不应覆盖已有的项目级 Skill")
	}
	got = runInit(t, root, InitOptions{Skill: true, Force: true})
	if !strings.Contains(got, "[OK] 已覆盖: "+SkillRel+"\n") {
		t.Errorf("--force 应覆盖:\n%s", got)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, SkillMD()) {
		t.Error("--force 后应与内置内容一致")
	}
}

// --agents：在仓库根生成极简 AGENTS.md 骨架；老项目已有的宪法绝不覆盖，--force 才覆盖。
func TestInitAgents(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, AgentsFile)
	runInit(t, root, InitOptions{})
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("未传 --agents 不应生成 AGENTS.md: %v", err)
	}

	got := runInit(t, root, InitOptions{Agents: true})
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, AgentsMD()) {
		t.Fatalf("--agents 应生成内置骨架: %v", err)
	}
	if !strings.Contains(got, "[OK] 已创建: "+AgentsFile+"\n") {
		t.Errorf("输出不符:\n%s", got)
	}

	// 老项目宪法：跳过且一字不改
	const constitution = "# 老项目的宪法\n\n这里是不可以被脚手架覆盖的内容。\n"
	if err := os.WriteFile(path, []byte(constitution), 0o644); err != nil {
		t.Fatal(err)
	}
	got = runInit(t, root, InitOptions{Agents: true, Skill: true})
	if !strings.Contains(got, "[INFO] 已存在，跳过: "+AgentsFile+"\n") || strings.Contains(got, "已覆盖") {
		t.Errorf("已有的 AGENTS.md 必须跳过而不是覆盖:\n%s", got)
	}
	if data, _ := os.ReadFile(path); string(data) != constitution {
		t.Error("未传 --force 时老项目的 AGENTS.md 被改写了")
	}
	got = runInit(t, root, InitOptions{Agents: true, Force: true})
	if !strings.Contains(got, "[OK] 已覆盖: "+AgentsFile+"\n") {
		t.Errorf("--force 应覆盖 AGENTS.md:\n%s", got)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, AgentsMD()) {
		t.Error("--force 后应与内置骨架一致")
	}
}

// 内置 spec/README.md 骨架：不超过 30 行、LF 行尾，明确 spec/ 与 AGENTS.md、docs/、handoffs/ 的边界。
func TestSpecREADMETemplate(t *testing.T) {
	data := SpecREADME()
	text := string(data)
	n := bytes.Count(data, []byte("\n"))
	if n == 0 || n > 30 || n != len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) {
		t.Errorf("spec/README.md 骨架行数超限（≤ 30）或末尾缺少换行: %d 行\n%s", n, text)
	}
	if bytes.Contains(data, []byte("\r")) {
		t.Error("spec/README.md 骨架应统一 LF 行尾")
	}
	for _, want := range []string{"AGENTS.md", "spec/", "docs/", "handoffs/", "只读", "RECEIPT"} {
		if !strings.Contains(text, want) {
			t.Errorf("spec/README.md 骨架应包含 %q:\n%s", want, text)
		}
	}
}

// --spec：生成极简 spec/README.md 骨架；已有文档绝不覆盖，--force 才覆盖。
func TestInitSpec(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, filepath.FromSlash(SpecRel))
	runInit(t, root, InitOptions{})
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("未传 --spec 不应生成 spec/README.md: %v", err)
	}

	got := runInit(t, root, InitOptions{Spec: true})
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, SpecREADME()) {
		t.Fatalf("--spec 应生成内置骨架: %v", err)
	}
	if !strings.Contains(got, "[OK] 已创建: "+SpecRel+"\n") {
		t.Errorf("输出不符:\n%s", got)
	}

	const existing = "# 已有规格\n\n不可被覆盖。\n"
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	got = runInit(t, root, InitOptions{Spec: true})
	if !strings.Contains(got, "[INFO] 已存在，跳过: "+SpecRel+"\n") || strings.Contains(got, "已覆盖") {
		t.Errorf("已有的 spec/README.md 必须跳过而不是覆盖:\n%s", got)
	}
	if data, _ := os.ReadFile(path); string(data) != existing {
		t.Error("未传 --force 时已有的 spec/README.md 被改写了")
	}
	got = runInit(t, root, InitOptions{Spec: true, Force: true})
	if !strings.Contains(got, "[OK] 已覆盖: "+SpecRel+"\n") {
		t.Errorf("--force 应覆盖 spec/README.md:\n%s", got)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, SpecREADME()) {
		t.Error("--force 后应与内置骨架一致")
	}
}

// --skill / --agents 只落文件：不生成钩子，也不改动 git config（激活钩子必须显式 --activate-hooks）。
func TestInitSkillAgentsDoNotTouchGitConfig(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	runInit(t, repo.Root, InitOptions{Skill: true, Agents: true})
	if _, err := os.Stat(filepath.Join(repo.Root, ".githooks")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("--skill/--agents 不应生成 Git Hooks: %v", err)
	}
	if out, code := repo.Run(t, "config", "--get", "core.hooksPath"); code == 0 {
		t.Errorf("--skill/--agents 不应改动 git config，core.hooksPath = %q", out)
	}
	// 与 --all 等价的集合同时开启：钩子、项目级 Skill、AGENTS.md 与 spec/README.md 骨架齐备，git config 仍不动
	runInit(t, repo.Root, InitOptions{Hooks: true, Skill: true, Agents: true, Spec: true})
	for _, rel := range []string{".githooks/pre-commit", ".githooks/pre-push", SkillRel, AgentsFile, SpecRel} {
		if _, err := os.Stat(filepath.Join(repo.Root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("应生成 %s: %v", rel, err)
		}
	}
	if out, code := repo.Run(t, "config", "--get", "core.hooksPath"); code == 0 {
		t.Errorf("未传 --activate-hooks 时不应改动 git config，core.hooksPath = %q", out)
	}
}

func TestInitPresetTS(t *testing.T) {
	root := t.TempDir()
	got := runInit(t, root, InitOptions{Preset: PresetTS})
	for _, rel := range []string{"eslint.config.js", "exdevai.toml"} {
		if !strings.Contains(got, "[OK] 已创建: "+rel) {
			t.Errorf("输出应含已创建 %s:\n%s", rel, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "exdevai.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(data)
	if err != nil {
		t.Fatalf("预设生成的 exdevai.toml 解析失败: %v\n%s", err, data)
	}
	wantRules := []string{
		"git-lf", "no-tracked-bin", "no-tmp-hardcode",
		"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
		"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
		"ts-path-stdlib",
	}
	if !reflect.DeepEqual(cfg.Guards.Rules, wantRules) {
		t.Errorf("Guards.Rules = %v, 期望 %v", cfg.Guards.Rules, wantRules)
	}
	if got := strings.Join(cfg.TargetNames(), ","); got != "docs,ts" {
		t.Errorf("targets = %q, 期望 docs,ts（不应夹带无关的 go 目标）", got)
	}
	tgt, _ := cfg.Target("ts")
	if len(tgt.Steps) != 2 || tgt.Steps[0].Cmd != "npx eslint ." || tgt.Steps[1].Cmd != "npx tsc --noEmit" {
		t.Errorf("[verify.ts] steps = %+v", tgt.Steps)
	}
	eslint, _ := os.ReadFile(filepath.Join(root, "eslint.config.js"))
	for _, want := range []string{
		"naming-convention", `"max-params": ["error", 1]`, "no-restricted-imports", "no-restricted-syntax", "es-toolkit",
		"AssignmentExpression[right.type='Identifier'][right.name='undefined']",
		"VariableDeclarator[init.type='Identifier'][init.name='undefined']",
		"PropertyDefinition[value.type='Identifier'][value.name='undefined']",
		"AssignmentPattern[right.type='Identifier'][right.name='undefined']",
	} {
		if !strings.Contains(string(eslint), want) {
			t.Errorf("eslint.config.js 缺少 %q", want)
		}
	}
	// 回归守卫：esquery 把缺失属性 stringify 为 'undefined'，绝不允许出现无 type='Identifier' 守卫的 [*.name='undefined']
	for _, bad := range []string{
		"AssignmentExpression[right.name='undefined']",
		"VariableDeclarator[init.name='undefined']",
		"PropertyDefinition[value.name='undefined']",
		"AssignmentPattern[right.name='undefined']",
	} {
		if strings.Contains(string(eslint), bad) {
			t.Errorf("eslint.config.js 不得包含会触发 esquery 误报的选择器 %q", bad)
		}
	}
	if bytes.Contains(eslint, []byte("\r")) {
		t.Error("eslint.config.js 应为 LF")
	}
}

func TestInitPresetTSPkg(t *testing.T) {
	root := t.TempDir()
	got := runInit(t, root, InitOptions{Preset: PresetTSPkg})
	for _, rel := range []string{"eslint.config.js", "exdevai.toml"} {
		if !strings.Contains(got, "[OK] 已创建: "+rel) {
			t.Errorf("输出应含已创建 %s:\n%s", rel, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "exdevai.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(data)
	if err != nil {
		t.Fatalf("ts-pkg 生成的 exdevai.toml 解析失败: %v\n%s", err, data)
	}
	wantRules := []string{
		"git-lf", "no-tracked-bin", "no-tmp-hardcode",
		"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
		"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
		"ts-path-stdlib", "ts-pkg-verdaccio",
	}
	if !reflect.DeepEqual(cfg.Guards.Rules, wantRules) {
		t.Errorf("ts-pkg Guards.Rules = %v, 期望 %v", cfg.Guards.Rules, wantRules)
	}
	if wantConv := []string{"ts-pkg", "verdaccio-local"}; !reflect.DeepEqual(cfg.Project.Conventions, wantConv) {
		t.Errorf("ts-pkg Project.Conventions = %v, 期望 %v", cfg.Project.Conventions, wantConv)
	}
	if got := strings.Join(cfg.TargetNames(), ","); got != "docs,ts,pack" {
		t.Errorf("ts-pkg targets = %q, 期望 docs,ts,pack", got)
	}
	packTgt, ok := cfg.Target("pack")
	if !ok || len(packTgt.Steps) != 1 || packTgt.Steps[0].Cmd != "npm pack --dry-run" {
		t.Errorf("[verify.pack] steps = %+v", packTgt.Steps)
	}
	if !strings.Contains(string(data), "http://localhost:4873") {
		t.Errorf("ts-pkg exdevai.toml 应提示本地 Verdaccio 地址:\n%s", data)
	}
}

func TestInitPresetMulti(t *testing.T) {
	// 1) Tauri 常见组合：rust,ts
	root := t.TempDir()
	runInit(t, root, InitOptions{Preset: "rust,ts"})
	data, err := os.ReadFile(filepath.Join(root, "exdevai.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(data)
	if err != nil {
		t.Fatalf("rust,ts 生成的 exdevai.toml 解析失败: %v\n%s", err, data)
	}
	if got := strings.Join(cfg.TargetNames(), ","); got != "docs,rust,ts" {
		t.Errorf("rust,ts targets = %q", got)
	}
	wantRustTS := []string{
		"git-lf", "no-tracked-bin", "no-tmp-hardcode", "rust-no-unwrap", "rust-path-stdlib", "rust-sccache-probe",
		"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
		"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
		"ts-path-stdlib",
	}
	if !reflect.DeepEqual(cfg.Guards.Rules, wantRustTS) {
		t.Errorf("rust,ts rules = %v, 期望 %v", cfg.Guards.Rules, wantRustTS)
	}
	if _, err := os.Stat(filepath.Join(root, "eslint.config.js")); err != nil {
		t.Errorf("含 ts 的组合应生成 eslint.config.js: %v", err)
	}

	// 2) go, py（带空白）：不应生成 eslint.config.js，保持声明顺序
	root2 := t.TempDir()
	runInit(t, root2, InitOptions{Preset: "go, py"})
	data2, err := os.ReadFile(filepath.Join(root2, "exdevai.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg2, err := config.Parse(data2)
	if err != nil {
		t.Fatalf("go,py 解析失败: %v\n%s", err, data2)
	}
	if got := strings.Join(cfg2.TargetNames(), ","); got != "docs,go,py" {
		t.Errorf("go,py targets = %q", got)
	}
	if want := []string{"git-lf", "no-tracked-bin", "no-tmp-hardcode", "go-path-stdlib", "py-utf8", "py-path-stdlib"}; !reflect.DeepEqual(cfg2.Guards.Rules, want) {
		t.Errorf("go,py rules = %v, 期望 %v", cfg2.Guards.Rules, want)
	}
	if _, err := os.Stat(filepath.Join(root2, "eslint.config.js")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("不含 ts 时不应生成 eslint.config.js: %v", err)
	}

	// 3) 全部四种语言同时组合：解析合法且顺序保留
	allTOML, err := TOMLForPreset("py,rust,go,ts")
	if err != nil {
		t.Fatalf("TOMLForPreset(all): %v", err)
	}
	cfgAll, err := config.Parse(allTOML)
	if err != nil {
		t.Fatalf("all preset TOML 解析失败: %v\n%s", err, allTOML)
	}
	if got := strings.Join(cfgAll.TargetNames(), ","); got != "docs,py,rust,go,ts" {
		t.Errorf("all targets = %q", got)
	}
}

func TestInitPresetNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "exdevai.toml"), []byte("[guards]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "eslint.config.js"), []byte("// mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := runInit(t, root, InitOptions{Preset: "rust,ts"})
	for _, want := range []string{
		"[INFO] 已存在，跳过: exdevai.toml",
		"[INFO] 已存在，跳过: eslint.config.js",
		"预设 rust,ts 未改动已有 exdevai.toml",
		"[verify.rust]",
		"[verify.ts]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("输出应含 %q:\n%s", want, got)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "eslint.config.js")); string(b) != "// mine\n" {
		t.Errorf("已存在的 eslint.config.js 不得被覆盖: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "exdevai.toml")); string(b) != "[guards]\n" {
		t.Errorf("已存在的 exdevai.toml 不得被改动: %q", b)
	}
}

func TestInitInvalidPresets(t *testing.T) {
	cases := map[string]struct {
		spec string
		want string
	}{
		"未知预设":        {"java", "未知预设"},
		"大小写敏感":       {"TS", "未知预设"},
		"重复预设":        {"ts,ts", "重复指定预设"},
		"尾部空项":        {"rust,", "含空项"},
		"首部空项":        {",ts", "含空项"},
		"纯空白":         {"   ", "含空项"},
		"混合含未知":       {"rust,cpp", "未知预设"},
		"ts与ts-pkg重叠": {"ts,ts-pkg", "已包含 ts"},
	}
	for name, tc := range cases {
		root := t.TempDir()
		var out bytes.Buffer
		err := Init(root, InitOptions{Preset: tc.spec}, &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s (%q): 期望错误含 %q，实际 %v", name, tc.spec, tc.want, err)
		}
		if _, statErr := os.Stat(filepath.Join(root, "exdevai.toml")); statErr == nil {
			t.Errorf("%s (%q): 非法预设不应写入任何文件", name, tc.spec)
		}
	}
}

func TestSyncNeverTouchesProjectOwnedFiles(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	// 初始化完整脚手架，并写上项目定制的 exdevai.toml / AGENTS.md / spec/README.md
	runInit(t, repo.Root, InitOptions{Hooks: true, Skill: true, Agents: true, Spec: true})
	const customTOML = "[guards]\nrules = [\"rust-no-unwrap\"]\n"
	const customAgents = "# 项目定制宪法\n"
	const customSpec = "# 项目定制规格\n"
	for rel, content := range map[string]string{
		"exdevai.toml":         customTOML,
		AgentsFile:             customAgents,
		SpecRel:                customSpec,
		SkillRel:               "# 旧版 Skill\n",
		".githooks/pre-commit": "#!/bin/sh\n# old\n",
		"handoffs/TEMPLATE.md": "old template\n",
		"handoffs/README.md":   "old readme\n",
	} {
		if err := os.WriteFile(filepath.Join(repo.Root, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1) 裸 exdevai sync：自动刷新所有已存在的托管文件，绝不碰 exdevai.toml / AGENTS.md / spec/
	var out bytes.Buffer
	if err := Sync(repo.Root, SyncOptions{}, &out); err != nil {
		t.Fatalf("Sync 失败: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, rel := range []string{"handoffs/README.md", "handoffs/TEMPLATE.md", SkillRel, ".githooks/pre-commit"} {
		if !strings.Contains(got, "[OK] 已同步: "+rel) {
			t.Errorf("Sync 应刷新 %s:\n%s", rel, got)
		}
	}
	if !strings.Contains(got, "[INFO] 已是最新，跳过: .githooks/pre-push") {
		t.Errorf("未漂移的 pre-push 应跳过:\n%s", got)
	}
	for rel, want := range map[string]string{
		"exdevai.toml": customTOML,
		AgentsFile:     customAgents,
		SpecRel:        customSpec,
	} {
		if b, _ := os.ReadFile(filepath.Join(repo.Root, filepath.FromSlash(rel))); string(b) != want {
			t.Errorf("Sync 绝不可改动 %s，实际: %q", rel, b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(repo.Root, filepath.FromSlash(SkillRel))); !bytes.Equal(b, SkillMD()) {
		t.Error("Sync 后 SKILL.md 应与内置一致")
	}

	// 2) 再次运行完全幂等
	out.Reset()
	if err := Sync(repo.Root, SyncOptions{}, &out); err != nil {
		t.Fatalf("二次 Sync 失败: %v", err)
	}
	if strings.Contains(out.String(), "[OK] 已同步:") {
		t.Errorf("全部已是最新时不应再改写文件:\n%s", out.String())
	}

	// 3) 空目录裸 sync 提示；显式 --all --activate-hooks 补齐并激活钩子
	emptyRepo := gitutiltest.NewRepo(t)
	out.Reset()
	if err := Sync(emptyRepo.Root, SyncOptions{}, &out); err != nil || !strings.Contains(out.String(), "未检测到已安装的托管脚手架") {
		t.Fatalf("空仓库裸 Sync = (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := Sync(emptyRepo.Root, SyncOptions{All: true, ActivateHooks: true}, &out); err != nil {
		t.Fatalf("Sync --all --activate-hooks 失败: %v\n%s", err, out.String())
	}
	if hp := emptyRepo.Git(t, "config", "--get", "core.hooksPath"); hp != ".githooks" {
		t.Errorf("core.hooksPath = %q", hp)
	}
	if _, err := os.Stat(filepath.Join(emptyRepo.Root, "exdevai.toml")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Sync 不应创建 exdevai.toml: %v", err)
	}
}

func TestInitSelectiveForcePreservesExistingTOML(t *testing.T) {
	root := t.TempDir()
	runInit(t, root, InitOptions{Hooks: true, Skill: true})
	const customTOML = "[guards]\nrules = [\"rust-no-unwrap\"]\n"
	if err := os.WriteFile(filepath.Join(root, "exdevai.toml"), []byte(customTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(SkillRel)), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 带选择性标志且未指定 --preset 的 --force 保护已有 exdevai.toml，仅刷新所选脚手架
	got := runInit(t, root, InitOptions{Hooks: true, Skill: true, Force: true})
	if !strings.Contains(got, "[INFO] 已保留现有配置: exdevai.toml") || !strings.Contains(got, "exdevai sync") {
		t.Errorf("应提示保留现有 exdevai.toml 并引导 exdevai sync:\n%s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "exdevai.toml")); string(b) != customTOML {
		t.Errorf("选择性 --force 不应覆盖已有 exdevai.toml，实际: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(SkillRel))); !bytes.Equal(b, SkillMD()) {
		t.Error("SKILL.md 应已被覆盖刷新")
	}
}

func TestPresetsIncrementalVerifyConfig(t *testing.T) {
	// 1) 默认内置 exdevai.toml 的 [verify.go]
	defCfg, err := config.Parse(TOML())
	if err != nil {
		t.Fatalf("默认 TOML() 解析失败: %v", err)
	}
	defGo, ok := defCfg.Target("go")
	if !ok || len(defGo.Steps) != 2 {
		t.Fatalf("默认 [verify.go] steps 不符: %+v", defGo)
	}
	if defGo.Steps[0].Cmd != "go vet ./..." || len(defGo.Steps[0].Inputs) == 0 {
		t.Errorf("默认 [verify.go] step 1 缺少 inputs: %+v", defGo.Steps[0])
	}
	if defGo.Steps[1].Cmd != "go test ./..." || defGo.Steps[1].FullCmd != "go test -count=1 ./..." || len(defGo.Steps[1].Inputs) == 0 {
		t.Errorf("默认 [verify.go] step 2 不符: %+v", defGo.Steps[1])
	}

	// 2) 全部语言预设生成的 TOML 均可被 config.Parse 解析且各语言默认步骤自带非空 Inputs
	cases := []struct {
		preset string
		target string
	}{
		{PresetGo, "go"},
		{PresetRust, "rust"},
		{PresetPy, "py"},
		{PresetTS, "ts"},
		{PresetTSPkg, "ts"},
	}
	for _, tc := range cases {
		raw, err := TOMLForPreset(tc.preset)
		if err != nil {
			t.Fatalf("TOMLForPreset(%q) 失败: %v", tc.preset, err)
		}
		cfg, err := config.Parse(raw)
		if err != nil {
			t.Fatalf("preset %q 生成的 TOML 解析失败: %v\n%s", tc.preset, err, raw)
		}
		tgt, ok := cfg.Target(tc.target)
		if !ok || len(tgt.Steps) == 0 {
			t.Fatalf("preset %q 缺少 [verify.%s] 步骤", tc.preset, tc.target)
		}
		for i, st := range tgt.Steps {
			if len(st.Inputs) == 0 {
				t.Errorf("preset %q [verify.%s] step %d (%s) 缺少非空 inputs", tc.preset, tc.target, i+1, st.Cmd)
			}
		}
		switch tc.preset {
		case PresetGo:
			if tgt.Steps[1].Cmd != "go test ./..." || tgt.Steps[1].FullCmd != "go test -count=1 ./..." {
				t.Errorf("go preset step 2 应含 full_cmd: %+v", tgt.Steps[1])
			}
		case PresetRust:
			if !strings.Contains(string(raw), "cargo nextest run") {
				t.Errorf("rust preset 应含 cargo-nextest 提示:\n%s", raw)
			}
		case PresetTS, PresetTSPkg:
			if !strings.Contains(string(raw), "npx vitest run --changed {{base_commit}} --passWithNoTests") {
				t.Errorf("%s preset 应含可取消注释的 Vitest 增量步骤模板:\n%s", tc.preset, raw)
			}
			// 取消 Vitest 注释行后也必须合法可解析
			uncommented := strings.Replace(string(raw), `  # { cmd = "npx vitest run"`, `  { cmd = "npx vitest run"`, 1)
			ucfg, err := config.Parse([]byte(uncommented))
			if err != nil {
				t.Fatalf("%s 取消 Vitest 注释后解析失败: %v\n%s", tc.preset, err, uncommented)
			}
			utgt, _ := ucfg.Target("ts")
			if len(utgt.Steps) != 3 || !strings.Contains(utgt.Steps[2].ChangedCmd, "{{base_commit}}") || len(utgt.Steps[2].Inputs) == 0 {
				t.Errorf("%s 取消注释后的 Vitest 步骤不符: %+v", tc.preset, utgt.Steps)
			}
		}
	}
}
