// Command exdevai 是跨平台多 AI 工程协作与治理 CLI：把协作规则编译成退出码级的机械硬约束。
//
// 退出码：0 通过或放行；1 违规 / 越界 / 门禁失败 / Git Hook 拦截；2 用法、配置或环境错误
// （hook agent-guard 的拦截固定为 2，供 Agent 回读 stderr）。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/governance"
	"github.com/guohub8080/exdevai/internal/handoff"
	"github.com/guohub8080/exdevai/internal/hooks"
	"github.com/guohub8080/exdevai/internal/templates"
	"github.com/guohub8080/exdevai/internal/upgrade"
	"github.com/guohub8080/exdevai/internal/verify"
)

// Version 是当前二进制的版本号。
const Version = "0.5.6"

const usageText = `exdevai —— 跨平台多 AI 工程协作与治理 CLI

用法:
  exdevai [--root <dir>] <子命令> [参数]

子命令:
  init [--hooks] [--activate-hooks] [--skill] [--agents] [--spec] [--all] [--preset go|rust|py|ts|ts-pkg[,...]] [--force]
        在仓库根幂等初始化治理脚手架（exdevai.toml / handoffs / .gitattributes / Git Hooks）；
        --skill 随仓写入 .agents/skills/exdevai/SKILL.md，--agents 生成极简 AGENTS.md 骨架，--spec 生成极简 spec/README.md 规格骨架，
        --all 等价于 --hooks --skill --agents --spec（激活钩子仍需显式 --activate-hooks）；
        --preset <go|rust|py|ts|ts-pkg[,...]> 按需组合语言预设（ts 面向 Web/WebView 应用，ts-pkg 面向 TypeScript npm 包并追加 Verdaccio 发包规范与 [verify.pack]；含 ts/ts-pkg 时追加 eslint.config.js；已有 exdevai.toml 不改动，仅提示）
  sync [--hooks] [--activate-hooks] [--skill] [--template] [--all]
        安全刷新托管脚手架（.githooks/*、项目级 Skill、handoffs 模板），绝不改动 exdevai.toml / AGENTS.md / spec/；
        省略目标标志时自动刷新仓库内已存在的托管文件，--all 等价于 --hooks --skill --template
  check [--no-strict-size] [--all-hits]
        执行 5 项机械治理检查（工单格式、验收矩阵、写锁不相交、AGENTS.md 上限、dev_temp 守卫）；
        勾选 guards.rules 后追加第 6 项内置局部硬约束（--all-hits 输出全部命中不截断）
  scope [ticket-path] [--commits sha1,sha2]
        校验改动集合（base..HEAD ∪ 工作区）是否全部落在工单 writable_paths 内
  verify <target> [--full] [--dir <subdir>] [-- <cmd> [args...]]
        执行 exdevai.toml 中 [verify.<target>] 的门禁步骤，原样透传退出码（自动叠加未入库的 dev_temp/exdevai.local.toml 本机环境覆盖、跨 worktree 步骤 inputs 指纹缓存与活跃工单 base_commit 增量命令 changed_cmd）；
        传入 --full（或 EXDEVAI_VERIFY_FULL=1）强制全量执行（跳过缓存读取、忽略 changed_cmd、优先执行 full_cmd 并在通过后刷新缓存）；
        传入 -- <cmd...> 时借用该目标的 lock / lock_timeout / low_priority / timeout / prepend_path / env 执行单条临时命令
  handoff status [--stale <dur>] [--json] | next [--json] | new <id> [--owner <name>] [--platforms a,b] [--write <glob,...>] [--depends a,b] | claim <id-or-path> [--owner <name>] [--worktree [<dir>]] [--branch <name>] [--commit] | doctor [--stale <dur>] [--json] | abort (<id-or-path> | --orphans) [--delete-branch] [--force] [--dry-run] | close <id-or-path> [--refresh-dependents] [--unlock-dependents] | sync-base [<id-or-path> | --all]
        工单状态机与并行协调：实时状态 / 可并行就绪集 / 签发 / 认领（按 worktree 绑定 git-dir/exdevai_ticket） / 烂尾体检（doctor） / 安全回收（abort） / 归档解锁 / 刷新 base_commit
  hook pre-commit | pre-push | agent-guard
        硬拦截钩子：暂存区写锁 / 禁止 AI git push / Agent PreToolUse 守卫
  knowledgebase index | search | show | add | inbox | publish | pull
        柔性填坑库：本机个人卡 > pull 共享缓存 > 二进制离线快照（支持 --local-only、publish 一键上传、pull 增量拉取无需重编）
  rules list
        表格打印全部内置局部硬约束（在 exdevai.toml 的 [guards] 用 rules = [...] 按需勾选）
  skill print | install [--dir <path>] [--force]
        内置官方 Skill：原样输出到 stdout / 安装到 ~/.agents/skills/exdevai
  upgrade [--check] [--force] [--repo <owner/name>] [--proxy <url|direct|env>] [--no-proxy]
        从 GitHub Releases 检查并自动升级预编译二进制（强校验 SHA-256、响应头+流式空闲超时不误杀慢速直连、支持独立代理开关，联动刷新全局 Skill 与共享知识库）
  version
        打印版本信息

选项:
  --root <dir>    显式指定仓库根（默认沿当前目录向上查找最近的 .git）
  -h, --help      打印本帮助；exdevai <子命令> -h 查看子命令用法

退出码:
  0 通过或放行    1 违规 / 越界 / 门禁失败 / Git Hook 拦截
  2 用法、配置或环境错误（hook agent-guard 的拦截固定为 2，原因见 stderr）

环境变量:
  EXDEVAI_TICKET=<id 或路径>   写锁指向的工单（优先于 worktree 本地 exdevai_ticket 绑定；未绑定且多张 IN_PROGRESS 时必须指定）
  EXDEVAI_ALLOW_PUSH=1         人类放行 git push（pre-push 与 agent-guard 共用）
  EXDEVAI_KNOWLEDGEBASE_DIR=<dir>
                               个人填坑库根目录（默认 ~/.exdevai/knowledgebase）
  EXDEVAI_SHARED_REPO=<owner/name>
                               knowledgebase publish / pull 的目标共享仓库（默认 guohub8080/exdevai）
  EXDEVAI_SHARED_CACHE_DIR=<dir>
                               knowledgebase pull 的远端共享卡缓存目录（默认 ~/.exdevai/shared-knowledgebase）
  EXDEVAI_NO_AUTO_UPGRADE=1    禁用常规命令的 6 小时冷却自动检查与无感自升级
  EXDEVAI_PROXY=<url|direct|env>
                               独立控制 exdevai 升级请求的代理（http/https/socks5/socks5h 地址，direct/none 强制直连，env 跟随系统代理）
  EXDEVAI_LOCKS_DIR=<dir>      verify 跨进程资源锁目录（默认 ~/.exdevai/locks）
  EXDEVAI_VERIFY_FULL=1        verify 强制全量模式（等价于 --full：跳过缓存读取、忽略 changed_cmd、优先执行 full_cmd）
  EXDEVAI_BASE_COMMIT=<sha>    verify 显式覆盖增量命令 changed_cmd 的 {{base_commit}} 基线提交（高于活跃工单自动解析）
  EXDEVAI_VERIFY_CACHE_DIR=<dir>
                               verify 跨 worktree 步骤指纹缓存目录（默认 <git-common-dir>/exdevai）
`

var commandUsage = map[string]string{
	"init":    "用法: exdevai init [--hooks] [--activate-hooks] [--skill] [--agents] [--spec] [--all] [--preset go|rust|py|ts|ts-pkg[,...]] [--force]",
	"sync":    "用法: exdevai sync [--hooks] [--activate-hooks] [--skill] [--template] [--all]",
	"check":   "用法: exdevai check [--no-strict-size] [--all-hits]",
	"scope":   "用法: exdevai scope [ticket-path] [--commits sha1,sha2]",
	"verify":  "用法: exdevai verify <target> [--full] [--dir <subdir>] [-- <cmd> [args...]]（--full 或 EXDEVAI_VERIFY_FULL=1 强制全量；可用 targets 见 exdevai.toml 的 [verify.<target>]）",
	"handoff": "用法: exdevai handoff status [--stale <dur>] [--json] | next [--json] | new <id> [--owner <name>] [--platforms any|macos,windows] [--write <glob,...>] [--depends <id1,id2>] | claim <id-or-path> [--owner <name>] [--worktree [<dir>]] [--branch <name>] [--commit] | doctor [--stale <dur>] [--json] | abort (<id-or-path> | --orphans) [--delete-branch] [--force] [--dry-run] | close <id-or-path> [--refresh-dependents] [--unlock-dependents] | sync-base [<id-or-path> | --all]",
	"hook":    "用法: exdevai hook <pre-commit|pre-push|agent-guard>",
	"knowledgebase": "用法: exdevai knowledgebase index [--inbox] [--local-only] | search <keyword...> [--local-only] | show [--inbox] [--local-only] <id...> | " +
		"add --title <标题> [--id <slug>] [--tags a,b] [--body <正文> | --body-file <path>] [--direct] | inbox <list | approve <id> | reject <id>> | " +
		"publish [--inbox] [--repo <owner/name>] [--branch <name>] [--pr] [--dry-run] <id> | pull [--repo <owner/name>] [--branch <name>]",
	"rules":   "用法: exdevai rules list",
	"skill":   "用法: exdevai skill print | install [--dir <path>] [--force]",
	"upgrade": "用法: exdevai upgrade [--check] [--force] [--repo <owner/name>] [--proxy <url|direct|env>] [--no-proxy]",
}

// repoFree 是不依赖 Git 仓库根的子命令：knowledgebase / rules / skill / upgrade 都能在任意目录下运行。
var repoFree = map[string]bool{"knowledgebase": true, "rules": true, "skill": true, "upgrade": true}

func main() {
	rawArgs := os.Args[1:]
	if shouldAutoUpgrade(rawArgs) {
		if ok, exePath := upgrade.MaybeAutoUpgrade(context.Background(), upgrade.AutoOptions{
			CurrentVersion: Version,
			ErrOut:         os.Stderr,
		}); ok {
			os.Exit(upgrade.ReExec(exePath, rawArgs, os.Stdin, os.Stdout, os.Stderr))
		}
	}
	var stdin io.Reader = os.Stdin
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		stdin = strings.NewReader("") // 终端下直接运行：没有管道输入，立即按空输入报错而不是挂起
	}
	os.Exit(run(rawArgs, stdin, os.Stdout, os.Stderr))
}

type cli struct {
	root      string
	stdin     io.Reader
	stdout    io.Writer
	stderr    io.Writer
	envTicket string // EXDEVAI_TICKET
	allowPush string // EXDEVAI_ALLOW_PUSH
}

// run 解析参数、分派子命令并映射退出码；返回值即进程退出码。
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root, args, err := extractRoot(args)
	if err != nil {
		return usageError(stderr, err)
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "[ERROR] 缺少子命令")
		fmt.Fprint(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "exdevai %s %s/%s\n", Version, runtime.GOOS, runtime.GOARCH)
		return 0
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usageText)
		return 0
	}
	command, rest := args[0], args[1:]
	usage, known := commandUsage[command]
	if !known {
		return usageError(stderr, fmt.Errorf("未知子命令 %q", command))
	}
	if wantsHelp(rest) {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if root == "" {
		located, locateErr := locateRoot(command)
		if locateErr != nil {
			if !repoFree[command] {
				return usageError(stderr, locateErr)
			}
		} else {
			root = located
		}
	}
	c := &cli{
		root:      root,
		stdin:     stdin,
		stdout:    stdout,
		stderr:    stderr,
		envTicket: strings.TrimSpace(os.Getenv("EXDEVAI_TICKET")),
		allowPush: strings.TrimSpace(os.Getenv("EXDEVAI_ALLOW_PUSH")),
	}
	switch command {
	case "init":
		return c.cmdInit(rest)
	case "sync":
		return c.cmdSync(rest)
	case "check":
		return c.cmdCheck(rest)
	case "scope":
		return c.cmdScope(rest)
	case "verify":
		return c.cmdVerify(rest)
	case "handoff":
		return c.cmdHandoff(rest)
	case "knowledgebase":
		return c.cmdKnowledgebase(rest)
	case "rules":
		return c.cmdRules(rest)
	case "skill":
		return c.cmdSkill(rest)
	case "upgrade":
		return c.cmdUpgrade(rest)
	default: // hook
		return c.cmdHook(rest)
	}
}

// usageError 打印 [ERROR] 与帮助提示，返回退出码 2。
func usageError(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "[ERROR] %v\n", err)
	fmt.Fprintln(stderr, "运行 exdevai --help 查看用法")
	return 2
}

// cliError 打印 [ERROR] 并返回退出码 2。
func cliError(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "[ERROR] %v\n", err)
	return 2
}

func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// extractRoot 从任意位置取出全局参数 --root（支持 --root <dir> 与 --root=<dir>），返回其余参数；遇 -- 停止扫描。
func extractRoot(args []string) (root string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		var value string
		switch {
		case a == "--root" || a == "-root":
			if i+1 >= len(args) {
				return "", nil, errors.New("--root 需要一个目录参数")
			}
			i++
			value = args[i]
		case strings.HasPrefix(a, "--root="):
			value = strings.TrimPrefix(a, "--root=")
		case strings.HasPrefix(a, "-root="):
			value = strings.TrimPrefix(a, "-root=")
		default:
			rest = append(rest, a)
			continue
		}
		if strings.TrimSpace(value) == "" {
			return "", nil, errors.New("--root 需要一个目录参数")
		}
		abs, err := filepath.Abs(value)
		if err != nil {
			return "", nil, err
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return "", nil, fmt.Errorf("--root 指定的目录不存在: %s", value)
		}
		root = abs
	}
	return root, rest, nil
}

// locateRoot 沿当前目录向上查找仓库根。hook 在非 Git 目录下退化为仅命令守卫（root 取当前目录）。
func locateRoot(command string) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, found, err := gitutil.FindRoot(cwd)
	if err != nil {
		return "", err
	}
	if !found {
		if command == "hook" {
			return cwd, nil
		}
		return "", errors.New("当前目录不在 Git 仓库内（未找到 .git）；请在仓库内运行或用 --root <dir> 指定仓库根")
	}
	return root, nil
}

func (c *cli) loadConfig() (*config.Config, error) {
	return config.Load(c.root)
}

func (c *cli) governanceOptions(cfg *config.Config) governance.Options {
	return governance.Options{
		Root: c.root, Cfg: cfg, Out: c.stdout, ErrW: c.stderr, EnvTicket: c.envTicket,
	}
}

// ---- 参数解析：选项允许出现在位置参数之后 ----

type option struct {
	name    string
	boolean bool
}

// parseOptions 拆分位置参数与选项；取值选项支持 --name value 与 --name=value，usage 用于报错提示。
func parseOptions(usage string, args []string, options []option) (map[string]string, []string, error) {
	specs := make(map[string]bool, len(options))
	for _, o := range options {
		specs[o.name] = o.boolean
	}
	values := map[string]string{}
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" { // 之后全部按位置参数处理
			positional = append(positional, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		name, inline, hasInline := strings.Cut(strings.TrimLeft(a, "-"), "=")
		isBool, ok := specs[name]
		if !ok {
			return nil, nil, fmt.Errorf("未知选项 %s（%s）", a, usage)
		}
		if isBool {
			if hasInline {
				return nil, nil, fmt.Errorf("选项 --%s 不接受值（%s）", name, usage)
			}
			values[name] = "true"
			continue
		}
		value := inline
		if !hasInline {
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("选项 --%s 需要一个值（%s）", name, usage)
			}
			i++
			value = args[i]
		}
		if strings.TrimSpace(value) == "" {
			return nil, nil, fmt.Errorf("选项 --%s 需要一个非空值（%s）", name, usage)
		}
		values[name] = value
	}
	return values, positional, nil
}

func flagOn(values map[string]string, name string) bool { return values[name] == "true" }

// parseClaimArgs 解析 handoff claim 的参数，支持可选值标志 --worktree [<dir>] 与 --worktree=<dir>。
func parseClaimArgs(usage string, args []string) (handoff.ClaimOptions, error) {
	var opts handoff.ClaimOptions
	var positional []string
	hasAnotherPositionalAfter := func(idx int) bool {
		for j := idx + 1; j < len(args); j++ {
			a := args[j]
			if a == "--" {
				return j+1 < len(args)
			}
			if a == "-" || !strings.HasPrefix(a, "-") {
				return true
			}
			name, _, hasInline := strings.Cut(strings.TrimLeft(a, "-"), "=")
			if (name == "owner" || name == "branch") && !hasInline {
				j++
			}
		}
		return false
	}
	consumeValue := func(name, inline string, hasInline bool, i int) (string, int, error) {
		val := inline
		if !hasInline {
			if i+1 >= len(args) {
				return "", i, fmt.Errorf("选项 --%s 需要一个值（%s）", name, usage)
			}
			i++
			val = args[i]
		}
		if strings.TrimSpace(val) == "" {
			return "", i, fmt.Errorf("选项 --%s 需要一个非空值（%s）", name, usage)
		}
		return val, i, nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		name, inline, hasInline := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "owner":
			val, nextI, err := consumeValue(name, inline, hasInline, i)
			if err != nil {
				return opts, err
			}
			opts.Owner = val
			i = nextI
		case "branch":
			val, nextI, err := consumeValue(name, inline, hasInline, i)
			if err != nil {
				return opts, err
			}
			opts.Branch = val
			i = nextI
		case "commit":
			if hasInline {
				return opts, fmt.Errorf("选项 --commit 不接受值（%s）", usage)
			}
			opts.Commit = true
		case "worktree":
			opts.Worktree = true
			if hasInline {
				if strings.TrimSpace(inline) == "" {
					return opts, fmt.Errorf("选项 --worktree 需要一个非空目录值（使用默认目录请省略 =，%s）", usage)
				}
				opts.Dir = inline
				continue
			}
			if i+1 < len(args) && (args[i+1] == "-" || !strings.HasPrefix(args[i+1], "-")) {
				if len(positional) > 0 || hasAnotherPositionalAfter(i+1) {
					if strings.TrimSpace(args[i+1]) == "" {
						return opts, fmt.Errorf("选项 --worktree 需要一个非空目录值（%s）", usage)
					}
					i++
					opts.Dir = args[i]
				}
			}
		default:
			return opts, fmt.Errorf("未知选项 %s（%s）", a, usage)
		}
	}
	if len(positional) != 1 {
		return opts, errors.New(usage)
	}
	if opts.Branch != "" && !opts.Worktree {
		return opts, fmt.Errorf("--branch 仅在与 --worktree 联用时有效（%s）", usage)
	}
	opts.Ref = positional[0]
	return opts, nil
}

// boolCode 把通过/不通过映射为退出码 0 / 1。
func boolCode(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

// ---- 子命令 ----

func (c *cli) cmdInit(args []string) int {
	values, positional, err := parseOptions(commandUsage["init"], args, []option{
		{name: "hooks", boolean: true}, {name: "activate-hooks", boolean: true},
		{name: "skill", boolean: true}, {name: "agents", boolean: true}, {name: "spec", boolean: true}, {name: "all", boolean: true},
		{name: "force", boolean: true}, {name: "preset"},
	})
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) > 0 {
		return cliError(c.stderr, fmt.Errorf("init 不接受位置参数 %q（%s）", positional[0], commandUsage["init"]))
	}
	// --all 等价于 --hooks --skill --agents --spec；不隐含 --activate-hooks，改动 git config 必须显式要求
	all := flagOn(values, "all")
	opt := templates.InitOptions{
		Hooks:         flagOn(values, "hooks") || flagOn(values, "activate-hooks") || all,
		ActivateHooks: flagOn(values, "activate-hooks"),
		Skill:         flagOn(values, "skill") || all,
		Agents:        flagOn(values, "agents") || all,
		Spec:          flagOn(values, "spec") || all,
		Force:         flagOn(values, "force"),
		Preset:        values["preset"],
	}
	if err := templates.Init(c.root, opt, c.stdout); err != nil {
		return cliError(c.stderr, err)
	}
	return 0
}

func (c *cli) cmdSync(args []string) int {
	values, positional, err := parseOptions(commandUsage["sync"], args, []option{
		{name: "hooks", boolean: true},
		{name: "activate-hooks", boolean: true},
		{name: "skill", boolean: true},
		{name: "template", boolean: true},
		{name: "all", boolean: true},
	})
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) > 0 {
		return cliError(c.stderr, fmt.Errorf("sync 不接受位置参数 %q（%s）", positional[0], commandUsage["sync"]))
	}
	opt := templates.SyncOptions{
		Hooks:         flagOn(values, "hooks") || flagOn(values, "activate-hooks"),
		ActivateHooks: flagOn(values, "activate-hooks"),
		Skill:         flagOn(values, "skill"),
		Template:      flagOn(values, "template"),
		All:           flagOn(values, "all"),
	}
	if err := templates.Sync(c.root, opt, c.stdout); err != nil {
		return cliError(c.stderr, err)
	}
	return 0
}

func (c *cli) cmdCheck(args []string) int {
	values, positional, err := parseOptions(commandUsage["check"], args, []option{
		{name: "no-strict-size", boolean: true},
		{name: "all-hits", boolean: true},
	})
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) > 0 {
		return cliError(c.stderr, fmt.Errorf("check 不接受位置参数 %q（%s）", positional[0], commandUsage["check"]))
	}
	cfg, err := c.loadConfig()
	if err != nil {
		return cliError(c.stderr, err)
	}
	opts := c.governanceOptions(cfg)
	opts.NoStrictSize = flagOn(values, "no-strict-size")
	opts.AllHits = flagOn(values, "all-hits")
	ok, err := governance.Check(opts)
	if err != nil {
		return cliError(c.stderr, err)
	}
	return boolCode(ok)
}

func (c *cli) cmdScope(args []string) int {
	values, positional, err := parseOptions(commandUsage["scope"], args, []option{{name: "commits"}})
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) > 1 {
		return cliError(c.stderr, fmt.Errorf("scope 至多接受一个工单路径，收到 %d 个（%s）", len(positional), commandUsage["scope"]))
	}
	cfg, err := c.loadConfig()
	if err != nil {
		return cliError(c.stderr, err)
	}
	opts := c.governanceOptions(cfg)
	opts.Commits = handoff.SplitList(values["commits"])
	if len(positional) == 1 {
		opts.Ticket = positional[0]
	}
	ok, err := governance.Scope(opts)
	if err != nil {
		return cliError(c.stderr, err)
	}
	return boolCode(ok)
}

func (c *cli) cmdVerify(args []string) int {
	before := args
	var execArgs []string
	hasSep := false
	for i, a := range args {
		if a == "--" {
			before = args[:i]
			execArgs = args[i+1:]
			hasSep = true
			break
		}
	}
	values, positional, err := parseOptions(commandUsage["verify"], before, []option{{name: "dir"}, {name: "full", boolean: true}})
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) != 1 {
		return cliError(c.stderr, errors.New(commandUsage["verify"]))
	}
	if !hasSep && values["dir"] != "" {
		return cliError(c.stderr, fmt.Errorf("--dir 仅在与 -- <cmd...> 联用时有效（%s）", commandUsage["verify"]))
	}
	if hasSep && len(execArgs) == 0 {
		return cliError(c.stderr, fmt.Errorf("-- 之后缺少要执行的命令（%s）", commandUsage["verify"]))
	}
	cfg, err := c.loadConfig()
	if err != nil {
		return cliError(c.stderr, err)
	}
	var code int
	if hasSep {
		code, err = verify.RunExec(c.root, cfg, positional[0], values["dir"], execArgs, c.stdout, c.stderr)
	} else {
		code, err = verify.RunWithOptions(c.root, cfg, positional[0], verify.Options{
			Full:      flagOn(values, "full"),
			EnvTicket: c.envTicket,
		}, c.stdout, c.stderr)
	}
	if err != nil {
		return cliError(c.stderr, err)
	}
	return code
}

func parseOptionalStale(raw, usage string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("选项 --stale 须为正时长（如 30m、2h），收到 %q（%s）", raw, usage)
	}
	return d, nil
}

func (c *cli) cmdHandoff(args []string) int {
	if len(args) == 0 {
		return cliError(c.stderr, errors.New(commandUsage["handoff"]))
	}
	sub, rest := args[0], args[1:]
	var err error
	switch sub {
	case "status":
		usage := "用法: exdevai handoff status [--stale <dur>] [--json]"
		values, positional, perr := parseOptions(usage, rest, []option{{name: "stale"}, {name: "json", boolean: true}})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("handoff status 不接受参数 %q（%s）", positional[0], usage))
		}
		stale, serr := parseOptionalStale(values["stale"], usage)
		if serr != nil {
			return cliError(c.stderr, serr)
		}
		err = handoff.StatusWithOptions(c.root, handoff.StatusOptions{
			Stale: stale,
			JSON:  flagOn(values, "json"),
		}, c.stdout)
	case "next":
		usage := "用法: exdevai handoff next [--json]"
		values, positional, perr := parseOptions(usage, rest, []option{{name: "json", boolean: true}})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("handoff next 不接受参数 %q（%s）", positional[0], usage))
		}
		err = handoff.Next(c.root, handoff.NextOptions{JSON: flagOn(values, "json")}, c.stdout)
	case "doctor":
		usage := "用法: exdevai handoff doctor [--stale <dur>] [--json]"
		values, positional, perr := parseOptions(usage, rest, []option{{name: "stale"}, {name: "json", boolean: true}})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("handoff doctor 不接受参数 %q（%s）", positional[0], usage))
		}
		stale, serr := parseOptionalStale(values["stale"], usage)
		if serr != nil {
			return cliError(c.stderr, serr)
		}
		healthy, derr := handoff.Doctor(c.root, handoff.DoctorOptions{
			Stale: stale,
			JSON:  flagOn(values, "json"),
		}, c.stdout)
		if derr != nil {
			return cliError(c.stderr, derr)
		}
		return boolCode(healthy)
	case "abort":
		usage := "用法: exdevai handoff abort (<id-or-path> | --orphans) [--delete-branch] [--force] [--dry-run]"
		values, positional, perr := parseOptions(usage, rest, []option{
			{name: "orphans", boolean: true},
			{name: "delete-branch", boolean: true},
			{name: "force", boolean: true},
			{name: "dry-run", boolean: true},
		})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		orphans := flagOn(values, "orphans")
		if (orphans && len(positional) > 0) || (!orphans && len(positional) != 1) {
			return cliError(c.stderr, errors.New(usage))
		}
		ref := ""
		if len(positional) == 1 {
			ref = positional[0]
		}
		blocked, aerr := handoff.Abort(c.root, handoff.AbortOptions{
			Ref:          ref,
			Orphans:      orphans,
			DeleteBranch: flagOn(values, "delete-branch"),
			Force:        flagOn(values, "force"),
			DryRun:       flagOn(values, "dry-run"),
		}, c.stdout, c.stderr)
		if aerr != nil {
			return cliError(c.stderr, aerr)
		}
		if blocked {
			return 1
		}
		return 0
	case "new":
		usage := "用法: exdevai handoff new <id> [--owner <name>] [--platforms any|macos,windows] [--write <glob,...>] [--depends <id1,id2>]"
		values, positional, perr := parseOptions(usage, rest, []option{{name: "owner"}, {name: "platforms"}, {name: "write"}, {name: "depends"}})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		if len(positional) != 1 {
			return cliError(c.stderr, errors.New(usage))
		}
		err = handoff.New(c.root, handoff.NewOptions{
			ID:        positional[0],
			Owner:     values["owner"],
			Platforms: handoff.SplitList(values["platforms"]),
			Write:     handoff.SplitList(values["write"]),
			Depends:   handoff.SplitList(values["depends"]),
		}, c.stdout)
	case "claim":
		usage := "用法: exdevai handoff claim <id-or-path> [--owner <name>] [--worktree [<dir>]] [--branch <name>] [--commit]"
		opts, perr := parseClaimArgs(usage, rest)
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		err = handoff.Claim(c.root, opts, c.stdout)
	case "close":
		usage := "用法: exdevai handoff close <id-or-path> [--refresh-dependents] [--unlock-dependents]"
		values, positional, perr := parseOptions(usage, rest, []option{
			{name: "refresh-dependents", boolean: true},
			{name: "unlock-dependents", boolean: true},
		})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		if len(positional) != 1 {
			return cliError(c.stderr, errors.New(usage))
		}
		err = handoff.CloseWithOptions(c.root, positional[0], handoff.CloseOptions{
			RefreshDependents: flagOn(values, "refresh-dependents"),
			UnlockDependents:  flagOn(values, "unlock-dependents"),
		}, c.stdout)
	case "sync-base":
		usage := "用法: exdevai handoff sync-base [<id-or-path> | --all]"
		values, positional, perr := parseOptions(usage, rest, []option{{name: "all", boolean: true}})
		if perr != nil {
			return cliError(c.stderr, perr)
		}
		all := flagOn(values, "all")
		if (all && len(positional) > 0) || (!all && len(positional) != 1) {
			return cliError(c.stderr, errors.New(usage))
		}
		ref := ""
		if len(positional) == 1 {
			ref = positional[0]
		}
		err = handoff.SyncBase(c.root, ref, all, c.stdout)
	default:
		return cliError(c.stderr, fmt.Errorf("未知 handoff 子命令 %q（%s）", sub, commandUsage["handoff"]))
	}
	if err != nil {
		return cliError(c.stderr, err)
	}
	return 0
}

func (c *cli) cmdHook(args []string) int {
	if len(args) == 0 {
		return cliError(c.stderr, errors.New(commandUsage["hook"]))
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "pre-commit", "pre-push", "agent-guard":
	default:
		return cliError(c.stderr, fmt.Errorf("未知 hook 类型 %q（%s）", sub, commandUsage["hook"]))
	}
	// Git 会向 pre-commit / pre-push 传入位置参数：一律忽略；agent-guard 只读 stdin
	if len(rest) > 0 && sub == "agent-guard" {
		return cliError(c.stderr, fmt.Errorf("hook agent-guard 不接受参数 %q（%s）", rest[0], commandUsage["hook"]))
	}
	cfg, err := c.loadConfig()
	if err != nil {
		return cliError(c.stderr, err)
	}
	repo, err := gitutil.IsRepo(c.root)
	if err != nil {
		return cliError(c.stderr, err)
	}
	opts := hooks.Options{
		Root: c.root, Repo: repo, Cfg: cfg, In: c.stdin, Out: c.stdout, ErrW: c.stderr,
		EnvTicket: c.envTicket, AllowPush: c.allowPush,
	}
	var blocked bool
	switch sub {
	case "pre-commit":
		blocked, err = hooks.PreCommit(opts)
	case "pre-push":
		blocked, err = hooks.PrePush(opts)
	default:
		blocked, err = hooks.AgentGuard(opts)
	}
	if err != nil {
		return cliError(c.stderr, err)
	}
	if !blocked {
		return 0
	}
	if sub == "agent-guard" {
		return 2 // 对齐 Claude Code / Antigravity PreToolUse：exit 2 拦截并把 stderr 反馈给模型
	}
	return 1
}
