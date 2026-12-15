package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/guohub8080/exdevai/internal/knowledgebase"
)

// knowledgebaseSubUsage 是 knowledgebase 各子命令的用法（报错时原样提示）。
var knowledgebaseSubUsage = map[string]string{
	"index":  "用法: exdevai knowledgebase index [--inbox] [--local-only] [--dir <path>] [--shared-dir <path>]",
	"search": "用法: exdevai knowledgebase search <keyword...> [--local-only] [--dir <path>] [--shared-dir <path>]",
	"show":   "用法: exdevai knowledgebase show [--inbox] [--local-only] [--dir <path>] [--shared-dir <path>] <id...>",
	"add": "用法: exdevai knowledgebase add --title <标题> [--id <slug>] [--tags a,b] [--body <正文> | --body-file <path>] " +
		"[--direct] [--dir <path>]",
	"inbox":   "用法: exdevai knowledgebase inbox <list | approve <id> | reject <id>> [--dir <path>]",
	"publish": "用法: exdevai knowledgebase publish [--inbox] [--repo <owner/name>] [--branch <name>] [--pr] [--dry-run] [--dir <path>] <id>",
	"pull":    "用法: exdevai knowledgebase pull [--repo <owner/name>] [--branch <name>] [--shared-dir <path>]",
}

// knowledgebaseDirOptions 是全部 knowledgebase 子命令共用的 --dir 选项。
var knowledgebaseDirOptions = []option{{name: "dir"}}

// knowledgebaseReadOptions 是只读查询子命令（index / search / show）共用的 --local-only、--dir 与 --shared-dir 选项。
var knowledgebaseReadOptions = []option{{name: "local-only", boolean: true}, {name: "dir"}, {name: "shared-dir"}}

// cmdKnowledgebase 实现柔性个人填坑库的 5 个子命令；与 Git 仓库无关，可在任意目录运行。
// 知识库目录由包内解析：--dir 优先，其次环境变量 EXDEVAI_KNOWLEDGEBASE_DIR，再次 <home>/.exdevai/knowledgebase。
func (c *cli) cmdKnowledgebase(args []string) int {
	if len(args) == 0 {
		return cliError(c.stderr, errors.New(commandUsage["knowledgebase"]))
	}
	sub, rest := args[0], args[1:]
	usage, known := knowledgebaseSubUsage[sub]
	if !known {
		return cliError(c.stderr, fmt.Errorf("未知 knowledgebase 子命令 %q（%s）", sub, commandUsage["knowledgebase"]))
	}
	switch sub {
	case "index":
		values, positional, err := parseOptions(usage, rest, append([]option{{name: "inbox", boolean: true}}, knowledgebaseReadOptions...))
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("knowledgebase index 不接受位置参数 %q（%s）", positional[0], usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			return knowledgebase.Index(o, flagOn(values, "inbox"))
		})
	case "search":
		values, positional, err := parseOptions(usage, rest, knowledgebaseReadOptions)
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) == 0 {
			return cliError(c.stderr, errors.New(usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			return knowledgebase.Search(o, positional)
		})
	case "show":
		values, positional, err := parseOptions(usage, rest, append([]option{{name: "inbox", boolean: true}}, knowledgebaseReadOptions...))
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) == 0 {
			return cliError(c.stderr, errors.New(usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			return knowledgebase.Show(o, flagOn(values, "inbox"), positional)
		})
	case "add":
		values, positional, err := parseOptions(usage, rest, append([]option{
			{name: "title"}, {name: "id"}, {name: "tags"}, {name: "body"}, {name: "body-file"},
			{name: "direct", boolean: true},
		}, knowledgebaseDirOptions...))
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("knowledgebase add 不接受位置参数 %q（%s）", positional[0], usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			return knowledgebase.Add(o, knowledgebase.AddOptions{
				Title: values["title"], ID: values["id"], Tags: values["tags"],
				Body: values["body"], BodyFile: values["body-file"], Direct: flagOn(values, "direct"),
			})
		})
	case "publish":
		values, positional, err := parseOptions(usage, rest, append([]option{
			{name: "inbox", boolean: true}, {name: "repo"}, {name: "branch"},
			{name: "pr", boolean: true}, {name: "dry-run", boolean: true},
		}, knowledgebaseDirOptions...))
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) != 1 {
			return cliError(c.stderr, errors.New(usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			return knowledgebase.Publish(context.Background(), o, knowledgebase.PublishOptions{
				ID:     positional[0],
				Inbox:  flagOn(values, "inbox"),
				Repo:   values["repo"],
				Branch: values["branch"],
				PR:     flagOn(values, "pr"),
				DryRun: flagOn(values, "dry-run"),
			})
		})
	case "pull":
		values, positional, err := parseOptions(usage, rest, []option{
			{name: "repo"}, {name: "branch"}, {name: "shared-dir"},
		})
		if err != nil {
			return cliError(c.stderr, err)
		}
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("knowledgebase pull 不接受位置参数 %q（%s）", positional[0], usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			return knowledgebase.Pull(context.Background(), o, knowledgebase.PullOptions{
				SharedDir: values["shared-dir"],
				Repo:      values["repo"],
				Branch:    values["branch"],
				SeedFS:    knowledgebase.BuiltinFS(),
			})
		})
	default: // inbox
		return c.cmdKnowledgebaseInbox(rest)
	}
}

// finishKnowledgebase 执行一个子命令：安检阻断或远端操作失败（*knowledgebase.PublishError）映射为 exit 1，
// 其余包内错误映射为 exit 2；只有入参缺失或格式非法（*knowledgebase.UsageError）才附上用法提示。
func (c *cli) finishKnowledgebase(usage string, values map[string]string, op func(knowledgebase.Options) error) int {
	var shared fs.FS
	if !flagOn(values, "local-only") {
		sharedDir := strings.TrimSpace(values["shared-dir"])
		if sharedDir == "" {
			sharedDir, _ = knowledgebase.DefaultSharedDir(os.Getenv, os.UserHomeDir)
		}
		shared = knowledgebase.ActiveSharedFS(sharedDir, knowledgebase.BuiltinFS())
	}
	err := op(knowledgebase.Options{Dir: values["dir"], Out: c.stdout, BuiltinFS: shared})
	if err == nil {
		return 0
	}
	var pubErr *knowledgebase.PublishError
	if errors.As(err, &pubErr) {
		fmt.Fprintf(c.stderr, "[FAIL] %v\n", err)
		return 1
	}
	var usageErr *knowledgebase.UsageError
	if errors.As(err, &usageErr) {
		err = fmt.Errorf("%v（%s）", err, usage)
	}
	return cliError(c.stderr, err)
}

// cmdKnowledgebaseInbox 实现收件箱审阅：list（同 index --inbox）、approve <id>（原子入库）、reject <id>（删除）。
func (c *cli) cmdKnowledgebaseInbox(args []string) int {
	if len(args) == 0 {
		return cliError(c.stderr, errors.New(knowledgebaseSubUsage["inbox"]))
	}
	action := args[0]
	usage := "用法: exdevai knowledgebase inbox list [--dir <path>]"
	if action != "list" {
		usage = fmt.Sprintf("用法: exdevai knowledgebase inbox %s <id> [--dir <path>]", action)
	}
	values, positional, err := parseOptions(usage, args[1:], knowledgebaseDirOptions)
	if err != nil {
		return cliError(c.stderr, err)
	}
	switch action {
	case "list":
		if len(positional) > 0 {
			return cliError(c.stderr, fmt.Errorf("knowledgebase inbox list 不接受位置参数 %q（%s）", positional[0], usage))
		}
		return c.finishKnowledgebase(usage, values, knowledgebase.InboxList)
	case "approve", "reject":
		if len(positional) != 1 {
			return cliError(c.stderr, errors.New(usage))
		}
		return c.finishKnowledgebase(usage, values, func(o knowledgebase.Options) error {
			if action == "approve" {
				return knowledgebase.Approve(o, positional[0])
			}
			return knowledgebase.Reject(o, positional[0])
		})
	default:
		return cliError(c.stderr, fmt.Errorf("未知的 inbox 操作 %q（%s）", action, knowledgebaseSubUsage["inbox"]))
	}
}
