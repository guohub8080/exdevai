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
	"runtime"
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
	Spec          bool   // 在仓库生成极简 spec/README.md 技术规格大纲骨架
	Force         bool   // 覆盖已存在的脚手架文件
	Preset        string // 语言预设，支持逗号组合（go / rust / py / ts / ts-pkg，如 "rust,ts"）
}

// SyncOptions 是 exdevai sync 的选项。
// 无论如何绝不改动 exdevai.toml、AGENTS.md、spec/、.gitignore 与活跃工单；
// 未传任何目标标志时，仅自动刷新仓库内已存在的托管脚手架文件。
type SyncOptions struct {
	Hooks         bool // 刷新或补齐 .githooks/pre-commit 与 .githooks/pre-push（0755）
	ActivateHooks bool // 同步钩子并写入 git config core.hooksPath .githooks（隐含 Hooks）
	Skill         bool // 刷新或补齐 .agents/skills/exdevai/SKILL.md
	Template      bool // 刷新或补齐 handoffs/TEMPLATE.md 与 handoffs/README.md
	All           bool // 等价于 Hooks + Skill + Template（不隐含 ActivateHooks）
}

const (
	// SkillRel 是项目级 Skill 在目标仓库内的相对路径：克隆该仓库的 AI 打开即可发现。
	SkillRel = ".agents/skills/exdevai/" + SkillFileName
	// AgentsFile 是 AGENTS.md 骨架在目标仓库根的文件名。
	AgentsFile = "AGENTS.md"
	// SpecRel 是技术规格大纲骨架在目标仓库内的相对路径。
	SpecRel = "spec/README.md"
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

// SpecREADME 返回内置的极简技术规格大纲骨架（assets/spec/README.md，≤ 30 行），
// 供新项目初始化 spec/ 权威规格源；已有的 spec/README.md 不会被它覆盖。
func SpecREADME() []byte { return asset("spec/README.md") }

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
	presets, err := ParsePresets(opt.Preset)
	if err != nil {
		return err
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
	if hasPreset(presets, PresetTS) || hasPreset(presets, PresetTSPkg) {
		files = append(files, scaffold{"eslint.config.js", ESLintConfigTS(), 0o644})
	}
	if opt.Skill {
		files = append(files, scaffold{SkillRel, SkillMD(), 0o644})
	}
	if opt.Agents {
		files = append(files, scaffold{AgentsFile, AgentsMD(), 0o644})
	}
	if opt.Spec {
		files = append(files, scaffold{SpecRel, SpecREADME(), 0o644})
	}
	if opt.Hooks {
		files = append(files,
			scaffold{".githooks/pre-commit", PreCommit(), 0o755},
			scaffold{".githooks/pre-push", PrePush(), 0o755},
		)
	}
	selective := opt.Hooks || opt.Skill || opt.Agents || opt.Spec
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f.rel))
		info, statErr := os.Lstat(path)
		switch {
		case statErr == nil && !opt.Force:
			fmt.Fprintf(out, "[INFO] 已存在，跳过: %s\n", f.rel)
			if f.rel == "exdevai.toml" && len(presets) > 0 {
				rules, verifyBlocks := composePreset(presets)
				fmt.Fprintf(out, "[INFO] 预设 %s 未改动已有 exdevai.toml；请手动在 [guards] 加入 %s，并按需追加:\n%s\n",
					strings.Join(presets, ","), presetRulesLine(presets, rules), verifyBlocks)
			}
			continue
		case statErr == nil && opt.Force && f.rel == "exdevai.toml" && !info.IsDir() && selective && opt.Preset == "":
			fmt.Fprintln(out, "[INFO] 已保留现有配置: exdevai.toml（仅在裸执行 exdevai init --force 或搭配 --preset 时覆盖；刷新托管脚手架请使用 exdevai sync）")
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

// Sync 安全刷新托管脚手架（Git Hooks、项目级 Skill、工单模板），绝不触碰 exdevai.toml / AGENTS.md / spec/。
func Sync(root string, opt SyncOptions, out io.Writer) error {
	if opt.ActivateHooks {
		opt.Hooks = true
	}
	if opt.All {
		opt.Hooks = true
		opt.Skill = true
		opt.Template = true
	}
	explicit := opt.Hooks || opt.Skill || opt.Template
	var files []scaffold
	if explicit {
		if opt.Template {
			files = append(files,
				scaffold{"handoffs/README.md", HandoffREADME(), 0o644},
				scaffold{"handoffs/TEMPLATE.md", HandoffTemplate(), 0o644},
			)
		}
		if opt.Skill {
			files = append(files, scaffold{SkillRel, SkillMD(), 0o644})
		}
		if opt.Hooks {
			files = append(files,
				scaffold{".githooks/pre-commit", PreCommit(), 0o755},
				scaffold{".githooks/pre-push", PrePush(), 0o755},
			)
		}
	} else {
		for _, cand := range []scaffold{
			{"handoffs/README.md", HandoffREADME(), 0o644},
			{"handoffs/TEMPLATE.md", HandoffTemplate(), 0o644},
			{SkillRel, SkillMD(), 0o644},
		} {
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(cand.rel))); err == nil {
				files = append(files, cand)
			}
		}
		_, pcErr := os.Lstat(filepath.Join(root, ".githooks", "pre-commit"))
		_, ppErr := os.Lstat(filepath.Join(root, ".githooks", "pre-push"))
		if pcErr == nil || ppErr == nil {
			files = append(files,
				scaffold{".githooks/pre-commit", PreCommit(), 0o755},
				scaffold{".githooks/pre-push", PrePush(), 0o755},
			)
		}
		if len(files) == 0 {
			fmt.Fprintln(out, "[INFO] 未检测到已安装的托管脚手架（如需全量刷新或补齐请加 --all，或首次接入执行 exdevai init）")
			return nil
		}
	}
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f.rel))
		info, statErr := os.Lstat(path)
		if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
			return fmt.Errorf("检查 %s: %w", f.rel, statErr)
		}
		if statErr == nil {
			if info.IsDir() {
				return fmt.Errorf("目标路径被目录占用: %s", f.rel)
			}
			cur, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("读取 %s: %w", f.rel, err)
			}
			permOK := f.mode&0o111 == 0 || runtime.GOOS == "windows" || info.Mode().Perm()&0o111 == 0o111
			if bytes.Equal(cur, f.data) && permOK {
				fmt.Fprintf(out, "[INFO] 已是最新，跳过: %s\n", f.rel)
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("创建目录: %w", err)
		}
		if err := os.WriteFile(path, f.data, f.mode); err != nil {
			return fmt.Errorf("写入 %s: %w", f.rel, err)
		}
		if f.mode&0o111 != 0 {
			if err := os.Chmod(path, f.mode); err != nil {
				return fmt.Errorf("设置 %s 可执行位: %w", f.rel, err)
			}
		}
		if statErr == nil {
			fmt.Fprintf(out, "[OK] 已同步: %s\n", f.rel)
		} else {
			fmt.Fprintf(out, "[OK] 已创建: %s\n", f.rel)
		}
	}
	if opt.ActivateHooks {
		if err := gitutil.SetConfig(root, "core.hooksPath", ".githooks"); err != nil {
			return fmt.Errorf("激活 Git Hooks 失败: %w", err)
		}
		fmt.Fprintln(out, "[OK] 已激活 Git Hooks: git config core.hooksPath .githooks")
	}
	fmt.Fprintln(out, "[OK] exdevai 脚手架同步完成（未改动 exdevai.toml / AGENTS.md / spec/）")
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
