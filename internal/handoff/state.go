package handoff

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
	"github.com/guohub8080/exdevai/internal/governance"
)

// DefaultStaleThreshold 是 handoff status / doctor 判断 IN_PROGRESS 工单僵死（STALE）的默认阈值。
const DefaultStaleThreshold = 2 * time.Hour

// ticketView 汇总一张活跃工单在主仓与关联 worktree 上的实时状态。
type ticketView struct {
	File            *governance.TicketFile // 当前 root 下的工单文件
	MainTicket      *frontmatter.Ticket    // 当前 root 下解析到的工单
	LiveTicket      *frontmatter.Ticket    // 若存在关联 worktree，优先取 worktree 内最新工单状态
	InspectRoot     string                 // 审计/统计所用的工作树根目录（关联 worktree 或 root）
	Worktree        *gitutil.WorktreeInfo  // 关联的次级 worktree（无则为 nil）
	ExtraWorktrees  []gitutil.WorktreeInfo // 异常：同一工单被多个 worktree 同时绑定
	WorktreeDisplay string                 // 相对主仓的 POSIX 路径（或清理后的 POSIX 路径）
	Branch          string                 // 关联分支名
	BoundInMain     bool                   // 主工作树 exdevai_ticket 是否指向本工单
	DirtyFiles      []string               // 关联工作区（或本工单写锁范围内）的未提交/未跟踪路径
	Ahead           int                    // InspectRoot 上相对 base_commit 的领先提交数
	LastActivity    time.Time              // 最近一次提交或工作区文件修改时间
	Stale           bool                   // IN_PROGRESS 且超过 stale 阈值无活动
	WaitingOn       []string               // 未就绪的前置依赖列表
	Ready           bool                   // depends_on 全部已归档
}

// orphanWorktree 描述一个指向已归档或不存在工单的托管 worktree（或残缺 prunable worktree）。
type orphanWorktree struct {
	Info     gitutil.WorktreeInfo
	Display  string
	TicketID string
	Dirty    bool
}

// workspaceState 是一次性采集的仓库工单、worktree 与 work/* 分支全景视图。
type workspaceState struct {
	Root            string
	MainRoot        string
	IsRepo          bool
	StaleThreshold  time.Duration
	Now             time.Time
	Tickets         []*ticketView
	ByID            map[string]*ticketView
	ActiveStatus    map[string]frontmatter.Status
	Archived        map[string]bool
	Worktrees       []gitutil.WorktreeInfo
	OrphanWorktrees []orphanWorktree
	OrphanBranches  []string
	OrphanMainBind  string // 主工作树 exdevai_ticket 指向的非活跃工单 id
	HasWorktrees    bool   // 是否存在任一关联到活跃工单的次级 worktree
}

func loadWorkspaceState(root string, stale time.Duration, now time.Time) (*workspaceState, error) {
	if stale <= 0 {
		stale = DefaultStaleThreshold
	}
	if now.IsZero() {
		now = time.Now()
	}
	tickets, err := governance.ActiveTickets(root)
	if err != nil {
		return nil, err
	}
	st := &workspaceState{
		Root:           root,
		MainRoot:       root,
		StaleThreshold: stale,
		Now:            now,
		ByID:           make(map[string]*ticketView, len(tickets)),
		ActiveStatus:   make(map[string]frontmatter.Status, len(tickets)),
		Archived:       archivedIDs(root),
	}
	for _, tf := range tickets {
		if err := tf.Load(); err != nil {
			return nil, fmt.Errorf("工单 %s: %w", tf.Rel, err)
		}
		v := &ticketView{
			File:        tf,
			MainTicket:  tf.T,
			LiveTicket:  tf.T,
			InspectRoot: root,
		}
		st.Tickets = append(st.Tickets, v)
		st.ByID[tf.T.ID] = v
		st.ActiveStatus[tf.T.ID] = tf.T.Status
	}

	isRepo, err := gitutil.IsRepo(root)
	if err != nil {
		return nil, err
	}
	st.IsRepo = isRepo
	if !isRepo {
		finalizeTicketDeps(st)
		return st, nil
	}

	wtList, err := gitutil.WorktreeList(root)
	if err != nil {
		return nil, fmt.Errorf("列举 git worktree 失败: %w", err)
	}
	st.Worktrees = wtList
	for _, wt := range wtList {
		if wt.Main {
			st.MainRoot = wt.Path
			break
		}
	}

	// 检查主工作树自身是否有 exdevai_ticket 绑定
	if mainBound, ok, _ := governance.ReadBoundTicket(st.MainRoot); ok {
		if v, exists := st.ByID[mainBound]; exists {
			v.BoundInMain = true
		} else {
			st.OrphanMainBind = mainBound
		}
	}

	// 关联全部次级 worktree，识别孤儿与残缺 worktree
	for i := range wtList {
		wt := wtList[i]
		if wt.Main {
			continue
		}
		display := displayWorktreePath(st.MainRoot, wt.Path)
		underManagedDir := isUnderManagedWorktrees(st.MainRoot, wt.Path)
		branchTicket := ""
		if strings.HasPrefix(wt.Branch, "work/") {
			branchTicket = strings.TrimPrefix(wt.Branch, "work/")
		}
		if wt.Prunable {
			if underManagedDir || branchTicket != "" {
				st.OrphanWorktrees = append(st.OrphanWorktrees, orphanWorktree{
					Info:     wt,
					Display:  display,
					TicketID: branchTicket,
				})
			}
			continue
		}

		boundID, hasBound, _ := governance.ReadBoundTicket(wt.Path)
		if !hasBound && !underManagedDir && branchTicket == "" {
			continue // 与 exdevai 无关的人工 worktree，绝不越权干涉
		}
		tid := boundID
		if tid == "" {
			tid = branchTicket
		}
		v, active := st.ByID[tid]
		if !active {
			dirtyNames, _ := gitutil.StatusNames(wt.Path)
			st.OrphanWorktrees = append(st.OrphanWorktrees, orphanWorktree{
				Info:     wt,
				Display:  display,
				TicketID: tid,
				Dirty:    len(dirtyNames) > 0,
			})
			continue
		}
		if v.Worktree != nil {
			v.ExtraWorktrees = append(v.ExtraWorktrees, wt)
			continue
		}
		wtCopy := wt
		v.Worktree = &wtCopy
		v.WorktreeDisplay = display
		v.Branch = wt.Branch
		v.InspectRoot = wt.Path
		st.HasWorktrees = true

		// 读取 worktree 内该工单的最新状态（认领提交常在 work/<id> 分支，主仓仍显示 OPEN）
		wtTicketPath := filepath.Join(wt.Path, filepath.FromSlash(v.File.Rel))
		if wtTK, lerr := frontmatter.LoadTicket(wtTicketPath); lerr == nil {
			v.LiveTicket = wtTK
			st.ActiveStatus[v.MainTicket.ID] = wtTK.Status
		}
	}

	// 检查本地 work/* 孤儿分支
	if branches, berr := gitutil.LocalBranches(root, "work/"); berr == nil {
		for _, br := range branches {
			tid := strings.TrimPrefix(br, "work/")
			if _, active := st.ByID[tid]; !active {
				st.OrphanBranches = append(st.OrphanBranches, br)
			}
		}
	}

	// 采集各工单的活动度、dirty、ahead 与 stale 标记
	mainDirty, _ := gitutil.StatusNames(root)
	for _, v := range st.Tickets {
		collectTicketMetrics(st, v, mainDirty)
	}

	finalizeTicketDeps(st)
	return st, nil
}

func finalizeTicketDeps(st *workspaceState) {
	for _, v := range st.Tickets {
		v.WaitingOn = unreadyDepends(v.LiveTicket.DependsOn, st.ActiveStatus, st.Archived)
		v.Ready = len(v.WaitingOn) == 0
	}
}

func collectTicketMetrics(st *workspaceState, v *ticketView, mainDirty []string) {
	t := v.LiveTicket
	if v.Worktree != nil {
		dirty, _ := gitutil.StatusNames(v.Worktree.Path)
		v.DirtyFiles = dirty
	} else if v.BoundInMain || t.Status == frontmatter.StatusInProgress || t.Status == frontmatter.StatusPartialVerified || t.Status == frontmatter.StatusReadyForReview {
		// 主仓内未建独立 worktree 时，只归属命中该工单写锁或其工单文件自身的改动，避免误伤无关文件
		v.DirtyFiles = filterPathsForTicket(mainDirty, v.File.Rel, t.WritablePaths)
	}

	if base := strings.TrimSpace(t.BaseCommit); gitutil.IsValidSHA(base) {
		if ok, err := gitutil.CommitExists(v.InspectRoot, base); err == nil && ok {
			if n, aerr := gitutil.CommitsAhead(v.InspectRoot, base, "HEAD"); aerr == nil {
				v.Ahead = n
			}
		}
	}

	// 计算最近活动时间：工单文件 mtime + 工作区脏文件 mtime +（关联 worktree 或领先于 base_commit 时）最近 commit 时间
	var latest time.Time
	bump := func(tm time.Time) {
		if !tm.IsZero() && tm.After(latest) {
			latest = tm
		}
	}
	ticketAbs := filepath.Join(v.InspectRoot, filepath.FromSlash(v.File.Rel))
	if info, err := os.Stat(ticketAbs); err == nil {
		bump(info.ModTime())
	}
	for _, rel := range v.DirtyFiles {
		if info, err := os.Stat(filepath.Join(v.InspectRoot, filepath.FromSlash(rel))); err == nil {
			bump(info.ModTime())
		}
	}
	if v.Worktree != nil || v.Ahead > 0 {
		if ts, err := gitutil.LastCommitUnix(v.InspectRoot); err == nil && ts > 0 {
			bump(time.Unix(ts, 0))
		}
	}
	v.LastActivity = latest
	if t.Status == frontmatter.StatusInProgress && !latest.IsZero() && st.Now.Sub(latest) > st.StaleThreshold {
		v.Stale = true
	}
}

func filterPathsForTicket(paths []string, ticketRel string, writable []string) []string {
	if len(paths) == 0 {
		return nil
	}
	pats, err := glob.CompileAll(writable)
	if err != nil {
		pats = nil
	}
	var out []string
	for _, p := range paths {
		p = glob.ToPOSIX(p)
		if p == ticketRel || (len(pats) > 0 && glob.MatchAny(pats, p)) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func evalClean(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	return filepath.Clean(p)
}

func displayWorktreePath(mainRoot, wtPath string) string {
	m := evalClean(mainRoot)
	w := evalClean(wtPath)
	if rel, err := filepath.Rel(m, w); err == nil && rel != "" && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(filepath.Clean(wtPath))
}

func isUnderManagedWorktrees(mainRoot, wtPath string) bool {
	rel := displayWorktreePath(mainRoot, wtPath)
	return strings.HasPrefix(rel, "dev_temp/worktrees/")
}
