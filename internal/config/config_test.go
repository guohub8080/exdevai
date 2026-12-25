package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guohub8080/exdevai/internal/rules"
)

const fullTOML = `# exdevai 配置
[agents]
root_max_lines = 200 # 行内注释
root_max_bytes = 20000
sub_max_lines = 120
sub_max_bytes = 9000
skip_dirs = [
  "node_modules",
  'dev_temp',   # 单引号
  "target",
]

[guards]
require_dev_temp_ignore = false
block_ai_push = true
block_tmp_paths = false
rules = ["git-lf", "py-utf8"]

[verify.go]
steps = [
  { cmd = "go vet ./...", dir = "" },
  { cmd = "go test -count=1 ./...", dir = "sub" },
  { cmd = 'echo "引号" 与 # 井号', dir = '' },
  { cmd = "go build ./..." },
]

[verify.docs]
steps = [
  { cmd = "exdevai check" },
]

[verify.empty]
steps = []
`

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Agents.RootMaxLines != 180 || cfg.Agents.RootMaxBytes != 16384 ||
		cfg.Agents.SubMaxLines != 100 || cfg.Agents.SubMaxBytes != 8192 {
		t.Errorf("agents 默认值不符: %+v", cfg.Agents)
	}
	for _, d := range []string{"node_modules", "dev_temp", "target", "dist", "dist-playground", ".git", "__pycache__", ".venv", "vendor"} {
		if !cfg.Agents.Skip(d) {
			t.Errorf("skip_dirs 默认应含 %q", d)
		}
	}
	if cfg.Agents.Skip("src") {
		t.Error("src 不应在 skip_dirs 中")
	}
	if !cfg.Guards.RequireDevTempIgnore || !cfg.Guards.BlockAIPush || !cfg.Guards.BlockTmpPaths {
		t.Errorf("guards 默认值不符: %+v", cfg.Guards)
	}
	if len(cfg.Targets) != 0 {
		t.Errorf("默认不应有 verify targets: %+v", cfg.Targets)
	}
	if cfg.Guards.Rules != nil {
		t.Errorf("guards.rules 默认应为空（不启用任何内置规则）: %q", cfg.Guards.Rules)
	}
}

func TestParseGuardsRules(t *testing.T) {
	// 省略、空数组与仅注释 = 不启用任何规则
	for name, src := range map[string]string{
		"省略":    "[guards]\nblock_ai_push = false\n",
		"空数组":   "[guards]\nrules = []\n",
		"跨行空数组": "[guards]\nrules = [\n]\n",
		"只有注释行": "[guards]\n# rules = [\"git-lf\"]\n",
	} {
		cfg, err := Parse([]byte(src))
		if err != nil {
			t.Fatalf("%s: Parse 报错: %v", name, err)
		}
		if cfg.Guards.Rules != nil {
			t.Errorf("%s: rules 应为空, 实际 %q", name, cfg.Guards.Rules)
		}
	}
	// 勾选顺序原样保留（check 按该顺序输出），其余 guards 键不受影响
	cfg, err := Parse([]byte("[guards]\nrules = [\n  'py-utf8',\n  \"git-lf\",   # 尾逗号与行内注释\n]\n"))
	if err != nil {
		t.Fatalf("Parse 报错: %v", err)
	}
	if want := []string{"py-utf8", "git-lf"}; !reflect.DeepEqual(cfg.Guards.Rules, want) {
		t.Errorf("rules = %q, 期望 %q", cfg.Guards.Rules, want)
	}
	if !cfg.Guards.RequireDevTempIgnore || !cfg.Guards.BlockAIPush || !cfg.Guards.BlockTmpPaths {
		t.Errorf("未写的 guards 键应保持默认值: %+v", cfg.Guards)
	}
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("配置缺失应回落默认值，却报错: %v", err)
	}
	if !reflect.DeepEqual(*cfg, Default()) {
		t.Errorf("缺失文件应得到默认值: %+v", *cfg)
	}
}

func TestParseFull(t *testing.T) {
	cfg, err := Parse([]byte(fullTOML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Agents.RootMaxLines != 200 || cfg.Agents.RootMaxBytes != 20000 ||
		cfg.Agents.SubMaxLines != 120 || cfg.Agents.SubMaxBytes != 9000 {
		t.Errorf("agents 解析不符: %+v", cfg.Agents)
	}
	if got := strings.Join(cfg.Agents.SkipDirs, ","); got != "node_modules,dev_temp,target" {
		t.Errorf("skip_dirs = %q", got)
	}
	if cfg.Guards.RequireDevTempIgnore || !cfg.Guards.BlockAIPush || cfg.Guards.BlockTmpPaths {
		t.Errorf("guards 解析不符: %+v", cfg.Guards)
	}
	if got := strings.Join(cfg.TargetNames(), ","); got != "go,docs,empty" {
		t.Fatalf("targets = %q（应保持定义顺序）", got)
	}
	goTarget, ok := cfg.Target("go")
	if !ok || len(goTarget.Steps) != 4 {
		t.Fatalf("verify.go 解析不符: %+v", goTarget)
	}
	want := []Step{
		{Cmd: "go vet ./...", Dir: ""},
		{Cmd: "go test -count=1 ./...", Dir: "sub"},
		{Cmd: `echo "引号" 与 # 井号`, Dir: ""},
		{Cmd: "go build ./...", Dir: ""},
	}
	for i, w := range want {
		if !reflect.DeepEqual(goTarget.Steps[i], w) {
			t.Errorf("steps[%d] = %+v, 期望 %+v", i, goTarget.Steps[i], w)
		}
	}
	if docs, _ := cfg.Target("docs"); len(docs.Steps) != 1 || docs.Steps[0].Cmd != "exdevai check" {
		t.Errorf("verify.docs 解析不符: %+v", docs)
	}
	if empty, _ := cfg.Target("empty"); len(empty.Steps) != 0 {
		t.Errorf("空 steps 应解析为空: %+v", empty)
	}
	if _, ok := cfg.Target("nope"); ok {
		t.Error("未定义的 target 不应被找到")
	}
}

func TestParsePartialMergesDefaults(t *testing.T) {
	cfg, err := Parse([]byte("[agents]\nroot_max_lines = 50\n\n[guards]\nblock_ai_push = false\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	def := Default()
	if cfg.Agents.RootMaxLines != 50 {
		t.Errorf("root_max_lines = %d, 期望 50", cfg.Agents.RootMaxLines)
	}
	if cfg.Agents.RootMaxBytes != def.Agents.RootMaxBytes || cfg.Agents.SubMaxLines != def.Agents.SubMaxLines ||
		cfg.Agents.SubMaxBytes != def.Agents.SubMaxBytes {
		t.Errorf("未写的键应保持默认: %+v", cfg.Agents)
	}
	if len(cfg.Agents.SkipDirs) != len(def.Agents.SkipDirs) {
		t.Errorf("skip_dirs 应保持默认: %v", cfg.Agents.SkipDirs)
	}
	if cfg.Guards.BlockAIPush || !cfg.Guards.RequireDevTempIgnore || !cfg.Guards.BlockTmpPaths {
		t.Errorf("guards 部分覆盖不符: %+v", cfg.Guards)
	}
}

func TestParseCRLFAndBOM(t *testing.T) {
	crlf := "\xef\xbb\xbf[agents]\r\nroot_max_lines = 7\r\nskip_dirs = [\r\n  \"a\",\r\n]\r\n"
	cfg, err := Parse([]byte(crlf))
	if err != nil {
		t.Fatalf("CRLF + BOM 配置应可解析: %v", err)
	}
	if cfg.Agents.RootMaxLines != 7 || len(cfg.Agents.SkipDirs) != 1 {
		t.Errorf("CRLF 配置解析不符: %+v", cfg.Agents)
	}
}

func TestParseStringForms(t *testing.T) {
	cfg, err := Parse([]byte(`
[agents]
skip_dirs = [
  "a\\b",        # 反斜杠转义
  "q\"uote",     # 双引号转义
  'say "hi"',    # 单引号字面量
  "tab\there",
]
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{`a\b`, `q"uote`, `say "hi"`, "tab\there"}
	if len(cfg.Agents.SkipDirs) != len(want) {
		t.Fatalf("skip_dirs = %q", cfg.Agents.SkipDirs)
	}
	for i := range want {
		if cfg.Agents.SkipDirs[i] != want[i] {
			t.Errorf("skip_dirs[%d] = %q, 期望 %q", i, cfg.Agents.SkipDirs[i], want[i])
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"重复键":                    "[agents]\nroot_max_lines = 1\nroot_max_lines = 2\n",
		"重复键（内联表）":               "[verify.go]\nsteps = [ { cmd = \"a\", cmd = \"b\" } ]\n",
		"重复节头":                   "[agents]\n\n[agents]\n",
		"未闭合双引号":                 "[agents]\nsub_max_lines = \"abc\n",
		"未闭合单引号":                 "[agents]\nsub_max_lines = 'abc\n",
		"未闭合数组":                  "[agents]\nskip_dirs = [ \"a\",\n",
		"未闭合内联表":                 "[verify.go]\nsteps = [ { cmd = \"a\" }\n",
		"未闭合节头":                  "[agents\nroot_max_lines = 1\n",
		"不支持的转义":                 "[agents]\nsub_max_lines = \"a\\qb\"\n",
		"行尾多余内容":                 "[agents]\nroot_max_lines = 1 2\n",
		"数组缺逗号":                  "[agents]\nskip_dirs = [ \"a\" \"b\" ]\n",
		"非法裸值":                   "[agents]\nsub_max_lines = abc def\n",
		"浮点数不受支持":                "[agents]\nroot_max_lines = 1.5\n",
		"点号键不受支持":                "agents.root_max_lines = 1\n",
		"三段节头":                   "[a.b.c]\nx = 1\n",
		"顶层键":                    "packs = [\"core\"]\n",
		"未知节":                    "[agent]\nroot_max_lines = 1\n",
		"未知键":                    "[agents]\nroot_max_line = 1\n",
		"verify 缺子节":             "[verify]\nsteps = []\n",
		"agents 子节":              "[agents.x]\ny = 1\n",
		"整数类型不符":                 "[agents]\nroot_max_lines = \"180\"\n",
		"布尔类型不符":                 "[guards]\nblock_ai_push = 1\n",
		"负数上限":                   "[agents]\nroot_max_lines = -1\n",
		"数组类型不符":                 "[agents]\nskip_dirs = \"a\"\n",
		"数组元素须为字符串":              "[agents]\nskip_dirs = [ 1 ]\n",
		"数组元素不能为空":               "[agents]\nskip_dirs = [ \" \" ]\n",
		"steps 须为数组":             "[verify.go]\nsteps = { cmd = \"a\" }\n",
		"steps 元素须为内联表":          "[verify.go]\nsteps = [ \"a\" ]\n",
		"steps 元素缺 cmd":          "[verify.go]\nsteps = [ { dir = \"\" } ]\n",
		"steps 的 cmd 为空":         "[verify.go]\nsteps = [ { cmd = \"  \" } ]\n",
		"steps 含未知键":             "[verify.go]\nsteps = [ { cmd = \"a\", unknown = 3 } ]\n",
		"steps timeout 非串":       "[verify.go]\nsteps = [ { cmd = \"a\", timeout = 3 } ]\n",
		"steps timeout 非法":       "[verify.go]\nsteps = [ { cmd = \"a\", timeout = \"nope\" } ]\n",
		"steps timeout 负数":       "[verify.go]\nsteps = [ { cmd = \"a\", timeout = \"-1s\" } ]\n",
		"steps os 非字符串":          "[verify.go]\nsteps = [ { cmd = \"a\", os = 1 } ]\n",
		"steps os 空串":            "[verify.go]\nsteps = [ { cmd = \"a\", os = \"\" } ]\n",
		"steps os 空数组":           "[verify.go]\nsteps = [ { cmd = \"a\", os = [] } ]\n",
		"steps os 数组非字符串":        "[verify.go]\nsteps = [ { cmd = \"a\", os = [1] } ]\n",
		"steps os 未知系统":          "[verify.go]\nsteps = [ { cmd = \"a\", os = \"freebsd\" } ]\n",
		"steps os 大小写":           "[verify.go]\nsteps = [ { cmd = \"a\", os = \"Windows\" } ]\n",
		"steps os 重复":            "[verify.go]\nsteps = [ { cmd = \"a\", os = [\"linux\", \"linux\"] } ]\n",
		"steps os 别名重复":          "[verify.go]\nsteps = [ { cmd = \"a\", os = [\"macos\", \"darwin\"] } ]\n",
		"rules 未知规则名":            "[guards]\nrules = [\"git_lf\"]\n",
		"rules 规则名大小写":           "[guards]\nrules = [\"Git-LF\"]\n",
		"rules 重复勾选":             "[guards]\nrules = [\"git-lf\", \"git-lf\"]\n",
		"rules 须为数组":             "[guards]\nrules = \"git-lf\"\n",
		"rules 元素须为字符串":          "[guards]\nrules = [ true ]\n",
		"rules 元素不能为空":           "[guards]\nrules = [ \"\" ]\n",
		"rules 元素含空白":            "[guards]\nrules = [ \" git-lf\" ]\n",
		"rules_exclude 须为数组":     "[guards]\nrules_exclude = \"dist/**\"\n",
		"rules_exclude 元素须为字符串":  "[guards]\nrules_exclude = [ 1 ]\n",
		"rules_exclude 元素不能为空":   "[guards]\nrules_exclude = [ \"\" ]\n",
		"rules_exclude 含双点段":     "[guards]\nrules_exclude = [ \"../x\" ]\n",
		"rules_exclude 非法双星":     "[guards]\nrules_exclude = [ \"a/**b\" ]\n",
		"rules_exclude 前导斜杠":     "[guards]\nrules_exclude = [ \"/dist/**\" ]\n",
		"rules_exclude 尾部斜杠":     "[guards]\nrules_exclude = [ \"dist/\" ]\n",
		"target 含未知键":            "[verify.go]\nsteps = []\nunknown_key = 3\n",
		"target lock 非字符串":       "[verify.go]\nlock = 1\nsteps = []\n",
		"target lock 含路径穿越":      "[verify.go]\nlock = \"../escape\"\nsteps = []\n",
		"target lock 含大写":        "[verify.go]\nlock = \"Rust\"\nsteps = []\n",
		"target lock 空串":         "[verify.go]\nlock = \"\"\nsteps = []\n",
		"target lock_timeout 非串": "[verify.go]\nlock = \"go\"\nlock_timeout = 3\nsteps = []\n",
		"target lock_timeout 非正": "[verify.go]\nlock = \"go\"\nlock_timeout = \"0s\"\nsteps = []\n",
		"target lock_timeout 无锁": "[verify.go]\nlock_timeout = \"5m\"\nsteps = []\n",
		"target low_priority":    "[verify.go]\nlow_priority = \"yes\"\nsteps = []\n",
		"target timeout 非串":      "[verify.go]\ntimeout = 3\nsteps = []\n",
		"target timeout 非法":      "[verify.go]\ntimeout = \"abc\"\nsteps = []\n",
		"target timeout 非正":      "[verify.go]\ntimeout = \"0s\"\nsteps = []\n",
		"target timeout 负数":      "[verify.go]\ntimeout = \"-5s\"\nsteps = []\n",
		"target env 非内联表":        "[verify.go]\nenv = [\"A=1\"]\nsteps = []\n",
		"target env 值非字符串":       "[verify.go]\nenv = { CARGO_BUILD_JOBS = 4 }\nsteps = []\n",
		"非法 UTF-8":               "[agents]\nskip_dirs = [ \"\xff\" ]\n",
		"整数溢出":                   "[agents]\nroot_max_lines = 99999999999999999999\n",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: 期望报错，实际解析成功", name)
		} else if !strings.Contains(err.Error(), "第 ") && name != "非法 UTF-8" {
			t.Errorf("%s: 错误应带行号，实际: %v", name, err)
		}
	}
}

func TestLoadReportsFileName(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, FileName), []byte("[agents]\nroot_max_lines = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(root)
	if err == nil || !strings.Contains(err.Error(), "exdevai.toml") {
		t.Fatalf("Load 应返回带文件名的错误，实际: %v", err)
	}
}

// 本仓库自举配置必须能被解析器完整读取。
func TestRepoConfigParses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", FileName))
	if err != nil {
		t.Skipf("未找到仓库配置: %v", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		t.Fatalf("解析仓库 exdevai.toml 失败: %v", err)
	}
	if got := strings.Join(cfg.TargetNames(), ","); got != "go,docs,cross" {
		t.Errorf("仓库 targets = %q", got)
	}
	if cfg.Agents.RootMaxLines != 180 || cfg.Agents.RootMaxBytes != 16384 {
		t.Errorf("仓库 agents 上限解析不符: %+v", cfg.Agents)
	}
	if !cfg.Guards.BlockAIPush || !cfg.Guards.BlockTmpPaths || !cfg.Guards.RequireDevTempIgnore {
		t.Errorf("仓库 guards 解析不符: %+v", cfg.Guards)
	}
	if want := []string{"git-lf", "no-tracked-bin", "no-tmp-hardcode"}; !reflect.DeepEqual(cfg.Guards.Rules, want) {
		t.Fatalf("仓库 guards.rules 应为 %q, 实际 %q（v0.2 自举启用 3 条内置规则）", want, cfg.Guards.Rules)
	}
	goTarget, _ := cfg.Target("go")
	if len(goTarget.Steps) != 2 || goTarget.Steps[0].Cmd != "go vet ./..." || goTarget.Steps[1].Cmd != "go test -count=1 ./..." {
		t.Errorf("仓库 verify.go 解析不符: %+v", goTarget)
	}
}

// 未知规则名的报错必须列出全部合法规则名，并带行号与文件名，方便直接改对。
func TestUnknownRuleListsValidNames(t *testing.T) {
	_, err := Parse([]byte("[guards]\nblock_ai_push = true\nrules = [\"no-tmp-hardcode\", \"no-such-rule\"]\n"))
	if err == nil {
		t.Fatal("未知规则名应报错")
	}
	for _, want := range append(rules.Names(), "no-such-rule", "第 3 行") {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误信息应含 %q，实际: %v", want, err)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, FileName), []byte("[guards]\nrules = [\"bogus\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), FileName) {
		t.Errorf("Load 应返回带文件名的错误，实际: %v", err)
	}
}

// 自举：本仓库勾选的内置规则必须在自身源码上通过（检测器里合法的临时目录模式串以行内标记豁免）。
// 本测试只能放在 config 包：config 依赖 rules，反过来会在测试里形成导入环。
func TestRepoRulesPassOnSelf(t *testing.T) {
	root := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(root, FileName))
	if err != nil {
		t.Skipf("未找到仓库配置: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Skipf("不是 Git 工作区，跳过自举: %v", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		t.Fatalf("解析仓库 exdevai.toml 失败: %v", err)
	}
	var out bytes.Buffer
	if ok, err := rules.Run(rules.Options{Root: root, Out: &out}, cfg.Guards.Rules); err != nil || !ok {
		t.Errorf("仓库自身未通过已启用的内置规则: (%v, %v)\n%s", ok, err, out.String())
	}
}

func TestParseStepOSAndMatches(t *testing.T) {
	cfg, err := Parse([]byte(`
[verify.cross]
steps = [
  { cmd = "all" },
  { cmd = "mac-only", os = "macos" },
  { cmd = "win-only", os = "windows" },
  { cmd = "unix", os = ["darwin", "linux"] },
]
`))
	if err != nil {
		t.Fatalf("Parse 报错: %v", err)
	}
	tgt, ok := cfg.Target("cross")
	if !ok || len(tgt.Steps) != 4 {
		t.Fatalf("target 解析不符: %+v", tgt)
	}
	want := [][]string{nil, {"darwin"}, {"windows"}, {"darwin", "linux"}}
	for i, w := range want {
		if !reflect.DeepEqual(tgt.Steps[i].OS, w) {
			t.Errorf("step[%d].OS = %v, 期望 %v", i, tgt.Steps[i].OS, w)
		}
	}
	if !tgt.Steps[0].MatchesOS("darwin") || !tgt.Steps[0].MatchesOS("windows") || !tgt.Steps[0].MatchesOS("linux") {
		t.Error("未配 os 的步骤应对全平台生效")
	}
	if !tgt.Steps[1].MatchesOS("darwin") || !tgt.Steps[1].MatchesOS("macos") || tgt.Steps[1].MatchesOS("windows") || tgt.Steps[1].MatchesOS("linux") {
		t.Error("os=macos 应只匹配 darwin/macos")
	}
	if !tgt.Steps[2].MatchesOS("windows") || tgt.Steps[2].MatchesOS("darwin") {
		t.Error("os=windows 应只匹配 windows")
	}
	if !tgt.Steps[3].MatchesOS("darwin") || !tgt.Steps[3].MatchesOS("linux") || tgt.Steps[3].MatchesOS("windows") {
		t.Error("os=[darwin, linux] 应匹配 darwin 与 linux、跳过 windows")
	}
}

func TestParseVerifyResourceGuard(t *testing.T) {
	cfg, err := Parse([]byte(`
[verify.rust]
lock = "rust-build"
lock_timeout = "5m"
low_priority = true
timeout = "10m"
env = { CARGO_BUILD_JOBS = "4", RUST_TEST_THREADS = "2" }
steps = [
  { cmd = "cargo clippy" },
  { cmd = "cargo test", timeout = "90s" },
]
`))
	if err != nil {
		t.Fatalf("Parse 报错: %v", err)
	}
	tgt, ok := cfg.Target("rust")
	if !ok {
		t.Fatal("应找到 verify.rust")
	}
	if tgt.Lock != "rust-build" || tgt.LockTimeout != 5*time.Minute || !tgt.LowPriority || tgt.Timeout != 10*time.Minute {
		t.Errorf("资源字段解析不符: lock=%q lock_timeout=%v low=%v timeout=%v", tgt.Lock, tgt.LockTimeout, tgt.LowPriority, tgt.Timeout)
	}
	if wantOrder := []string{"CARGO_BUILD_JOBS", "RUST_TEST_THREADS"}; !reflect.DeepEqual(tgt.EnvOrder, wantOrder) {
		t.Errorf("EnvOrder = %v, 期望 %v", tgt.EnvOrder, wantOrder)
	}
	if tgt.Env["CARGO_BUILD_JOBS"] != "4" || tgt.Env["RUST_TEST_THREADS"] != "2" {
		t.Errorf("Env = %v", tgt.Env)
	}
	if len(tgt.Steps) != 2 || tgt.Steps[0].Timeout != 0 || tgt.Steps[1].Timeout != 90*time.Second {
		t.Errorf("Steps timeout = %+v", tgt.Steps)
	}
}

func TestParseGuardsRulesExclude(t *testing.T) {
	cfg, err := Parse([]byte(`
[guards]
rules = ["ts-no-nullish", "no-tmp-hardcode"]
rules_exclude = [
  "dist/**",
  "dist-playground/**",
  "spec/semantics/probes/**",
]
`))
	if err != nil {
		t.Fatalf("Parse 报错: %v", err)
	}
	want := []string{"dist/**", "dist-playground/**", "spec/semantics/probes/**"}
	if !reflect.DeepEqual(cfg.Guards.RulesExclude, want) {
		t.Errorf("RulesExclude = %v, 期望 %v", cfg.Guards.RulesExclude, want)
	}

	// 空数组等价于未配置
	empty, err := Parse([]byte("[guards]\nrules_exclude = []\n"))
	if err != nil {
		t.Fatalf("空 rules_exclude 报错: %v", err)
	}
	if len(empty.Guards.RulesExclude) != 0 {
		t.Errorf("空 rules_exclude 应为空切片，实际 %v", empty.Guards.RulesExclude)
	}

	// 多行数组中的非法 glob 应指向具体元素行号
	_, err = Parse([]byte("[guards]\nrules_exclude = [\n  \"dist/**\",\n  \"a/**b\",\n]\n"))
	if err == nil || !strings.Contains(err.Error(), "第 4 行") || !strings.Contains(err.Error(), "非法 glob") {
		t.Errorf("非法 glob 应报精确行号与原因，实际: %v", err)
	}
}

func TestParseProjectAgentsCheckSizeAndRuleConfigs(t *testing.T) {
	cfg, err := Parse([]byte(`
[project]
conventions = ["ts-pkg", "verdaccio-local"]

[agents]
check_size = false

[guards]
rules = ["ts-no-nullish", "ts-pkg-verdaccio", "ts-pkg-verdaccio-probe"]

[rules.ts-pkg-verdaccio]
include = ["packages/**"]
exclude = ["packages/*/template/**"]

[rules.ts-pkg-verdaccio-probe]
url = "http://127.0.0.1:4873"
`))
	if err != nil {
		t.Fatalf("Parse 报错: %v", err)
	}
	if want := []string{"ts-pkg", "verdaccio-local"}; !reflect.DeepEqual(cfg.Project.Conventions, want) {
		t.Errorf("Project.Conventions = %v, 期望 %v", cfg.Project.Conventions, want)
	}
	if cfg.Agents.CheckSize {
		t.Error("agents.check_size 应解析为 false")
	}
	rc := cfg.Guards.RuleConfigs["ts-pkg-verdaccio"]
	if !reflect.DeepEqual(rc.Include, []string{"packages/**"}) || !reflect.DeepEqual(rc.Exclude, []string{"packages/*/template/**"}) {
		t.Errorf("ts-pkg-verdaccio RuleConfig = %+v", rc)
	}
	probeRC := cfg.Guards.RuleConfigs["ts-pkg-verdaccio-probe"]
	if probeRC.URL != "http://127.0.0.1:4873" {
		t.Errorf("ts-pkg-verdaccio-probe URL = %q", probeRC.URL)
	}

	// 各类非法配置均报错
	badCases := map[string]struct {
		src  string
		want string
	}{
		"重复规范标签":          {"[project]\nconventions = [\"a\", \"a\"]\n", "重复声明规范"},
		"未知project键":      {"[project]\nfoo = \"bar\"\n", "未知配置键 project.foo"},
		"rules缺子节":        {"[rules]\ninclude = [\"a\"]\n", "需要两段节头"},
		"rules未知规则名":      {"[rules.no-such]\ninclude = [\"a\"]\n", "未知规则名"},
		"git-lf不支持配置":     {"[rules.git-lf]\nexclude = [\"a\"]\n", "不支持"},
		"sccache探针不支持配置":  {"[rules.rust-sccache-probe]\ninclude = [\"src/**\"]\n", "不支持"},
		"probe不支持include": {"[rules.ts-pkg-verdaccio-probe]\ninclude = [\"packages/**\"]\n", "不支持 include"},
		"普通规则不支持url":      {"[rules.ts-no-nullish]\nurl = \"http://127.0.0.1:4873\"\n", "不支持 url"},
		"probe非法url协议":    {"[rules.ts-pkg-verdaccio-probe]\nurl = \"ftp://127.0.0.1:4873\"\n", "http:// 或 https://"},
		"rule非法glob":      {"[rules.ts-no-nullish]\ninclude = [\"a/**b\"]\n", "非法 glob"},
	}
	for name, tc := range badCases {
		if _, err := Parse([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: 期望含 %q，实际 %v", name, tc.want, err)
		}
	}
}

func TestLoadLocalVerifyOverride(t *testing.T) {
	root := t.TempDir()
	baseTOML := `
[verify.rust]
timeout = "10m"
prepend_path = ["./scripts/bin"]
env = { CARGO_BUILD_JOBS = "4", SHARED = "base" }
steps = [ { cmd = "cargo test" } ]

[verify.docs]
steps = [ { cmd = "exdevai check" } ]
`
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(baseTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	localDir := filepath.Join(root, "dev_temp")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localTOML := `
[verify]
prepend_path = ["/global/bin"]
env = { SHARED = "global", GLOBAL_ONLY = "1" }
low_priority = true

[verify.rust]
prepend_path = ["/mingw/bin", "/global/bin"]
env = { CARGO_BUILD_JOBS = "2", LOCAL_ONLY = "yes" }
lock = "rust-local"
lock_timeout = "3m"

[verify.other_branch_target]
prepend_path = ["/ignored"]
`
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(LocalFileName)), []byte(localTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("Load 带本地覆盖失败: %v", err)
	}
	rustTgt, ok := cfg.Target("rust")
	if !ok {
		t.Fatal("应存在 verify.rust")
	}
	if !rustTgt.LocalOverride || !rustTgt.LowPriority || rustTgt.Lock != "rust-local" || rustTgt.LockTimeout != 3*time.Minute || rustTgt.Timeout != 10*time.Minute {
		t.Errorf("rust 目标合并结果不符: %+v", rustTgt)
	}
	// prepend_path 优先级：target-local > global-local > exdevai.toml（去重保留最靠前顺序）
	wantPrepend := []string{"/mingw/bin", "/global/bin", "./scripts/bin"}
	if !reflect.DeepEqual(rustTgt.PrependPath, wantPrepend) {
		t.Errorf("rust PrependPath = %v, 期望 %v", rustTgt.PrependPath, wantPrepend)
	}
	if rustTgt.Env["CARGO_BUILD_JOBS"] != "2" || rustTgt.Env["SHARED"] != "global" || rustTgt.Env["GLOBAL_ONLY"] != "1" || rustTgt.Env["LOCAL_ONLY"] != "yes" {
		t.Errorf("rust Env 合并结果不符: %v", rustTgt.Env)
	}
	if wantOrder := []string{"CARGO_BUILD_JOBS", "SHARED", "GLOBAL_ONLY", "LOCAL_ONLY"}; !reflect.DeepEqual(rustTgt.EnvOrder, wantOrder) {
		t.Errorf("rust EnvOrder = %v, 期望 %v", rustTgt.EnvOrder, wantOrder)
	}
	docsTgt, _ := cfg.Target("docs")
	if !docsTgt.LocalOverride || !docsTgt.LowPriority || !reflect.DeepEqual(docsTgt.PrependPath, []string{"/global/bin"}) || docsTgt.Env["GLOBAL_ONLY"] != "1" {
		t.Errorf("docs 应继承全局 [verify] 覆盖: %+v", docsTgt)
	}

	// 安全边界：严禁在 dev_temp/exdevai.local.toml 中覆盖治理节（[guards]、[agents]、[project]、[rules.*]）
	for name, bad := range map[string]struct {
		src, want string
	}{
		"禁覆盖guards":      {"[guards]\nblock_ai_push = false\n", "仅允许覆盖 [verify] 与 [verify.<target>]"},
		"禁覆盖agents":      {"[agents]\ncheck_size = false\n", "仅允许覆盖 [verify] 与 [verify.<target>]"},
		"全局verify禁lock":  {"[verify]\nlock = \"x\"\n", "不支持 lock"},
		"无锁lock_timeout": {"[verify.docs]\nlock_timeout = \"1m\"\n", "仅在同时配置 lock 时有效"},
		"未知键":            {"[verify.rust]\nsteps = []\n", "未知本机覆盖键"},
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(LocalFileName)), []byte(bad.src), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root); err == nil || !strings.Contains(err.Error(), LocalFileName) || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: 期望带文件名且含 %q 的错误，实际 %v", name, bad.want, err)
		}
	}
}

func TestParseStepIncrementalAndInputs(t *testing.T) {
	src := `
[verify.go]
steps = [
  { cmd = "go vet ./...", inputs = ["go.mod", "go.sum", "**/*.go"] },
  { cmd = "go test ./...", full_cmd = "go test -count=1 ./...", inputs = ["go.mod", "go.sum", "**/*.go", "**/testdata/**"] },
]

[verify.ts]
steps = [
  { cmd = "npx vitest run", changed_cmd = "npx vitest run --changed {{base_commit}} --passWithNoTests", full_cmd = "npx vitest run --no-cache", inputs = ["package.json", "**/*.ts"] },
]
`
	cfg, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse 失败: %v", err)
	}
	goTgt, ok := cfg.Target("go")
	if !ok || len(goTgt.Steps) != 2 {
		t.Fatalf("verify.go 解析不符: %+v", goTgt)
	}
	if !reflect.DeepEqual(goTgt.Steps[0].Inputs, []string{"go.mod", "go.sum", "**/*.go"}) {
		t.Errorf("go steps[0].Inputs = %v", goTgt.Steps[0].Inputs)
	}
	if goTgt.Steps[1].FullCmd != "go test -count=1 ./..." || !reflect.DeepEqual(goTgt.Steps[1].Inputs, []string{"go.mod", "go.sum", "**/*.go", "**/testdata/**"}) {
		t.Errorf("go steps[1] = %+v", goTgt.Steps[1])
	}
	tsTgt, ok := cfg.Target("ts")
	if !ok || len(tsTgt.Steps) != 1 {
		t.Fatalf("verify.ts 解析不符: %+v", tsTgt)
	}
	wantTS := Step{
		Cmd:        "npx vitest run",
		ChangedCmd: "npx vitest run --changed {{base_commit}} --passWithNoTests",
		FullCmd:    "npx vitest run --no-cache",
		Inputs:     []string{"package.json", "**/*.ts"},
	}
	if !reflect.DeepEqual(tsTgt.Steps[0], wantTS) {
		t.Errorf("ts steps[0] = %+v, 期望 %+v", tsTgt.Steps[0], wantTS)
	}

	// 反例全部须带行号报错
	badCases := map[string]struct {
		src  string
		want string
	}{
		"inputs 空数组":              {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = [] } ]`, "inputs 数组不能为空"},
		"inputs 非数组":              {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = "**/*.go" } ]`, "期望字符串数组"},
		"inputs 元素非字符串":           {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = [1] } ]`, "须为非空字符串"},
		"inputs 含空字符串":            {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = [""] } ]`, "须为非空字符串"},
		"inputs 含非法双星 glob":       {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = ["a/**b"] } ]`, "含非法 glob"},
		"inputs 含双点段 glob":        {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = ["../x"] } ]`, "含非法 glob"},
		"inputs 含前导斜杠 glob":       {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = ["/src/**"] } ]`, "含非法 glob"},
		"inputs 含尾部斜杠 glob":       {`[verify.go]` + "\n" + `steps = [ { cmd = "a", inputs = ["src/"] } ]`, "含非法 glob"},
		"changed_cmd 非字符串":        {`[verify.go]` + "\n" + `steps = [ { cmd = "a", changed_cmd = 1 } ]`, "changed_cmd 期望字符串"},
		"changed_cmd 空串":          {`[verify.go]` + "\n" + `steps = [ { cmd = "a", changed_cmd = "" } ]`, "changed_cmd 须为非空字符串"},
		"changed_cmd 纯空白":         {`[verify.go]` + "\n" + `steps = [ { cmd = "a", changed_cmd = "   " } ]`, "changed_cmd 须为非空字符串"},
		"full_cmd 非字符串":           {`[verify.go]` + "\n" + `steps = [ { cmd = "a", full_cmd = true } ]`, "full_cmd 期望字符串"},
		"full_cmd 空串":             {`[verify.go]` + "\n" + `steps = [ { cmd = "a", full_cmd = "" } ]`, "full_cmd 须为非空字符串"},
		"full_cmd 纯空白":            {`[verify.go]` + "\n" + `steps = [ { cmd = "a", full_cmd = " \t " } ]`, "full_cmd 须为非空字符串"},
		"cmd 误写 base_commit":      {`[verify.ts]` + "\n" + `steps = [ { cmd = "vitest --changed {{base_commit}}" } ]`, "cmd 禁止包含 {{base_commit}}"},
		"full_cmd 误写 base_commit": {`[verify.ts]` + "\n" + `steps = [ { cmd = "vitest", full_cmd = "vitest --changed {{base_commit}}" } ]`, "full_cmd 禁止包含 {{base_commit}}"},
		"未知键提示含新键":                {`[verify.go]` + "\n" + `steps = [ { cmd = "a", nope = "x" } ]`, "仅支持 cmd、changed_cmd、full_cmd、inputs、dir、os 与 timeout"},
	}
	for name, tc := range badCases {
		if _, err := Parse([]byte(tc.src)); err == nil {
			t.Errorf("%s: 期望报错，实际解析成功", name)
		} else if !strings.Contains(err.Error(), "第 ") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: 错误应带行号且含 %q，实际: %v", name, tc.want, err)
		}
	}
}
