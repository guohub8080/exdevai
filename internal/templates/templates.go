// Package templates 内置 exdevai init 所需的全部脚手架模板与官方 Skill（//go:embed），
// 并实现两者各自的幂等落盘：已存在的文件绝不静默覆盖。
package templates

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/guohub8080/exdevai/internal/gitutil"
)

//go:embed assets
var embedded embed.FS

// InitOptions 是 exdevai init 的选项。
type InitOptions struct {
	Hooks         bool   // 生成 .githooks/pre-commit 与 .githooks/pre-push（0755）
	ActivateHooks bool   // 同时写入 git config core.hooksPath .githooks（隐含 Hooks）
	Skill         bool   // 把内置 SKILL.md 随仓写入 .agents/skills/exdevai/SKILL.md
	Agents        bool   // 在仓库根生成极简 AGENTS.md 骨架
	Force         bool   // 覆盖已存在的脚手架文件
	Preset        string // 语言预设（目前仅 "ts"）：追加 eslint.config.js、启用 ts-* 规则并写入 [verify.ts]
}

// PresetTS 是 TypeScript 预设名。
const PresetTS = "ts"

const (
	// SkillRel 是项目级 Skill 在目标仓库内的相对路径：克隆该仓库的 AI 打开即可发现。
	SkillRel = ".agents/skills/exdevai/" + SkillFileName
	// AgentsFile 是 AGENTS.md 骨架在目标仓库根的文件名。
	AgentsFile = "AGENTS.md"
)

// TOML 返回内置的 exdevai.toml 模板。
func TOML() []byte { return asset("exdevai.toml") }

// Gitattributes 返回内置的 .gitattributes 模板。
func Gitattributes() []byte { return asset("gitattributes") }

// HandoffREADME 返回内置的 handoffs/README.md 模板。
func HandoffREADME() []byte { return asset("handoffs/README.md") }

// HandoffTemplate 返回内置的 handoffs/TEMPLATE.md（新工单的母版）。
func HandoffTemplate() []byte { return asset("handoffs/TEMPLATE.md") }

// AgentsMD 返回内置的极简通用 AGENTS.md 骨架（assets/AGENTS.md，≤ 45 行），
// 供新项目冷启动；已有的项目宪法不会被它覆盖。
func AgentsMD() []byte { return asset("AGENTS.md") }

// tsRules 是 ts 预设启用的内置规则。
var tsRules = []string{
	"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
	"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
}

const tsVerifyBlock = `
# TypeScript 门禁：由 --preset ts 生成
[verify.ts]
steps = [
  { cmd = "npx eslint ." },
  { cmd = "npx tsc --noEmit" },
]
`

// tsRulesLine 返回启用 ts 预设规则的 guards.rules 配置行。
func tsRulesLine() string {
	return "rules = [\"" + strings.Join(tsRules, "\", \"") + "\"]   # --preset ts：TypeScript 约束（exdevai rules list 查看）"
}

// TOMLForPreset 返回 preset 对应的 exdevai.toml：在基础模板上启用预设规则并追加预设的 [verify.*] 节。
func TOMLForPreset(preset string) ([]byte, error) {
	if preset == "" {
		return TOML(), nil
	}
	if preset != PresetTS {
		return nil, fmt.Errorf("未知预设 %q（目前仅支持 ts）", preset)
	}
	lines := strings.Split(string(TOML()), "\n")
	replaced := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "# rules = [") {
			lines[i] = tsRulesLine()
			replaced = true
			break
		}
	}
	if !replaced {
		return nil, errors.New("内置 exdevai.toml 模板缺少 guards.rules 注释行")
	}
	return []byte(strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n" + tsVerifyBlock), nil
}

// ESLintConfigTS 返回 ts 预设的 eslint.config.js。
func ESLintConfigTS() []byte { return asset("ts/eslint.config.js") }

// PreCommit / PrePush 返回内置 Git Hook 脚本。
func PreCommit() []byte { return asset("githooks/pre-commit") }

func PrePush() []byte { return asset("githooks/pre-push") }

// asset 读取内置模板并统一为 LF 行尾（嵌入内容会随检出平台的 autocrlf 而变化）。
func asset(name string) []byte {
	data, err := embedded.ReadFile("assets/" + name)
	if err != nil {
		panic("exdevai/templates: 缺少内置模板 " + name) // 编译期已保证存在
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

type scaffold struct {
	rel  string
	data []byte
	mode fs.FileMode
}

// Init 在仓库根幂等初始化治理脚手架，逐行打印结果；任何写入失败都返回错误。
func Init(root string, opt InitOptions, out io.Writer) error {
	if opt.ActivateHooks {
		opt.Hooks = true
	}
	toml, err := TOMLForPreset(opt.Preset)
	if err != nil {
		return err
	}
	files := []scaffold{
		{"exdevai.toml", toml, 0o644},
		{"handoffs/README.md", HandoffREADME(), 0o644},
		{"handoffs/TEMPLATE.md", HandoffTemplate(), 0o644},
		{"handoffs/active/.gitkeep", nil, 0o644},
		{"handoffs/archive/.gitkeep", nil, 0o644},
		{".gitattributes", Gitattributes(), 0o644},
	}
	if opt.Preset == PresetTS {
		files = append(files, scaffold{"eslint.config.js", ESLintConfigTS(), 0o644})
	}
	if opt.Skill {
		files = append(files, scaffold{SkillRel, SkillMD(), 0o644})
	}
	if opt.Agents {
		files = append(files, scaffold{AgentsFile, AgentsMD(), 0o644})
	}
	if opt.Hooks {
		files = append(files,
			scaffold{".githooks/pre-commit", PreCommit(), 0o755},
			scaffold{".githooks/pre-push", PrePush(), 0o755},
		)
	}
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f.rel))
		_, statErr := os.Lstat(path)
		switch {
		case statErr == nil && !opt.Force:
			fmt.Fprintf(out, "[INFO] 已存在，跳过: %s\n", f.rel)
			if f.rel == "exdevai.toml" && opt.Preset == PresetTS {
				fmt.Fprintf(out, "[INFO] 预设 ts 未改动已有 exdevai.toml；请手动在 [guards] 加入 %s，并追加:%s", tsRulesLine(), tsVerifyBlock)
			}
			continue
		case statErr != nil && !errors.Is(statErr, fs.ErrNotExist):
			return fmt.Errorf("检查 %s: %w", f.rel, statErr)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("创建目录: %w", err)
		}
		if err := os.WriteFile(path, f.data, f.mode); err != nil {
			return fmt.Errorf("写入 %s: %w", f.rel, err)
		}
		// WriteFile 不会改动已存在文件的权限位：--force 覆盖钩子后补一次 chmod
		if f.mode&0o111 != 0 {
			if err := os.Chmod(path, f.mode); err != nil {
				return fmt.Errorf("设置 %s 可执行位: %w", f.rel, err)
			}
		}
		if statErr == nil {
			fmt.Fprintf(out, "[OK] 已覆盖: %s\n", f.rel)
		} else {
			fmt.Fprintf(out, "[OK] 已创建: %s\n", f.rel)
		}
	}
	if err := ensureGitignore(root, out); err != nil {
		return err
	}
	if opt.Hooks {
		if opt.ActivateHooks {
			if err := gitutil.SetConfig(root, "core.hooksPath", ".githooks"); err != nil {
				return fmt.Errorf("激活 Git Hooks 失败: %w", err)
			}
			fmt.Fprintln(out, "[OK] 已激活 Git Hooks: git config core.hooksPath .githooks")
		} else {
			fmt.Fprintln(out, "[INFO] 请执行以激活 Git Hooks: git config core.hooksPath .githooks")
		}
	}
	fmt.Fprintf(out, "[OK] exdevai 初始化完成: %s\n", root)
	return nil
}

// ensureGitignore 保证根 .gitignore 含 dev_temp/ 规则：缺失文件则创建，已有文件缺规则则在末尾追加一行，
// 其余内容与行尾风格（LF / CRLF）原样保留。
func ensureGitignore(root string, out io.Writer) error {
	path := filepath.Join(root, ".gitignore")
	data, err := os.ReadFile(path)
	const perm fs.FileMode = 0o644
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.WriteFile(path, []byte("dev_temp/\n"), perm); err != nil {
			return fmt.Errorf("创建 .gitignore: %w", err)
		}
		fmt.Fprintln(out, "[OK] 已创建: .gitignore（含 dev_temp/ 规则）")
	case err != nil:
		return fmt.Errorf("读取 .gitignore: %w", err)
	case gitutil.GitignoreHas(data, "dev_temp"):
		fmt.Fprintln(out, "[INFO] .gitignore 已含 dev_temp 忽略规则，跳过")
	default:
		nl := []byte("\n")
		if bytes.Contains(data, []byte("\r\n")) {
			nl = []byte("\r\n")
		}
		next := append([]byte{}, data...)
		if len(next) > 0 && next[len(next)-1] != '\n' {
			next = append(next, nl...)
		}
		next = append(next, "dev_temp/"...)
		next = append(next, nl...)
		mode := perm
		if info, statErr := os.Stat(path); statErr == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(path, next, mode); err != nil {
			return fmt.Errorf("追加 .gitignore: %w", err)
		}
		fmt.Fprintln(out, "[OK] 已追加 dev_temp/ 规则: .gitignore")
	}
	return nil
}
