package handoff

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/glob"
)

// NextOptions 是 exdevai handoff next 的选项。
type NextOptions struct {
	JSON bool
}

// NextTicket 描述 handoff next 输出中的一张工单条目。
type NextTicket struct {
	ID            string   `json:"id"`
	Path          string   `json:"path"`
	Status        string   `json:"status"`
	Owner         string   `json:"owner"`
	Platforms     []string `json:"platforms_required"`
	WritablePaths []string `json:"writable_paths"`
	DependsOn     []string `json:"depends_on"`
	WaitingOn     []string `json:"waiting_on,omitempty"`
	Worktree      string   `json:"worktree,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	ClaimCommand  string   `json:"claim_command,omitempty"`
}

// NextReport 是 handoff next --json 的机读输出结构。
type NextReport struct {
	Runnable         []NextTicket `json:"runnable"`
	Busy             []NextTicket `json:"busy"`
	Waiting          []NextTicket `json:"waiting"`
	Conflicting      []NextTicket `json:"conflicting"`
	UnlockableDrafts []NextTicket `json:"unlockable_drafts"`
}

type lockEntry struct {
	id   string
	pats []*glob.Pattern
}

// Next 计算当前所有前置依赖已清零且写锁互不冲突的最大可并行 OPEN 工单集合。
func Next(root string, opts NextOptions, out io.Writer) error {
	st, err := loadWorkspaceState(root, DefaultStaleThreshold, time.Time{})
	if err != nil {
		return err
	}

	report := NextReport{
		Runnable:         []NextTicket{},
		Busy:             []NextTicket{},
		Waiting:          []NextTicket{},
		Conflicting:      []NextTicket{},
		UnlockableDrafts: []NextTicket{},
	}

	var busyLocks []lockEntry
	var openCandidates []*ticketView

	for _, v := range st.Tickets {
		tk := v.LiveTicket
		switch {
		case tk.Status == frontmatter.StatusInProgress || tk.Status == frontmatter.StatusPartialVerified || v.Worktree != nil:
			pats, err := glob.CompileAll(tk.WritablePaths)
			if err != nil {
				return fmt.Errorf("工单 %s 的 writable_paths 含非法 glob: %w", v.File.Rel, err)
			}
			busyLocks = append(busyLocks, lockEntry{id: v.MainTicket.ID, pats: pats})
			report.Busy = append(report.Busy, toNextTicket(v, "", ""))
		case tk.Status == frontmatter.StatusOpen:
			openCandidates = append(openCandidates, v)
		case tk.Status == frontmatter.StatusDraft && v.Ready:
			report.UnlockableDrafts = append(report.UnlockableDrafts, toNextTicket(v, "前置依赖已清零，可翻为 OPEN", ""))
		}
	}

	var selectedLocks []lockEntry
	for _, v := range openCandidates {
		tk := v.LiveTicket
		if !v.Ready {
			report.Waiting = append(report.Waiting, toNextTicket(v, "WAIT ("+strings.Join(v.WaitingOn, ", ")+")", ""))
			continue
		}
		pats, err := glob.CompileAll(tk.WritablePaths)
		if err != nil {
			return fmt.Errorf("工单 %s 的 writable_paths 含非法 glob: %w", v.File.Rel, err)
		}
		if conflictID, pair := firstOverlap(pats, busyLocks); conflictID != "" {
			reason := fmt.Sprintf("写锁与进行中工单 %s 相交（%s ∩ %s）", conflictID, pair[0], pair[1])
			report.Conflicting = append(report.Conflicting, toNextTicket(v, reason, ""))
			continue
		}
		if conflictID, pair := firstOverlap(pats, selectedLocks); conflictID != "" {
			reason := fmt.Sprintf("写锁与本批已选工单 %s 相交（%s ∩ %s）", conflictID, pair[0], pair[1])
			report.Conflicting = append(report.Conflicting, toNextTicket(v, reason, ""))
			continue
		}
		selectedLocks = append(selectedLocks, lockEntry{id: v.MainTicket.ID, pats: pats})
		claimCmd := fmt.Sprintf("exdevai handoff claim %s --worktree --commit", v.MainTicket.ID)
		report.Runnable = append(report.Runnable, toNextTicket(v, "", claimCmd))
	}

	if opts.JSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}

	if len(report.Runnable) == 0 {
		fmt.Fprintln(out, "[INFO] 当前无立即可并行派发的 OPEN 工单")
	} else {
		fmt.Fprintln(out, "| id | owner | platforms | writable_paths | claim |")
		fmt.Fprintln(out, "|---|---|---|---|---|")
		for _, item := range report.Runnable {
			fmt.Fprintf(out, "| %s | %s | %s | %s | `%s` |\n",
				item.ID, item.Owner, strings.Join(item.Platforms, ","), strings.Join(item.WritablePaths, ", "), item.ClaimCommand)
		}
	}
	if len(report.Busy) > 0 {
		ids := make([]string, 0, len(report.Busy))
		for _, b := range report.Busy {
			ids = append(ids, b.ID+"("+b.Status+")")
		}
		fmt.Fprintf(out, "[INFO] 进行中工单 %d 张: %s\n", len(report.Busy), strings.Join(ids, ", "))
	}
	for _, w := range report.Waiting {
		fmt.Fprintf(out, "[INFO] 等待前置依赖: %s — %s\n", w.ID, w.Reason)
	}
	for _, c := range report.Conflicting {
		fmt.Fprintf(out, "[INFO] 写锁暂不可并行: %s — %s\n", c.ID, c.Reason)
	}
	if len(report.UnlockableDrafts) > 0 {
		ids := make([]string, 0, len(report.UnlockableDrafts))
		for _, d := range report.UnlockableDrafts {
			ids = append(ids, d.ID)
		}
		fmt.Fprintf(out, "[INFO] 以下 DRAFT 工单依赖已就绪（可翻为 OPEN 或在关单时加 --unlock-dependents）: %s\n", strings.Join(ids, ", "))
	}
	return nil
}

func firstOverlap(pats []*glob.Pattern, existing []lockEntry) (string, [2]string) {
	for _, e := range existing {
		if pairs := glob.OverlapLists(pats, e.pats); len(pairs) > 0 {
			return e.id, pairs[0]
		}
	}
	return "", [2]string{}
}

func toNextTicket(v *ticketView, reason, claimCmd string) NextTicket {
	tk := v.LiveTicket
	return NextTicket{
		ID:            v.MainTicket.ID,
		Path:          v.File.Rel,
		Status:        string(tk.Status),
		Owner:         tk.Owner,
		Platforms:     nonNilStrings(tk.Platforms),
		WritablePaths: nonNilStrings(tk.WritablePaths),
		DependsOn:     nonNilStrings(tk.DependsOn),
		WaitingOn:     v.WaitingOn,
		Worktree:      v.WorktreeDisplay,
		Reason:        reason,
		ClaimCommand:  claimCmd,
	}
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
