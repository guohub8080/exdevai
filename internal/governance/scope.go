package governance

import (
	"fmt"
	"sort"
	"strings"

	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
)

// Scope 校验改动集合是否全部落在工单写锁内。
//
// 改动集合 = 提交区间（未传 --commits 时为 base_commit..HEAD；传入时逐个提交展开）∪ 工作区状态
// （含未跟踪文件与重命名两侧路径）。工单文件自身放行，其余路径必须命中 writable_paths。
// 默认 base_commit..HEAD 模式下，来自历史提交的同级/已归档工单文件（handoffs/active/*.md、
// handoffs/archive/*.md）自动忽略，避免 Planner 同批次签发或归档工单引发基线误报；工作区改动与
// 显式 --commits 仍对非本工单文件严格拦检。
// 返回 error 表示用法/环境错误（工单缺失、无效 Git 引用、非法 glob 等），调用方映射为 exit 2。
func Scope(o Options) (bool, error) {
	tf, found, err := PickTicket(o.Root, o.Ticket, o.EnvTicket)
	if err != nil {
		return false, err
	}
	if !found {
		fmt.Fprintln(o.Out, "[INFO] 无 IN_PROGRESS 活跃工单，跳过写锁校验")
		return true, nil
	}
	t := tf.T
	if len(t.WritablePaths) == 0 {
		return false, fmt.Errorf("工单 %s 缺少 writable_paths，无法执行写锁校验", tf.Rel)
	}
	pats, err := glob.CompileAll(t.WritablePaths)
	if err != nil {
		return false, fmt.Errorf("工单 %s 的 writable_paths 非法: %w", tf.Rel, err)
	}
	var changed []string
	var ignoredSiblingTickets []string
	if len(o.Commits) > 0 {
		for _, sha := range o.Commits {
			names, err := commitNames(o.Root, strings.TrimSpace(sha))
			if err != nil {
				return false, err
			}
			changed = append(changed, names...)
		}
	} else {
		names, err := diffSince(o.Root, strings.TrimSpace(t.BaseCommit), tf.Rel)
		if err != nil {
			return false, err
		}
		for _, p := range names {
			if p != tf.Rel && isTicketFile(p) {
				ignoredSiblingTickets = append(ignoredSiblingTickets, p)
				continue
			}
			changed = append(changed, p)
		}
	}
	status, err := gitutil.StatusNames(o.Root)
	if err != nil {
		return false, fmt.Errorf("读取工作区状态失败: %w", err)
	}
	if len(ignoredSiblingTickets) > 0 {
		statusSet := make(map[string]bool, len(status))
		for _, p := range status {
			statusSet[p] = true
		}
		filtered := ignoredSiblingTickets[:0]
		for _, p := range ignoredSiblingTickets {
			if !statusSet[p] {
				filtered = append(filtered, p)
			}
		}
		ignoredSiblingTickets = dedupeSorted(filtered)
	}
	changed = dedupeSorted(append(changed, status...))

	var bad []string
	for _, p := range changed {
		if p == tf.Rel || glob.MatchAny(pats, p) {
			continue
		}
		bad = append(bad, p)
	}
	fmt.Fprintf(o.Out, "[INFO] 工单 %s（status=%s，base=%s）写锁: %s\n", t.ID, t.Status, t.BaseCommit, strings.Join(t.WritablePaths, ", "))
	if len(ignoredSiblingTickets) > 0 {
		fmt.Fprintf(o.Out, "[INFO] 已忽略 base_commit..HEAD 中的其他工单记录 (%d): %s\n", len(ignoredSiblingTickets), strings.Join(ignoredSiblingTickets, ", "))
	}
	if len(bad) > 0 {
		fmt.Fprintf(o.Out, "[FAIL] 写锁越界: %d/%d 个变更路径不在工单 %s 的 writable_paths 内:\n", len(bad), len(changed), t.ID)
		for _, p := range bad {
			fmt.Fprintf(o.Out, "         - %s\n", p)
		}
		return false, nil
	}
	fmt.Fprintf(o.Out, "[OK] 写锁自检通过: %d 个变更路径均落在写锁内（工单 %s）\n", len(changed), t.ID)
	return true, nil
}

// isTicketFile 报告 POSIX 相对路径是否是 handoffs/active/*.md 或 handoffs/archive/*.md 下的工单文件
// （排除子目录与 . 开头隐藏文件；handoffs/TEMPLATE.md 与 handoffs/README.md 不属于此列）。
func isTicketFile(rel string) bool {
	var name string
	switch {
	case strings.HasPrefix(rel, activeDir+"/"):
		name = strings.TrimPrefix(rel, activeDir+"/")
	case strings.HasPrefix(rel, archiveDir+"/"):
		name = strings.TrimPrefix(rel, archiveDir+"/")
	default:
		return false
	}
	return name != "" && !strings.Contains(name, "/") && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".md")
}

// diffSince 返回 base..HEAD 之间改动过的路径；base 必须是存在着的 commit SHA。
func diffSince(root, base, ticketRel string) ([]string, error) {
	if !gitutil.IsValidSHA(base) {
		return nil, fmt.Errorf("工单 %s 的 base_commit %q 不是合法的 commit SHA", ticketRel, base)
	}
	names, err := gitutil.DiffNames(root, base)
	if err != nil {
		return nil, fmt.Errorf("工单 %s 的 base_commit %q 无效: %w", ticketRel, base, err)
	}
	return names, nil
}

// commitNames 返回某个提交改动过的路径；sha 必须是存在着的 commit SHA。
func commitNames(root, sha string) ([]string, error) {
	if !gitutil.IsValidSHA(sha) {
		return nil, fmt.Errorf("无效 Git 引用: %q（须为 commit SHA）", sha)
	}
	exists, err := gitutil.CommitExists(root, sha)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("无效 Git 引用: commit %s 不存在", sha)
	}
	names, err := gitutil.CommitNames(root, sha)
	if err != nil {
		return nil, fmt.Errorf("读取 commit %s 失败: %w", sha, err)
	}
	return names, nil
}

// dedupeSorted 去重并排序。
func dedupeSorted(in []string) []string {
	sort.Strings(in)
	out := in[:0]
	var prev string
	for i, s := range in {
		if i == 0 || s != prev {
			out = append(out, s)
		}
		prev = s
	}
	return out
}
