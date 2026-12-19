package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/guohub8080/exdevai/internal/upgrade"
)

// cmdUpgrade 实现 exdevai upgrade [--check] [--force] [--repo <owner/name>] [--proxy <url|direct|env>] [--no-proxy]。
// 与 Git 仓库无关，可在任意目录运行。
func (c *cli) cmdUpgrade(args []string) int {
	usage := commandUsage["upgrade"]
	values, positional, err := parseOptions(usage, args, []option{
		{name: "check", boolean: true},
		{name: "force", boolean: true},
		{name: "repo"},
		{name: "proxy"},
		{name: "no-proxy", boolean: true},
	})
	if err != nil {
		return cliError(c.stderr, err)
	}
	if len(positional) > 0 {
		return cliError(c.stderr, fmt.Errorf("upgrade 不接受位置参数 %q（%s）", positional[0], usage))
	}
	_, err = upgrade.Run(context.Background(), upgrade.Options{
		CurrentVersion: Version,
		Repo:           values["repo"],
		CheckOnly:      flagOn(values, "check"),
		Force:          flagOn(values, "force"),
		Proxy:          values["proxy"],
		NoProxy:        flagOn(values, "no-proxy"),
		Out:            c.stdout,
	})
	if err == nil {
		return 0
	}
	var opErr *upgrade.OpError
	if errors.As(err, &opErr) {
		fmt.Fprintf(c.stderr, "[FAIL] %v\n", err)
		return 1
	}
	var uErr *upgrade.UsageError
	if errors.As(err, &uErr) {
		err = fmt.Errorf("%v（%s）", err, usage)
	}
	return cliError(c.stderr, err)
}

// shouldAutoUpgrade 判断当前命令行调用是否允许触发冷却期自动版本检查与升级：
// hook / upgrade / version / skill print / --json 机读管道 / 帮助与用法错误一律豁免。
func shouldAutoUpgrade(rawArgs []string) bool {
	_, args, err := extractRoot(rawArgs)
	if err != nil || len(args) == 0 {
		return false
	}
	cmd, rest := args[0], args[1:]
	if wantsHelp(args) || wantsHelp(rest) {
		return false
	}
	for _, a := range rest {
		if a == "--" {
			break
		}
		if a == "--json" {
			return false
		}
	}
	switch cmd {
	case "init", "sync", "check", "scope", "verify", "handoff", "knowledgebase", "rules":
		return true
	case "skill":
		return len(rest) > 0 && rest[0] == "install"
	default:
		return false
	}
}
