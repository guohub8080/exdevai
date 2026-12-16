// Package hooks 实现三类硬拦截：Git pre-commit（治理检查 + 暂存区写锁）、
// Git pre-push（物理拦断 AI 误推）与面向 AI Agent PreToolUse 的 agent-guard。
package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
	"github.com/guohub8080/exdevai/internal/governance"
)

// Options 是三个钩子的公共入参。
type Options struct {
	Root      string // 仓库根（agent-guard 在非 Git 目录下为进程 cwd，此时 Repo 为 false）
	Repo      bool   // Root 是否是 Git 仓库；false 时 agent-guard 跳过写锁检查
	Cfg       *config.Config
	In        io.Reader // agent-guard 的 stdin
	Out, ErrW io.Writer
	Cwd       string // agent-guard 解析相对路径的基准；为空时依次取事件 JSON 的 cwd、进程 cwd
	EnvTicket string // EXDEVAI_TICKET
	AllowPush string // EXDEVAI_ALLOW_PUSH
}

const pushBlockedMsg = "[BLOCKED] 禁止 AI 执行 git push（人类推送请设置 EXDEVAI_ALLOW_PUSH=1 或加 --no-verify）"

const tmpBlockedMsg = "[BLOCKED] 命令向 /tmp 写入（持久文件、缓存与工作树请放仓库内已忽略的 dev_temp/）"

// PreCommit 先执行全部治理检查，再校验暂存区文件是否全部落在活跃工单的写锁内。
// 返回 error 表示用法/环境错误（exit 2）；blocked 为 true 表示拦截（exit 1）。
func PreCommit(o Options) (blocked bool, err error) {
	g := governance.Options{Root: o.Root, Cfg: o.Cfg, Out: o.Out, ErrW: o.ErrW, EnvTicket: o.EnvTicket}
	if ok, err := governance.Check(g); err != nil {
		return false, err
	} else if !ok {
		return true, nil
	}
	tf, found, err := governance.PickTicket(o.Root, "", o.EnvTicket)
	if err != nil {
		return false, err
	}
	if !found {
		fmt.Fprintln(o.Out, "[INFO] 无 IN_PROGRESS 活跃工单（且未设置 EXDEVAI_TICKET），跳过暂存区写锁校验")
		return false, nil
	}
	pats, err := lockPatterns(tf)
	if err != nil {
		return false, err
	}
	staged, err := gitutil.StagedNames(o.Root)
	if err != nil {
		return false, fmt.Errorf("读取暂存区失败: %w", err)
	}
	bad := outOfLock(staged, tf.Rel, pats)
	if len(bad) > 0 {
		fmt.Fprintf(o.ErrW, "[BLOCKED] 暂存区含越界路径（不在工单 %s 的 writable_paths 内）:\n", tf.T.ID)
		for _, p := range bad {
			fmt.Fprintf(o.ErrW, "         - %s\n", p)
		}
		return true, nil
	}
	fmt.Fprintf(o.Out, "[OK] 暂存区写锁自检通过: %d 个已暂存路径（工单 %s）\n", len(staged), tf.T.ID)
	return false, nil
}

// PrePush 在 guards.block_ai_push 开启且未获人类放行时拦截推送。
func PrePush(o Options) (blocked bool, err error) {
	if !o.Cfg.Guards.BlockAIPush {
		return false, nil
	}
	if o.AllowPush == "1" {
		fmt.Fprintln(o.Out, "[INFO] EXDEVAI_ALLOW_PUSH=1：已获人类放行，允许推送")
		return false, nil
	}
	fmt.Fprintln(o.ErrW, pushBlockedMsg)
	return true, nil
}

// AgentGuard 从 stdin 读取 PreToolUse JSON 并判定是否放行：命令类工具拦截 git push 与 /tmp 写入；
// 写文件类工具在存在活跃写锁时校验目标路径。返回 error 表示 stdin 缺失或不是合法 JSON（exit 2）。
func AgentGuard(o Options) (blocked bool, err error) {
	data, err := io.ReadAll(o.In)
	if err != nil {
		return false, fmt.Errorf("读取 stdin 失败: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return false, errors.New("stdin 为空：agent-guard 需要 PreToolUse 事件 JSON")
	}
	calls, err := parseEvents(data)
	if err != nil {
		return false, err
	}
	for _, call := range calls {
		if commandBlocked(o, call) {
			blocked = true
		}
	}
	paths := make([]string, 0, len(calls))
	seenPath := map[string]bool{}
	for _, call := range calls {
		if !isReadOnlyTool(call.tool) {
			for _, p := range call.paths {
				if !seenPath[p] {
					seenPath[p] = true
					paths = append(paths, p)
				}
			}
		}
	}
	if len(paths) > 0 {
		base := o.Cwd
		if base == "" {
			for _, call := range calls { // Agent 事件自带的 cwd（如 Claude Code 的 hook 输入）优先于进程 cwd
				if strings.TrimSpace(call.cwd) != "" {
					base = call.cwd
					break
				}
			}
		}
		tmpBad, err := tmpPathViolations(o, paths, base)
		if err != nil {
			return blocked, err
		}
		for _, p := range tmpBad {
			fmt.Fprintln(o.ErrW, tmpPathBlockedMsg)
			fmt.Fprintf(o.ErrW, "         路径: %s\n", p)
			blocked = true
		}
		bad, hint, err := writeLockViolations(o, paths, base)
		if err != nil {
			return blocked, err
		}
		for _, p := range bad {
			fmt.Fprintf(o.ErrW, "[BLOCKED] 路径越过工单写锁: %s\n", p)
			blocked = true
		}
		if hint != "" {
			fmt.Fprintln(o.ErrW, hint)
		}
	}
	return blocked, nil
}

func commandBlocked(o Options, call toolCall) bool {
	blocked := false
	for _, cmd := range call.commands {
		push, tmp := inspect(cmd)
		if push && o.Cfg.Guards.BlockAIPush && o.AllowPush != "1" {
			fmt.Fprintln(o.ErrW, pushBlockedMsg)
			fmt.Fprintf(o.ErrW, "         命令: %s\n", summarize(cmd))
			blocked = true
		}
		if tmp && o.Cfg.Guards.BlockTmpPaths {
			fmt.Fprintln(o.ErrW, tmpBlockedMsg)
			fmt.Fprintf(o.ErrW, "         命令: %s\n", summarize(cmd))
			blocked = true
		}
	}
	return blocked
}

// writeLockViolations 返回越出活跃写锁的仓库内路径及提示文本；没有活跃工单或不在 Git 仓库内时返回 nil。
// cwd 是解析相对路径的基准；为空时取进程 cwd。
func writeLockViolations(o Options, paths []string, cwd string) (bad []string, hint string, err error) {
	if !o.Repo {
		return nil, "", nil
	}
	tf, found, err := governance.PickTicket(o.Root, "", o.EnvTicket)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", nil
	}
	pats, err := lockPatterns(tf)
	if err != nil {
		return nil, "", err
	}
	if cwd == "" {
		if cwd, err = os.Getwd(); err != nil {
			return nil, "", err
		}
	}
	for _, p := range paths {
		rel, inside := glob.Rel(o.Root, cwd, p)
		if !inside {
			continue // 仓库之外的路径不受工单写锁约束
		}
		if rel == tf.Rel || glob.MatchAny(pats, rel) {
			continue
		}
		bad = append(bad, rel)
	}
	if len(bad) > 0 {
		hint = fmt.Sprintf("         工单 %s 仅允许写入: %s", tf.T.ID, strings.Join(tf.T.WritablePaths, ", "))
	}
	return bad, hint, nil
}

func lockPatterns(tf *governance.TicketFile) ([]*glob.Pattern, error) {
	if len(tf.T.WritablePaths) == 0 {
		return nil, fmt.Errorf("工单 %s 缺少 writable_paths，无法执行写锁校验", tf.Rel)
	}
	pats, err := glob.CompileAll(tf.T.WritablePaths)
	if err != nil {
		return nil, fmt.Errorf("工单 %s 的 writable_paths 非法: %w", tf.Rel, err)
	}
	return pats, nil
}

// outOfLock 返回 paths 中既不是工单自身、也未命中任一写锁模式的路径（保持原顺序）。
func outOfLock(paths []string, ticketRel string, pats []*glob.Pattern) []string {
	var bad []string
	for _, p := range paths {
		if p == ticketRel || glob.MatchAny(pats, p) {
			continue
		}
		bad = append(bad, p)
	}
	return bad
}

// summarize 把过长的命令压缩成单行摘要。
func summarize(cmd string) string {
	s := strings.Join(strings.Fields(cmd), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// ---- PreToolUse JSON 解析 ----

// toolCall 是一次工具调用的归一化视图。
type toolCall struct {
	tool     string
	cwd      string   // 事件自带的会话工作目录（相对路径的解析基准）
	paths    []string // 写文件类的目标路径
	commands []string // 命令执行类的命令行
}

var (
	pathKeys = []string{
		"file_path", "filepath", "filePath", "FilePath",
		"path", "Path",
		"target_file", "targetFile", "TargetFile",
		"notebook_path", "notebookPath", "NotebookPath",
		"destination", "Destination",
	}
	commandKeys = []string{"command", "CommandLine", "command_line", "commandLine", "cmd"}
	inputKeys   = []string{"tool_input", "toolInput", "input", "arguments"}
)

// parseEvents 宽容解析 stdin：接受单个 JSON 对象或对象数组，兼容多种 Agent 的字段形态。
func parseEvents(data []byte) ([]toolCall, error) {
	var root any
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&root); err != nil {
		return nil, fmt.Errorf("stdin 不是合法 JSON: %w", err)
	}
	var calls []toolCall
	switch v := root.(type) {
	case map[string]any:
		calls = toolCalls(v)
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				calls = append(calls, toolCalls(m)...)
			}
		}
	default:
		return nil, fmt.Errorf("stdin 应为 PreToolUse 事件 JSON 对象，实际为 %s", jsonTypeName(root))
	}
	return calls, nil
}

func jsonTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "字符串"
	case float64:
		return "数字"
	case bool:
		return "布尔"
	case []any:
		return "数组"
	}
	return "未知类型"
}

// toolCalls 把一个事件对象归一化为若干工具调用，并带上事件自带的 cwd。
func toolCalls(m map[string]any) []toolCall {
	calls := eventCalls(m)
	cwd, _ := m["cwd"].(string)
	for i := range calls {
		calls[i].cwd = cwd
	}
	return calls
}

// eventCalls 把一个事件对象归一化为若干工具调用（tool_input 为数组或字符串时可能对应多次调用）。
func eventCalls(m map[string]any) []toolCall {
	tool := toolName(m)
	raw, ok := firstKey(m, inputKeys...)
	if !ok { // 输入也可能嵌在 tool 对象内部：{"tool":{"name":"Write","input":{...}}}
		if nested, isMap := m["tool"].(map[string]any); isMap {
			raw, ok = firstKey(nested, inputKeys...)
		}
	}
	if !ok {
		return []toolCall{{tool: tool}}
	}
	switch in := raw.(type) {
	case map[string]any:
		return []toolCall{buildCall(tool, in)}
	case string:
		if strings.TrimSpace(in) == "" {
			return []toolCall{{tool: tool}}
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(in), &obj); err == nil {
			return []toolCall{buildCall(tool, obj)}
		}
		call := toolCall{tool: tool}
		if !isPatchTool(tool) {
			call.commands = []string{in} // 直接把整段输入当作命令
		} else {
			call.paths = patchPaths(in)
		}
		return []toolCall{call}
	case []any:
		var calls []toolCall
		for _, item := range in {
			switch el := item.(type) {
			case map[string]any:
				calls = append(calls, buildCall(tool, el))
			case string:
				calls = append(calls, toolCall{tool: tool, commands: stringValues(el)})
			}
		}
		if len(calls) == 0 {
			calls = append(calls, toolCall{tool: tool})
		}
		return calls
	}
	return []toolCall{{tool: tool}}
}

// buildCall 从工具输入对象中递归提取文件路径与命令。
func buildCall(tool string, in map[string]any) toolCall {
	call := toolCall{tool: tool}
	patch := isPatchTool(tool)
	seen := map[string]bool{}
	collectPaths(in, seen, &call.paths)
	if patch {
		for _, k := range []string{"input", "patch", "patch_text", "command"} {
			for _, s := range stringValues(in[k]) {
				for _, p := range patchPaths(s) {
					if !seen[p] {
						seen[p] = true
						call.paths = append(call.paths, p)
					}
				}
			}
		}
		return call
	}
	for _, k := range commandKeys {
		if v, ok := in[k]; ok {
			if parts := stringValues(v); len(parts) > 0 {
				call.commands = append(call.commands, strings.Join(parts, " "))
			}
		}
	}
	return call
}

// collectPaths 递归遍历嵌套 JSON 对象与数组，按稳定顺序提取所有已知文件路径字段的字符串值。
func collectPaths(v any, seen map[string]bool, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range pathKeys {
			if val, ok := x[k]; ok {
				for _, s := range stringValues(val) {
					if !seen[s] {
						seen[s] = true
						*out = append(*out, s)
					}
				}
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch nested := x[k].(type) {
			case map[string]any, []any:
				collectPaths(nested, seen, out)
			}
		}
	case []any:
		for _, item := range x {
			collectPaths(item, seen, out)
		}
	}
}

// stringValues 把字符串或字符串数组归一化为切片；其他类型忽略。
func stringValues(v any) []string {
	switch t := v.(type) {
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	case []any:
		var out []string
		for _, item := range t {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// toolName 依次尝试 tool_name / toolName / tool（tool 也可为含 name 的对象）。
func toolName(m map[string]any) string {
	for _, k := range []string{"tool_name", "toolName"} {
		if s, ok := m[k].(string); ok {
			return s
		}
	}
	switch t := m["tool"].(type) {
	case string:
		return t
	case map[string]any:
		for _, k := range []string{"name", "tool_name", "toolName"} {
			if s, ok := t[k].(string); ok {
				return s
			}
		}
	}
	return ""
}

func firstKey(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	return nil, false
}

// normalizeToolName 统一工具名：小写并去掉分隔符（read_file / ReadFile / read-file 视为同名）。
func normalizeToolName(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return -1
	}, name)
}

// readOnlyTools 是已知只读（不落盘）的工具：即使带 path 类参数也不做写锁校验。
var readOnlyTools = map[string]bool{
	"view": true, "viewfile": true, "glob": true, "grep": true, "ls": true, "listdir": true,
	"listfiles": true, "findbyname": true, "searchfiles": true, "codebasesearch": true,
	"cat": true, "notebookread": true, "tree": true, "getfilecontent": true, "filesearch": true,
	"directorytree": true, "listcodedefinitions": true, "globalsearch": true, "list": true,
}

// isReadOnlyTool 报告工具是否为只读工具（read* 前缀与已知只读名单）。
func isReadOnlyTool(name string) bool {
	n := normalizeToolName(name)
	return strings.HasPrefix(n, "read") || readOnlyTools[n]
}

// isPatchTool 报告工具是否为 apply_patch 风格的自由文本补丁工具。
func isPatchTool(name string) bool {
	return strings.Contains(normalizeToolName(name), "patch")
}
