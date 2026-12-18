package handoff

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
	"github.com/guohub8080/exdevai/internal/governance"
	"github.com/guohub8080/exdevai/internal/rules"
)

// DoctorOptions 是 exdevai handoff doctor 的选项。
type DoctorOptions struct {
	Stale time.Duration // 僵死判定阈值（<= 0 时默认 DefaultStaleThreshold = 2h）
	JSON  bool          // 输出机读 JSON 报告
	Now   time.Time     // 可选：测试注入当前时间
}

// DoctorFinding 是 handoff doctor 发现的一条烂尾、僵死、假交卷或孤儿残留异常。
type DoctorFinding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Ticket   string `json:"ticket,omitempty"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
}

// DoctorReport 是 handoff doctor --json 的输出结构。
type DoctorReport struct {
	Healthy        bool            `json:"healthy"`
	StaleThreshold string          `json:"stale_threshold"`
	TicketsChecked int             `json:"tickets_checked"`
	WorktreesFound int             `json:"worktrees_found"`
	Findings       []DoctorFinding `json:"findings"`
}

// Doctor 巡检全部活跃工单、关联 worktree 与 work/* 分支，检测跑路/僵死、假交卷、
// 新增代码未实现占位与孤儿 worktree/分支；全部健康返回 healthy=true（exit 0），发现异常返回 healthy=false（exit 1）。
func Doctor(root string, opts DoctorOptions, out io.Writer) (bool, error) {
	stale := opts.Stale
	if stale <= 0 {
		stale = DefaultStaleThreshold
	}
	st, err := loadWorkspaceState(root, stale, opts.Now)
	if err != nil {
		return false, err
	}
	if !st.IsRepo {
		return false, fmt.Errorf("%s 不是 Git 仓库，无法执行 handoff doctor", root)
	}

	findings := []DoctorFinding{}

	// 1. 孤儿 / 残缺 worktree
	for _, ow := range st.OrphanWorktrees {
		if ow.Info.Prunable {
			findings = append(findings, DoctorFinding{
				Code:     "PRUNABLE_WORKTREE",
				Severity: "error",
				Ticket:   ow.TicketID,
				Path:     ow.Display,
				Branch:   ow.Info.Branch,
				Message:  fmt.Sprintf("残缺 worktree %s（目录已丢失但 Git 元数据残留）", ow.Display),
				Hint:     "exdevai handoff abort --orphans",
			})
			continue
		}
		hint := "exdevai handoff abort --orphans"
		dirtyNote := ""
		if ow.Dirty {
			dirtyNote = "，且含未提交改动"
			hint = "exdevai handoff abort --orphans --force"
		}
		tidDesc := ow.TicketID
		if tidDesc == "" {
			tidDesc = "<未知工单>"
		}
		findings = append(findings, DoctorFinding{
			Code:     "ORPHAN_WORKTREE",
			Severity: "error",
			Ticket:   ow.TicketID,
			Path:     ow.Display,
			Branch:   ow.Info.Branch,
			Message:  fmt.Sprintf("孤儿 worktree %s（关联工单 %s 已归档或不存在%s）", ow.Display, tidDesc, dirtyNote),
			Hint:     hint,
		})
	}

	// 2. 孤儿 work/* 分支
	for _, br := range st.OrphanBranches {
		tid := strings.TrimPrefix(br, "work/")
		findings = append(findings, DoctorFinding{
			Code:     "ORPHAN_BRANCH",
			Severity: "error",
			Ticket:   tid,
			Branch:   br,
			Message:  fmt.Sprintf("孤儿分支 %s（对应工单 %s 已归档或不存在）", br, tid),
			Hint:     "exdevai handoff abort --orphans --delete-branch",
		})
	}

	// 3. 主工作树残留已失效的 exdevai_ticket 绑定
	if st.OrphanMainBind != "" {
		findings = append(findings, DoctorFinding{
			Code:     "ORPHAN_BINDING",
			Severity: "error",
			Ticket:   st.OrphanMainBind,
			Message:  fmt.Sprintf("主工作树残留失效的工单绑定 %s（该工单已归档或不存在）", st.OrphanMainBind),
			Hint:     "exdevai handoff abort --orphans",
		})
	}

	// 4. 逐工单审计（僵死、脏交付、假交卷、零产出交付、新增 diff 含未实现占位）
	linkedCount := 0
	for _, wt := range st.Worktrees {
		if !wt.Main {
			linkedCount++
		}
	}

	// 统计主仓内处于施工/交付中的非 worktree 工单数，用于决定主仓未绑定时的 diff 归属
	inPlaceActiveCount := 0
	for _, v := range st.Tickets {
		if v.Worktree == nil && isAuditWorkStatus(v.LiveTicket.Status) {
			inPlaceActiveCount++
		}
	}

	for _, v := range st.Tickets {
		id := v.MainTicket.ID
		tk := v.LiveTicket

		for _, extra := range v.ExtraWorktrees {
			findings = append(findings, DoctorFinding{
				Code:     "DUPLICATE_WORKTREE",
				Severity: "error",
				Ticket:   id,
				Path:     displayWorktreePath(st.MainRoot, extra.Path),
				Branch:   extra.Branch,
				Message:  fmt.Sprintf("工单 %s 同时绑定了多个 worktree（冲突目录: %s）", id, displayWorktreePath(st.MainRoot, extra.Path)),
				Hint:     fmt.Sprintf("保留一个工作树并移除多余目录，或执行 exdevai handoff abort %s", id),
			})
		}

		// 4a. STALE：IN_PROGRESS 且超过阈值无提交/文件活动
		if v.Stale {
			age := formatDurationShort(st.Now.Sub(v.LastActivity))
			nonTicketCount := countNonTicketChanges(v)
			hint := fmt.Sprintf("exdevai handoff abort %s", id)
			if len(v.DirtyFiles) > 0 {
				hint += " --force"
			}
			var msg string
			if nonTicketCount == 0 {
				msg = fmt.Sprintf("工单 %s 已停滞 %s（超过阈值 %s）且除工单外零改动，疑似领单后跑路", id, age, formatDurationShort(stale))
			} else {
				msg = fmt.Sprintf("工单 %s 已停滞 %s（超过阈值 %s），尚有 %d 个文件改动未交付，疑似执行中途跑路", id, age, formatDurationShort(stale), nonTicketCount)
			}
			findings = append(findings, DoctorFinding{
				Code:     "STALE",
				Severity: "error",
				Ticket:   id,
				Path:     v.WorktreeDisplay,
				Branch:   v.Branch,
				Message:  msg,
				Hint:     hint,
			})
		}

		// 4b. DIRTY_READY：READY_FOR_REVIEW / PARTIAL_VERIFIED 工作区仍脏
		if (tk.Status == frontmatter.StatusReadyForReview || tk.Status == frontmatter.StatusPartialVerified) && len(v.DirtyFiles) > 0 {
			preview := v.DirtyFiles
			if len(preview) > 3 {
				preview = preview[:3]
			}
			findings = append(findings, DoctorFinding{
				Code:     "DIRTY_READY",
				Severity: "error",
				Ticket:   id,
				Path:     v.WorktreeDisplay,
				Branch:   v.Branch,
				Message:  fmt.Sprintf("工单 %s 状态为 %s，但工作区仍有 %d 处未提交改动（%s）", id, tk.Status, len(v.DirtyFiles), strings.Join(preview, ", ")),
				Hint:     "提交遗留改动或清理工作区后再进入评审/验收",
			})
		}

		// 4c. READY_FOR_REVIEW 防假交卷校验 + 零代码产出校验
		if tk.Status == frontmatter.StatusReadyForReview {
			_, readyIssues := governance.ValidateReadyForReview(v.InspectRoot, tk)
			for _, iss := range readyIssues {
				findings = append(findings, DoctorFinding{
					Code:     iss.Code,
					Severity: "error",
					Ticket:   id,
					Path:     v.File.Rel,
					Branch:   v.Branch,
					Message:  fmt.Sprintf("工单 %s: %s", id, iss.Message),
					Hint:     "补齐验证与 RECEIPT 并确保验收 commit 真实入库，或退回 IN_PROGRESS",
				})
			}
			if base := strings.TrimSpace(tk.BaseCommit); gitutil.IsValidSHA(base) {
				if exists, cerr := gitutil.CommitExists(v.InspectRoot, base); cerr == nil && exists {
					if changed, derr := gitutil.DiffNames(v.InspectRoot, base); derr == nil {
						nonTicket := filterNonTicketFiles(changed)
						if len(nonTicket) == 0 {
							findings = append(findings, DoctorFinding{
								Code:     "EMPTY_DELIVERY",
								Severity: "error",
								Ticket:   id,
								Path:     v.File.Rel,
								Branch:   v.Branch,
								Message:  fmt.Sprintf("工单 %s 标记为 READY_FOR_REVIEW，但 %s..HEAD 除工单文件外无任何改动（疑似空壳假交卷）", id, base),
								Hint:     fmt.Sprintf("核实改动是否已提交；如系误交卷可退回或执行 exdevai handoff abort %s", id),
							})
						}
					}
				}
			}
		}

		// 4d. STUB_IN_DIFF：仅扫描工单新增 diff（base_commit..HEAD + 工作区新增/未跟踪）中的未实现代码占位
		if isAuditWorkStatus(tk.Status) && (v.Worktree != nil || v.BoundInMain || inPlaceActiveCount == 1) {
			stubFindings := scanTicketDiffStubs(v)
			findings = append(findings, stubFindings...)
		}
	}

	report := DoctorReport{
		Healthy:        len(findings) == 0,
		StaleThreshold: formatDurationShort(stale),
		TicketsChecked: len(st.Tickets),
		WorktreesFound: linkedCount,
		Findings:       findings,
	}

	if opts.JSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return false, err
		}
		return report.Healthy, nil
	}

	if report.Healthy {
		fmt.Fprintf(out, "[OK] handoff doctor 检查通过（已巡检 %d 张活跃工单、%d 个关联 worktree，未发现烂尾/僵死/孤儿残留）\n",
			report.TicketsChecked, report.WorktreesFound)
		return true, nil
	}
	for _, f := range findings {
		loc := f.Path
		if f.Line > 0 && loc != "" {
			loc = fmt.Sprintf("%s:%d", loc, f.Line)
		}
		switch {
		case loc != "":
			fmt.Fprintf(out, "[FAIL] [%s] %s: %s\n", f.Code, loc, f.Message)
		case f.Branch != "":
			fmt.Fprintf(out, "[FAIL] [%s] %s: %s\n", f.Code, f.Branch, f.Message)
		default:
			fmt.Fprintf(out, "[FAIL] [%s] %s\n", f.Code, f.Message)
		}
		if f.Hint != "" {
			fmt.Fprintf(out, "         建议: %s\n", f.Hint)
		}
	}
	fmt.Fprintf(out, "[FAIL] handoff doctor 发现 %d 项异常（已巡检 %d 张活跃工单、%d 个关联 worktree）\n",
		len(findings), report.TicketsChecked, report.WorktreesFound)
	return false, nil
}

func isAuditWorkStatus(s frontmatter.Status) bool {
	return s == frontmatter.StatusInProgress ||
		s == frontmatter.StatusPartialVerified ||
		s == frontmatter.StatusReadyForReview ||
		s == frontmatter.StatusBlocked
}

func filterNonTicketFiles(paths []string) []string {
	var out []string
	for _, p := range paths {
		p = glob.ToPOSIX(p)
		if strings.HasPrefix(p, activeDir+"/") || strings.HasPrefix(p, archiveDir+"/") {
			continue
		}
		out = append(out, p)
	}
	return out
}

func countNonTicketChanges(v *ticketView) int {
	seen := map[string]bool{}
	if base := strings.TrimSpace(v.LiveTicket.BaseCommit); gitutil.IsValidSHA(base) {
		if exists, err := gitutil.CommitExists(v.InspectRoot, base); err == nil && exists {
			if diff, derr := gitutil.DiffNames(v.InspectRoot, base); derr == nil {
				for _, p := range filterNonTicketFiles(diff) {
					seen[p] = true
				}
			}
		}
	}
	for _, p := range filterNonTicketFiles(v.DirtyFiles) {
		seen[p] = true
	}
	return len(seen)
}

func scanTicketDiffStubs(v *ticketView) []DoctorFinding {
	tk := v.LiveTicket
	var pats []*glob.Pattern
	if v.Worktree == nil {
		// 主仓内扫描时仅检查落在工单 writable_paths 内的文件，避免跨工单误报
		if compiled, err := glob.CompileAll(tk.WritablePaths); err == nil {
			pats = compiled
		}
	}
	allowFile := func(rel string) bool {
		rel = glob.ToPOSIX(rel)
		if rules.IsStubTestFile(rel) {
			return false
		}
		if v.Worktree == nil && len(pats) > 0 && !glob.MatchAny(pats, rel) {
			return false
		}
		return true
	}

	var lines []gitutil.AddedLine
	if base := strings.TrimSpace(tk.BaseCommit); gitutil.IsValidSHA(base) {
		if exists, err := gitutil.CommitExists(v.InspectRoot, base); err == nil && exists {
			if committed, derr := gitutil.DiffAddedLines(v.InspectRoot, base); derr == nil {
				lines = append(lines, committed...)
			}
		}
	}
	if wtLines, werr := gitutil.WorktreeAddedLines(v.InspectRoot); werr == nil {
		lines = append(lines, wtLines...)
	}

	// 同步扫描未跟踪的新源码文件，防止 AI 写了 todo!() 后未 git add 逃逸检查
	if len(v.DirtyFiles) > 0 {
		trackedList, _ := gitutil.TrackedNames(v.InspectRoot, "")
		tracked := make(map[string]bool, len(trackedList))
		for _, tr := range trackedList {
			tracked[tr] = true
		}
		for _, rel := range v.DirtyFiles {
			rel = glob.ToPOSIX(rel)
			if tracked[rel] || !allowFile(rel) {
				continue
			}
			abs := filepath.Join(v.InspectRoot, filepath.FromSlash(rel))
			info, err := os.Stat(abs)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
				continue
			}
			raw, err := os.ReadFile(abs)
			if err != nil {
				continue
			}
			for i, l := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
				lines = append(lines, gitutil.AddedLine{File: rel, Line: i + 1, Text: l})
			}
		}
	}

	type key struct {
		file string
		line int
	}
	seen := map[key]bool{}
	var out []DoctorFinding
	for _, al := range lines {
		file := glob.ToPOSIX(al.File)
		if !allowFile(file) {
			continue
		}
		k := key{file, al.Line}
		if seen[k] {
			continue
		}
		reason, ok := rules.MatchStubLine(path.Ext(file), al.Text)
		if !ok {
			continue
		}
		seen[k] = true
		out = append(out, DoctorFinding{
			Code:     "STUB_IN_DIFF",
			Severity: "error",
			Ticket:   v.MainTicket.ID,
			Path:     file,
			Line:     al.Line,
			Branch:   v.Branch,
			Message:  fmt.Sprintf("工单 %s 新增代码含未实现占位（%s），疑似烂尾", v.MainTicket.ID, reason),
			Hint:     fmt.Sprintf("补齐实现后再交付；确属有意占位请在行内标注 %s", rules.StubAllowMarker),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Line < out[j].Line
	})
	return out
}

func formatDurationShort(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	if d >= time.Hour {
		h := d / time.Hour
		m := (d % time.Hour) / time.Minute
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	}
	if d >= time.Minute {
		m := d / time.Minute
		s := (d % time.Minute) / time.Second
		if s == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm%ds", m, s)
	}
	return d.String()
}
