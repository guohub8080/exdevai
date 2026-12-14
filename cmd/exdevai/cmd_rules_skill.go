package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/guohub8080/exdevai/internal/rules"
	"github.com/guohub8080/exdevai/internal/templates"
)

const (
	skillPrintUsage   = "用法: exdevai skill print"
	skillInstallUsage = "用法: exdevai skill install [--dir <path>] [--force]"
)

// cmdRules 实现 rules list：表格打印全部内置局部硬约束；
// 能定位到仓库时附上本仓已勾选的规则（配置读不了也不阻断清单，只提示去看 check 的详情）。
func (c *cli) cmdRules(args []string) int {
	_, positional, err := parseOptions(commandUsage["rules"], args, nil)
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) != 1 || positional[0] != "list" {
		return cliError(c.stderr, errors.New(commandUsage["rules"]))
	}
	rules.List(c.stdout)
	if c.root == "" {
		return 0
	}
	cfg, err := c.loadConfig()
	switch {
	case err != nil:
		fmt.Fprintf(c.stdout, "[INFO] 当前仓库的 exdevai.toml 无法读取（详情见 exdevai check）: %v\n", err)
	case len(cfg.Guards.Rules) == 0:
		fmt.Fprintln(c.stdout, "[INFO] 当前仓库未勾选任何内置规则（在 exdevai.toml 的 [guards] 写入 rules = [...] 启用）")
	default:
		fmt.Fprintf(c.stdout, "[INFO] 当前仓库已勾选 %d 条: %s\n", len(cfg.Guards.Rules), strings.Join(cfg.Guards.Rules, ", "))
	}
	if err == nil && len(cfg.Project.Conventions) > 0 {
		fmt.Fprintf(c.stdout, "[INFO] 当前仓库自选规范: %s\n", strings.Join(cfg.Project.Conventions, ", "))
	}
	return 0
}

// cmdSkill 实现 skill print（把内置 SKILL.md 原样输出到 stdout）与
// skill install（写入 <dir>/SKILL.md，默认 ~/.agents/skills/exdevai，已存在时幂等跳过）。
func (c *cli) cmdSkill(args []string) int {
	if len(args) == 0 {
		return cliError(c.stderr, errors.New(commandUsage["skill"]))
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "print":
		if _, positional, err := parseOptions(skillPrintUsage, rest, nil); err != nil {
			return cliError(c.stderr, err)
		} else if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("skill print 不接受参数 %q（%s）", positional[0], skillPrintUsage))
		}
		if _, err := c.stdout.Write(templates.SkillMD()); err != nil {
			return cliError(c.stderr, err)
		}
		return 0
	case "install":
		values, positional, err := parseOptions(skillInstallUsage, rest, []option{{name: "dir"}, {name: "force", boolean: true}})
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("skill install 不接受位置参数 %q（%s）", positional[0], skillInstallUsage))
		}
		dir := values["dir"]
		if dir == "" {
			if dir, err = templates.DefaultSkillDir(os.UserHomeDir); err != nil {
				return cliError(c.stderr, err)
			}
		}
		if _, err := templates.SkillInstall(dir, flagOn(values, "force"), c.stdout); err != nil {
			return cliError(c.stderr, err)
		}
		return 0
	default:
		return cliError(c.stderr, fmt.Errorf("未知 skill 子命令 %q（%s）", sub, commandUsage["skill"]))
	}
}
