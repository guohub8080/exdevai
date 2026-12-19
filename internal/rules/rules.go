// Package rules 实现内置的局部硬约束（exdevai.toml 的 guards.rules）。
//
// 每条规则只扫描 `git ls-files` 已跟踪的普通文件（未跟踪与被忽略的目录天然跳过），未勾选时零开销。
// 规则边界刻意保持简单清晰、不做语言级语义分析；确属例外的行用行内标记豁免（如 exdevai:allow-tmp）。
package rules

import (
	"fmt"
	"io"
	"strings"

	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
)

// DefaultMaxFindings 是每条规则最多打印的命中数，避免大仓库刷屏。
const DefaultMaxFindings = 50

// RuleConfig 是 exdevai.toml 中 [rules.<name>] 为单条规则声明的自选作用范围与参数。
type RuleConfig struct {
	Include []string // 可选 POSIX glob：该规则仅扫描命中路径（省略表示全仓）
	Exclude []string // 可选 POSIX glob：该规则额外排除路径（与全局 guards.rules_exclude 叠加）
	URL     string   // 可选探测地址（仅 ts-pkg-verdaccio-probe 支持，默认 http://127.0.0.1:4873）
}

// DefaultVerdaccioURL 是 ts-pkg-verdaccio-probe 的默认本地服务地址。
const DefaultVerdaccioURL = "http://127.0.0.1:4873"

// SupportsPathScope 报告规则 name 是否支持在 [rules.<name>] 中配置 include / exclude 路径范围。
func SupportsPathScope(name string) bool {
	return Valid(name) && name != "git-lf" && name != "ts-pkg-verdaccio-probe" && name != "rust-sccache-probe"
}

// SupportsProbeURL 报告规则 name 是否支持在 [rules.<name>] 中配置 url 探测地址。
func SupportsProbeURL(name string) bool {
	return name == "ts-pkg-verdaccio-probe"
}

// Rule 描述一条内置局部硬约束。
type Rule struct {
	Name        string
	Description string
}

// registry 是全部内置规则，顺序即 exdevai rules list 的输出顺序。
var registry = []Rule{
	{
		Name:        "git-lf",
		Description: "根 .gitattributes 必须存在且含非注释的 eol=lf 声明（防 CRLF 风暴）",
	},
	{
		Name:        "no-tracked-bin",
		Description: "禁止跟踪编译二进制：已跟踪文件头部命中 Mach-O / ELF / Windows PE 魔数即报",
	},
	{
		Name:        "py-utf8",
		Description: ".py 的内建 open(...) 必须显式 encoding=（二进制模式除外；行内 exdevai:allow-utf8 豁免）",
	},
	{
		Name:        "no-tmp-hardcode",
		Description: "代码与脚本不得硬编码 /tmp/ 或 /private/tmp/（排除 *_test.go、*.test.ts、tests/；行内 exdevai:allow-tmp 豁免）", // exdevai:allow-tmp
	},
	{
		Name:        "rust-no-unwrap",
		Description: ".rs 非测试代码不得 .unwrap()（排除 tests/、benches/、examples/ 与 #[cfg(test)] 之后；行内 exdevai:allow-unwrap 豁免）",
	},
	{
		Name:        "ts-no-lodash",
		Description: "TS/JS 禁止 import/require lodash、lodash/*、lodash-es、underscore，改用 es-toolkit（行内 exdevai:allow-ts-no-lodash 豁免）",
	},
	{
		Name:        "ts-no-typeof",
		Description: "TS/JS 禁止 typeof x === ... 类型判断，改用 es-toolkit/predicate 的 isXxx（行内 exdevai:allow-ts-no-typeof 豁免）",
	},
	{
		Name:        "ts-no-not-isnil",
		Description: "TS/JS 禁止 !isNil(x)，改用 isNotNil（行内 exdevai:allow-ts-no-not-isnil 豁免）",
	},
	{
		Name:        "ts-no-nullish",
		Description: "TS/JS 禁止 ?? 与 ??=，改用 es-toolkit/compat 的 defaultTo（行内 exdevai:allow-ts-no-nullish 豁免）",
	},
	{
		Name:        "ts-no-nil-compare",
		Description: "TS/JS 禁止与 undefined/null 做 ==、===、!=、!== 比较，改用 isNil / isNotNil（行内 exdevai:allow-ts-no-nil-compare 豁免）",
	},
	{
		Name:        "ts-no-undefined-assign",
		Description: "TS/JS 禁止 = undefined 赋空值，改写 void 0（行内 exdevai:allow-ts-no-undefined-assign 豁免）",
	},
	{
		Name:        "ts-es-toolkit-import",
		Description: "TS/JS 禁止从根 'es-toolkit' 导入，且 predicate 已有的 isXxx 不得经 compat 导入（行内 exdevai:allow-ts-es-toolkit-import 豁免）",
	},
	{
		Name:        "ts-pkg-no-publish-registry",
		Description: "TS npm 包原子规则：禁非 private 的 package.json 写死 publishConfig.registry（避免覆盖 CLI --registry）",
	},
	{
		Name:        "ts-pkg-no-npmrc-registry",
		Description: "TS npm 包原子规则：禁仓库 .npmrc 提交认证凭据或写死私有作用域源 / 本地 Verdaccio 地址（行内 exdevai:allow-ts-pkg-verdaccio 豁免）",
	},
	{
		Name:        "ts-pkg-no-link",
		Description: "TS npm 包原子规则：禁 package.json / pnpm-workspace.yaml / pnpm-lock.yaml 提交跨仓 link: 依赖（行内 exdevai:allow-ts-pkg-verdaccio 豁免）",
	},
	{
		Name:        "ts-pkg-verdaccio",
		Description: "TS npm 包静态发包规范全集（等价以上 3 条原子规则；仅 TS 包启用，WebView/Web 应用勿启用）",
	},
	{
		Name:        "ts-pkg-verdaccio-probe",
		Description: "按项目自选的本地 Verdaccio 存活与 ~/.npmrc 路由探测（CI 环境自动跳过；默认 http://127.0.0.1:4873，可在 [rules.ts-pkg-verdaccio-probe] 设 url）",
	},
	{
		Name:        "go-path-stdlib",
		Description: "Go 文件系统 I/O（os.* / filepath.Walk*）路径参数禁多段字面量、+ 斜杠拼接与 fmt.Sprintf 拼路径，改用 filepath.Join（行内 exdevai:allow-path 豁免）",
	},
	{
		Name:        "py-path-stdlib",
		Description: "Python 文件系统 I/O（open / os.*）首参禁 + 斜杠、f-string 斜杠插值、.format 与 % 拼路径，改用 pathlib.Path 或 os.path.join（行内 exdevai:allow-path 豁免）",
	},
	{
		Name:        "rust-path-stdlib",
		Description: "Rust 文件系统 I/O（fs::* / File::*）首参禁 format! 含斜杠与 + 斜杠拼路径，改用 Path::new(...).join(...) / PathBuf（行内 exdevai:allow-path 豁免）",
	},
	{
		Name:        "ts-path-stdlib",
		Description: "TS/JS 文件系统 I/O（fs.* / fsPromises.*）首参禁含斜杠的模板字符串与 + 拼路径，改用 path.join / path.resolve（行内 exdevai:allow-path 豁免）",
	},
	{
		Name:        "no-manual-path-concat",
		Description: "禁手拼宿主文件路径聚合规则（等价以上 4 条原子规则：go/py/rust/ts-path-stdlib；行内 exdevai:allow-path 豁免）",
	},
	{
		Name:        "no-unfinished-stub",
		Description: "禁提交未实现代码占位（Rust todo!/unimplemented!、Go panic(\"TODO/not implemented\")、Python raise NotImplementedError、TS/JS throw new Error(\"TODO/not implemented\")；排除测试文件，行内 exdevai:allow-stub 豁免）",
	},
	{
		Name:        "rust-sccache-probe",
		Description: "Rust 多 worktree 编译缓存探针：校验本机已安装 sccache 且 Cargo 已启用 rustc-wrapper = \"sccache\"（CI 环境自动跳过）",
	},
}

// All 按固定顺序返回全部内置规则的副本。
func All() []Rule { return append([]Rule(nil), registry...) }

// Names 按固定顺序返回全部内置规则名。
func Names() []string {
	names := make([]string, len(registry))
	for i, r := range registry {
		names[i] = r.Name
	}
	return names
}

// Lookup 按名称查找内置规则。
func Lookup(name string) (Rule, bool) {
	for _, r := range registry {
		if r.Name == name {
			return r, true
		}
	}
	return Rule{}, false
}

// Valid 报告 name 是否是内置规则名。
func Valid(name string) bool {
	_, ok := Lookup(name)
	return ok
}

// List 把全部内置规则按 name | description 表格写入 out。
func List(out io.Writer) {
	fmt.Fprintln(out, "| name | description |")
	fmt.Fprintln(out, "|---|---|")
	for _, r := range registry {
		fmt.Fprintf(out, "| %s | %s |\n", r.Name, r.Description)
	}
}

// Finding 是一处规则命中；Line 为 0 表示文件级命中（无具体行号）。
type Finding struct {
	File    string // 仓库根相对的 POSIX 路径
	Line    int
	Message string
}

// Location 返回 `file:line` 形式的定位；文件级命中只含路径。
func (f Finding) Location() string {
	if f.Line <= 0 {
		return f.File
	}
	return fmt.Sprintf("%s:%d", f.File, f.Line)
}

// Options 是 Run 的入参。
type Options struct {
	Root        string
	Out         io.Writer
	MaxFindings int                   // 每条规则最多打印的命中数；<= 0 时取 DefaultMaxFindings（AllHits 为 true 时忽略）
	Exclude     []string              // 可选 POSIX glob 数组：文件扫描类规则跳过匹配路径（git-lf 不受影响）
	RuleConfigs map[string]RuleConfig // 可选单条规则自选作用范围与参数（[rules.<name>]）
	AllHits     bool                  // true 时打印全部命中不截断，便于老项目全量摸底
}

// Run 依次执行 enabled 中的规则并打印明细，返回是否全部通过。
// 规则名与 Exclude 模式应在配置加载阶段校验；遇到非法值返回 error。
func Run(o Options, enabled []string) (bool, error) {
	if len(enabled) == 0 {
		return true, nil
	}
	excludes, err := glob.CompileAll(o.Exclude)
	if err != nil {
		return false, fmt.Errorf("guards.rules_exclude 含非法 glob: %w", err)
	}
	files, err := gitutil.TrackedRegularFiles(o.Root)
	if err != nil {
		return false, fmt.Errorf("读取已跟踪文件失败: %w", err)
	}
	if len(excludes) > 0 {
		filtered := make([]string, 0, len(files))
		for _, rel := range files {
			if !glob.MatchAny(excludes, rel) {
				filtered = append(filtered, rel)
			}
		}
		files = filtered
	}
	max := o.MaxFindings
	if max <= 0 {
		max = DefaultMaxFindings
	}
	passed := true
	for _, name := range enabled {
		rule, ok := Lookup(name)
		if !ok {
			return false, fmt.Errorf("未知规则名 %q（合法规则见 exdevai rules list）", name)
		}
		rc := o.RuleConfigs[name]
		ruleFiles, err := filterRuleFiles(files, name, rc)
		if err != nil {
			return false, err
		}
		findings, err := check(rule.Name, o.Root, ruleFiles, rc, o.Out)
		if err != nil {
			return false, fmt.Errorf("规则 %s 执行失败: %w", name, err)
		}
		if len(findings) == 0 {
			continue
		}
		passed = false
		limit := len(findings)
		if !o.AllHits && limit > max {
			limit = max
		}
		for _, f := range findings[:limit] {
			fmt.Fprintf(o.Out, "[FAIL] %s: %s: %s\n", name, f.Location(), f.Message)
		}
		if len(findings) > limit {
			fmt.Fprintf(o.Out, "[FAIL] %s: 共 %d 处命中，以上仅显示前 %d 处\n", name, len(findings), limit)
		} else if o.AllHits && len(findings) > max {
			fmt.Fprintf(o.Out, "[FAIL] %s: 共 %d 处命中（已全量显示）\n", name, len(findings))
		}
	}
	if passed {
		fmt.Fprintf(o.Out, "[INFO] 已启用 %d 条内置规则并全部通过: %s\n", len(enabled), strings.Join(enabled, ", "))
	}
	return passed, nil
}

// filterRuleFiles 按单条规则的 [rules.<name>] include/exclude 二次过滤文件列表。
func filterRuleFiles(files []string, name string, rc RuleConfig) ([]string, error) {
	if len(rc.Include) == 0 && len(rc.Exclude) == 0 {
		return files, nil
	}
	includes, err := glob.CompileAll(rc.Include)
	if err != nil {
		return nil, fmt.Errorf("[rules.%s].include 含非法 glob: %w", name, err)
	}
	excludes, err := glob.CompileAll(rc.Exclude)
	if err != nil {
		return nil, fmt.Errorf("[rules.%s].exclude 含非法 glob: %w", name, err)
	}
	out := make([]string, 0, len(files))
	for _, rel := range files {
		if len(includes) > 0 && !glob.MatchAny(includes, rel) {
			continue
		}
		if len(excludes) > 0 && glob.MatchAny(excludes, rel) {
			continue
		}
		out = append(out, rel)
	}
	return out, nil
}
