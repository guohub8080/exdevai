package templates

import (
	"errors"
	"fmt"
	"strings"
)

// 内置语言预设名（可单选或用逗号自由组合，如 --preset rust,ts）。
// ts 面向 Web / WebView / 前端应用；ts-pkg 面向发布的 TypeScript npm 包（追加 ts-pkg-verdaccio 与 [verify.pack]）。
const (
	PresetGo    = "go"
	PresetRust  = "rust"
	PresetPy    = "py"
	PresetTS    = "ts"
	PresetTSPkg = "ts-pkg"
)

type presetSpec struct {
	name        string
	rules       []string
	verifyBlock string
}

// commonPresetRules 是任意 --preset 都会自动启用的通用跨平台底座规则。
var commonPresetRules = []string{
	"git-lf", "no-tracked-bin", "no-tmp-hardcode",
}

// presetRegistry 按固定顺序定义全部内置语言预设。
var presetRegistry = []presetSpec{
	{
		name:  PresetGo,
		rules: []string{"go-path-stdlib"},
		verifyBlock: `[verify.go]
# 默认启用跨 worktree 输入指纹缓存与 Go 原生 GOCACHE 包级增量测试缓存；传 ` + "`exdevai verify go --full`" + ` 强制跑 -count=1 全量测试
steps = [
  { cmd = "go vet ./...", inputs = ["go.mod", "go.sum", "**/*.go"] },
  { cmd = "go test ./...", full_cmd = "go test -count=1 ./...", inputs = ["go.mod", "go.sum", "**/*.go", "**/testdata/**"] },
]`,
	},
	{
		name:  PresetRust,
		rules: []string{"rust-no-unwrap", "rust-path-stdlib", "rust-sccache-probe"},
		verifyBlock: `[verify.rust]
# Rust 多 worktree 编译缓存：--preset rust 默认启用 rust-sccache-probe（本机需装 sccache 并在 ~/.cargo/config.toml 配 rustc-wrapper = "sccache"，CI 自动跳过）
# 如已安装 cargo-nextest 可将 cargo test 换为 cargo nextest run
# 按需开启资源防锁死（多 AI 并行、防桌面/GPU 卡死时取消注释）：
# lock = "rust-build"
# lock_timeout = "5m"
# low_priority = true
# timeout = "10m"
# env = { CARGO_BUILD_JOBS = "4", RUST_TEST_THREADS = "2" }
steps = [
  { cmd = "cargo clippy --all-targets -- -D warnings", inputs = ["Cargo.toml", "Cargo.lock", "rust-toolchain*", ".cargo/**", "**/Cargo.toml", "**/build.rs", "**/*.rs", "**/src/**", "**/tests/**", "**/benches/**", "**/examples/**"] },
  { cmd = "cargo test", inputs = ["Cargo.toml", "Cargo.lock", "rust-toolchain*", ".cargo/**", "**/Cargo.toml", "**/build.rs", "**/*.rs", "**/src/**", "**/tests/**", "**/benches/**", "**/examples/**", "**/testdata/**", "**/fixtures/**"] },
]`,
	},
	{
		name:  PresetPy,
		rules: []string{"py-utf8", "py-path-stdlib"},
		verifyBlock: `[verify.py]
steps = [
  { cmd = "pytest", inputs = ["pyproject.toml", "setup.py", "setup.cfg", "pytest.ini", "tox.ini", "uv.lock", "poetry.lock", "requirements*.txt", "**/*.py", "**/testdata/**", "**/fixtures/**"] },
]`,
	},
	{
		name: PresetTS,
		rules: []string{
			"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
			"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
			"ts-path-stdlib",
		},
		verifyBlock: `[verify.ts]
steps = [
  { cmd = "npx eslint .", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "eslint.config.*", "tsconfig*.json", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs"] },
  { cmd = "npx tsc --noEmit", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "tsconfig*.json", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts"] },
  # { cmd = "npx vitest run", changed_cmd = "npx vitest run --changed {{base_commit}} --passWithNoTests", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "tsconfig*.json", "vitest.config.*", "vite.config.*", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs"] },
]`,
	},
	{
		name: PresetTSPkg,
		rules: []string{
			"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
			"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
			"ts-path-stdlib", "ts-pkg-verdaccio",
		},
		verifyBlock: `[verify.ts]
steps = [
  { cmd = "npx eslint .", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "eslint.config.*", "tsconfig*.json", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs"] },
  { cmd = "npx tsc --noEmit", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "tsconfig*.json", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts"] },
  # { cmd = "npx vitest run", changed_cmd = "npx vitest run --changed {{base_commit}} --passWithNoTests", inputs = ["package.json", "pnpm-lock.yaml", "package-lock.json", "yarn.lock", "tsconfig*.json", "vitest.config.*", "vite.config.*", "**/*.ts", "**/*.tsx", "**/*.mts", "**/*.cts", "**/*.js", "**/*.jsx", "**/*.mjs", "**/*.cjs"] },
]

# 仅用于 TypeScript npm 包开发（WebView / Web 应用请用 --preset ts，不启用本目标与 ts-pkg-*）
# 本地多仓联调走 Verdaccio（http://localhost:4873，路由与凭据只放 ~/.npmrc）：
#   pnpm publish --registry http://localhost:4873
# 如需在本地 exdevai check 时顺带探测 Verdaccio 存活与 ~/.npmrc，可在 guards.rules 追加 "ts-pkg-verdaccio-probe"（CI 自动跳过）
# 也可按需拆选原子规则：ts-pkg-no-publish-registry / ts-pkg-no-npmrc-registry / ts-pkg-no-link，或用 [rules.<name>] 限定目录
[verify.pack]
steps = [
  { cmd = "npm pack --dry-run" },
]`,
	},
}

const presetVerifyHeader = `# 跨平台门禁目标：可定义任意多个，用 ` + "`exdevai verify <target>`" + ` 执行
# 单条 step 可选 dir = "子目录" 与 os = "macos" / ["macos", "linux"]（不匹配的平台自动跳过）
[verify.docs]
steps = [
  { cmd = "exdevai check" },
]`

// PresetNames 按固定顺序返回全部合法的内置语言预设名。
func PresetNames() []string {
	out := make([]string, len(presetRegistry))
	for i, p := range presetRegistry {
		out[i] = p.name
	}
	return out
}

func lookupPreset(name string) (presetSpec, bool) {
	for _, p := range presetRegistry {
		if p.name == name {
			return p, true
		}
	}
	return presetSpec{}, false
}

// ParsePresets 解析逗号分隔的预设列表（如 "ts" 或 "rust,ts"）；空串返回 nil。
// 未知预设、空项或重复项均返回错误。
func ParsePresets(spec string) ([]string, error) {
	if spec == "" {
		return nil, nil
	}
	parts := strings.Split(spec, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	validList := strings.Join(PresetNames(), ", ")
	for _, raw := range parts {
		name := strings.TrimSpace(raw)
		if name == "" {
			return nil, fmt.Errorf("预设列表 %q 含空项（支持: %s；可用逗号组合，如 --preset rust,ts）", spec, validList)
		}
		if _, ok := lookupPreset(name); !ok {
			return nil, fmt.Errorf("未知预设 %q（支持: %s；可用逗号组合，如 --preset rust,ts）", name, validList)
		}
		if seen[name] {
			return nil, fmt.Errorf("重复指定预设 %q", name)
		}
		seen[name] = true
		out = append(out, name)
	}
	if seen[PresetTS] && seen[PresetTSPkg] {
		return nil, errors.New("预设 ts-pkg 已包含 ts 的全部规则与门禁，请勿同时指定 ts 与 ts-pkg（TS 包仓用 ts-pkg，WebView/Web 应用用 ts）")
	}
	return out, nil
}

func hasPreset(presets []string, target string) bool {
	for _, p := range presets {
		if p == target {
			return true
		}
	}
	return false
}

// composePreset 生成所选预设组合后的 guards.rules 列表与 [verify.<lang>] 块。
func composePreset(presets []string) (rules []string, verifyBlocks string) {
	seen := map[string]bool{}
	addRule := func(r string) {
		if !seen[r] {
			seen[r] = true
			rules = append(rules, r)
		}
	}
	for _, r := range commonPresetRules {
		addRule(r)
	}
	blocks := make([]string, 0, len(presets))
	for _, name := range presets {
		p, _ := lookupPreset(name)
		for _, r := range p.rules {
			addRule(r)
		}
		blocks = append(blocks, p.verifyBlock)
	}
	return rules, strings.Join(blocks, "\n\n")
}

func presetRulesLine(presets, rules []string) string {
	return "rules = [\"" + strings.Join(rules, "\", \"") + "\"]   # --preset " +
		strings.Join(presets, ",") + "（exdevai rules list 查看）"
}

// TOMLForPreset 返回 preset 组合对应的 exdevai.toml：
// spec 为空时返回内置默认模板；否则启用通用底座 + 所选语言规则，仅生成 [verify.docs] 与所选语言各自的 [verify.<lang>]。
func TOMLForPreset(spec string) ([]byte, error) {
	presets, err := ParsePresets(spec)
	if err != nil {
		return nil, err
	}
	if len(presets) == 0 {
		return TOML(), nil
	}
	rules, verifyBlocks := composePreset(presets)
	lines := strings.Split(string(TOML()), "\n")
	rulesIdx := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "# rules = [") {
			rulesIdx = i
			break
		}
	}
	if rulesIdx < 0 {
		return nil, errors.New("内置 exdevai.toml 模板缺少 guards.rules 注释行")
	}
	head := append([]string(nil), lines[:rulesIdx+1]...)
	head[rulesIdx] = presetRulesLine(presets, rules)
	head = append(head, `# rules_exclude = ["dist/**", "dist-playground/**"]   # 可选 POSIX glob：文件扫描类内置规则跳过匹配路径（git-lf 不受影响）`)
	prefix := ""
	if hasPreset(presets, PresetTSPkg) {
		prefix = "[project]\nconventions = [\"ts-pkg\", \"verdaccio-local\"]\n\n"
	}
	out := prefix + strings.Join(head, "\n") + "\n\n" + presetVerifyHeader + "\n\n" + verifyBlocks + "\n"
	return []byte(out), nil
}
