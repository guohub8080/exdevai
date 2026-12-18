package handoff

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/governance"
)

// AbortOptions 是 exdevai handoff abort 的选项。
type AbortOptions struct {
	Ref          string // 单工单回收的 id 或路径（与 Orphans 互斥）
	Orphans      bool   // 批量清理孤儿/残缺 worktree、失效绑定与（配合 --delete-branch）孤儿 work/* 分支
	DeleteBranch bool   // 一并删除关联分支（未合入主干的分支需 --force）
	Force        bool   // 允许强制移除含未提交改动的 worktree 或删除未合入分支
	DryRun       bool   // 仅预演将执行的操作，不改动任何文件或 Git 状态
}

// Abort 回收停滞/跑路工单（退回 OPEN、重置 owner、刷新 base_commit、清理 worktree 与绑定），
// 或在 Orphans=true 时批量清理孤儿残留。
// 返回 blocked=true 表示命中安全护栏（脏 worktree 或未合入分支且未传 --force），CLI 应映射为退出码 1；
// 返回 err != nil 表示用法/状态/环境错误，CLI 应映射为退出码 2。
func Abort(root string, opts AbortOptions, out, errW io.Writer) (blocked bool, err error) {
	if opts.Orphans && strings.TrimSpace(opts.Ref) != "" {
		return false, errors.New("--orphans 不能与工单 id 同时指定")
	}
	if !opts.Orphans && strings.TrimSpace(opts.Ref) == "" {
		return false, errors.New("缺少工单 id 或 --orphans")
	}
	st, err := loadWorkspaceState(root, DefaultStaleThreshold, time.Time{})
	if err != nil {
		return false, err
	}
	if !st.IsRepo {
		return false, fmt.Errorf("%s 不是 Git 仓库，无法执行 handoff abort", root)
	}
	if opts.Orphans {
		return abortOrphans(root, st, opts, out, errW)
	}
	return abortSingle(root, st, opts, out, errW)
}

func abortSingle(root string, st *workspaceState, opts AbortOptions, out, errW io.Writer) (bool, error) {
	name, err := activeNameFor(root, strings.TrimSpace(opts.Ref), "回收")
	if err != nil {
		return false, err
	}
	rel := activeDir + "/" + name
	var target *ticketView
	for _, v := range st.Tickets {
		if v.File.Rel == rel || v.MainTicket.ID == strings.TrimSuffix(name, ".md") {
			target = v
			break
		}
	}
	if target == nil {
		return false, fmt.Errorf("工单不存在: %s", rel)
	}
	id := target.MainTicket.ID
	effectiveStatus := target.LiveTicket.Status
	switch effectiveStatus {
	case frontmatter.StatusDraft:
		return false, fmt.Errorf("工单 %s 当前为 DRAFT，无需回收", id)
	case frontmatter.StatusClosed:
		return false, fmt.Errorf("工单 %s 当前为 CLOSED，不能回收", id)
	case frontmatter.StatusOpen:
		if target.Worktree == nil && !target.BoundInMain {
			return false, fmt.Errorf("工单 %s 当前为 OPEN 且无关联 worktree 或本地绑定，无需回收", id)
		}
	}

	if target.Worktree != nil && !target.Worktree.Prunable && gitutil.SamePath(root, target.Worktree.Path) {
		return false, fmt.Errorf("不能在待移除的 worktree 目录（%s）内执行 abort，请切回主仓后重试", target.WorktreeDisplay)
	}

	// 1) 安全前检：在改动任何状态前先校验脏工作区与未合入分支，确保拦截时零副作用
	if target.Worktree != nil && !target.Worktree.Prunable && len(target.DirtyFiles) > 0 && !opts.Force {
		fmt.Fprintf(errW, "[BLOCKED] worktree %s 含 %d 处未提交改动（如 %s），拒绝默认销毁；请先提交/暂存，或加 --force 强制回收\n",
			target.WorktreeDisplay, len(target.DirtyFiles), target.DirtyFiles[0])
		return true, nil
	}

	mainBranch, _ := gitutil.CurrentBranch(st.MainRoot)
	targetBranch := resolveTicketBranch(st.MainRoot, id, target, mainBranch)
	branchMerged := true
	if targetBranch != "" {
		if merged, merr := gitutil.IsAncestor(st.MainRoot, targetBranch, "HEAD"); merr == nil {
			branchMerged = merged
		}
		if opts.DeleteBranch && !branchMerged && !opts.Force {
			fmt.Fprintf(errW, "[BLOCKED] 分支 %s 含未合入主干的提交，拒绝默认删除；强制删除请加 --force，或省略 --delete-branch 仅回收 worktree\n", targetBranch)
			return true, nil
		}
	}

	mainSHA, err := gitutil.ShortSHA(st.MainRoot)
	if err != nil {
		return false, fmt.Errorf("无法读取主仓 HEAD 短 SHA: %w", err)
	}

	tag := "[OK]"
	if opts.DryRun {
		tag = "[DRY-RUN]"
	}

	// 2) 清理关联 worktree 与其绑定
	if target.Worktree != nil {
		if target.Worktree.Prunable {
			if !opts.DryRun {
				if err := gitutil.WorktreePrune(st.MainRoot); err != nil {
					return false, fmt.Errorf("清理残缺 worktree 元数据失败: %w", err)
				}
			}
			fmt.Fprintf(out, "%s 已清理残缺 worktree 元数据: %s\n", tag, target.WorktreeDisplay)
		} else {
			if !opts.DryRun {
				_, _ = governance.ClearBoundTicketIfMatches(target.Worktree.Path, id)
				if err := gitutil.WorktreeRemove(st.MainRoot, target.Worktree.Path, opts.Force); err != nil {
					return false, fmt.Errorf("移除 worktree %s 失败: %w", target.WorktreeDisplay, err)
				}
			}
			fmt.Fprintf(out, "%s 已移除 worktree: %s\n", tag, target.WorktreeDisplay)
		}
	}

	// 3) 清理主仓绑定（若指向本工单）
	if target.BoundInMain {
		if !opts.DryRun {
			if _, err := governance.ClearBoundTicketIfMatches(st.MainRoot, id); err != nil {
				return false, fmt.Errorf("清理主工作树工单绑定失败: %w", err)
			}
		}
		fmt.Fprintf(out, "%s 已清理主工作树工单绑定: %s\n", tag, id)
	}

	// 4) 重置主仓工单 frontmatter：status → OPEN、owner → unassigned、base_commit → 主干 HEAD（不触碰正文）
	mainTicketAbs := filepath.Join(st.MainRoot, filepath.FromSlash(target.File.Rel))
	if fileExists(mainTicketAbs) {
		if !opts.DryRun {
			raw, err := os.ReadFile(mainTicketAbs)
			if err != nil {
				return false, fmt.Errorf("读取 %s: %w", target.File.Rel, err)
			}
			updated, err := frontmatter.UpdateStatus(raw, frontmatter.StatusOpen)
			if err != nil {
				return false, fmt.Errorf("工单 %s: %w", target.File.Rel, err)
			}
			updated, err = frontmatter.UpdateScalar(updated, "owner", "unassigned")
			if err != nil {
				return false, fmt.Errorf("工单 %s: %w", target.File.Rel, err)
			}
			updated, err = frontmatter.UpdateScalar(updated, "base_commit", frontmatter.Scalar(mainSHA))
			if err != nil {
				return false, fmt.Errorf("工单 %s: %w", target.File.Rel, err)
			}
			if err := os.WriteFile(mainTicketAbs, updated, 0o644); err != nil {
				return false, fmt.Errorf("写入 %s: %w", target.File.Rel, err)
			}
		}
		fmt.Fprintf(out, "%s 已退回工单: %s（status: %s → OPEN，owner: unassigned，base_commit: %s）\n",
			tag, target.File.Rel, effectiveStatus, mainSHA)
	}

	// 5) 按需删除分支或提示保留
	if targetBranch != "" {
		if opts.DeleteBranch {
			if !opts.DryRun {
				if err := gitutil.DeleteBranch(st.MainRoot, targetBranch, opts.Force); err != nil {
					return false, fmt.Errorf("删除分支 %s 失败: %w", targetBranch, err)
				}
			}
			fmt.Fprintf(out, "%s 已删除分支: %s\n", tag, targetBranch)
		} else if !branchMerged {
			fmt.Fprintf(out, "[INFO] 分支 %s 含未合入提交，已保留（如需一并删除请追加 --delete-branch --force）\n", targetBranch)
		} else {
			fmt.Fprintf(out, "[INFO] 分支 %s 仍保留（如需一并删除请追加 --delete-branch）\n", targetBranch)
		}
	}
	return false, nil
}

func resolveTicketBranch(mainRoot, id string, target *ticketView, mainBranch string) string {
	if target.Branch != "" && target.Branch != mainBranch {
		return target.Branch
	}
	defaultBr := "work/" + id
	if defaultBr == mainBranch {
		return ""
	}
	branches, err := gitutil.LocalBranches(mainRoot, "work/")
	if err != nil {
		return ""
	}
	for _, b := range branches {
		if b == defaultBr {
			return defaultBr
		}
	}
	return ""
}

func abortOrphans(root string, st *workspaceState, opts AbortOptions, out, errW io.Writer) (bool, error) {
	tag := "[OK]"
	if opts.DryRun {
		tag = "[DRY-RUN]"
	}
	actions := 0
	skipped := 0
	needPrune := false
	stillCheckedOut := map[string]bool{}
	if mainBr, _ := gitutil.CurrentBranch(st.MainRoot); mainBr != "" {
		stillCheckedOut[mainBr] = true
	}
	for _, v := range st.Tickets {
		if v.Branch != "" {
			stillCheckedOut[v.Branch] = true
		}
	}

	// 1. 孤儿 / 残缺 worktree
	for _, ow := range st.OrphanWorktrees {
		if ow.Info.Prunable {
			needPrune = true
			fmt.Fprintf(out, "%s 清理残缺 worktree 元数据: %s\n", tag, ow.Display)
			actions++
			continue
		}
		if gitutil.SamePath(root, ow.Info.Path) {
			fmt.Fprintf(errW, "[BLOCKED] 跳过当前所在工作目录对应的孤儿 worktree: %s（请切回主仓后再清理）\n", ow.Display)
			if ow.Info.Branch != "" {
				stillCheckedOut[ow.Info.Branch] = true
			}
			skipped++
			continue
		}
		if ow.Dirty && !opts.Force {
			fmt.Fprintf(errW, "[BLOCKED] 跳过含未提交改动的孤儿 worktree: %s（强制移除请加 --force）\n", ow.Display)
			if ow.Info.Branch != "" {
				stillCheckedOut[ow.Info.Branch] = true
			}
			skipped++
			continue
		}
		if !opts.DryRun {
			if ow.TicketID != "" {
				_, _ = governance.ClearBoundTicketIfMatches(ow.Info.Path, ow.TicketID)
			}
			if err := gitutil.WorktreeRemove(st.MainRoot, ow.Info.Path, opts.Force); err != nil {
				return false, fmt.Errorf("移除孤儿 worktree %s 失败: %w", ow.Display, err)
			}
		}
		fmt.Fprintf(out, "%s 已移除孤儿 worktree: %s\n", tag, ow.Display)
		actions++
	}
	if needPrune && !opts.DryRun {
		if err := gitutil.WorktreePrune(st.MainRoot); err != nil {
			return false, fmt.Errorf("执行 git worktree prune 失败: %w", err)
		}
	}

	// 2. 主工作树失效绑定
	if st.OrphanMainBind != "" {
		if !opts.DryRun {
			if _, err := governance.ClearBoundTicketIfMatches(st.MainRoot, st.OrphanMainBind); err != nil {
				return false, fmt.Errorf("清理主工作树失效绑定失败: %w", err)
			}
		}
		fmt.Fprintf(out, "%s 已清理主工作树失效工单绑定: %s\n", tag, st.OrphanMainBind)
		actions++
	}

	// 3. 孤儿 work/* 分支
	if len(st.OrphanBranches) > 0 {
		if !opts.DeleteBranch {
			fmt.Fprintf(out, "[INFO] 发现 %d 个孤儿分支（%s）；如需删除请追加 --delete-branch（未合入分支需 --force）\n",
				len(st.OrphanBranches), strings.Join(st.OrphanBranches, ", "))
		} else {
			for _, br := range st.OrphanBranches {
				if stillCheckedOut[br] {
					fmt.Fprintf(errW, "[BLOCKED] 跳过仍被工作树检出的孤儿分支: %s\n", br)
					skipped++
					continue
				}
				merged := false
				if ok, err := gitutil.IsAncestor(st.MainRoot, br, "HEAD"); err == nil {
					merged = ok
				}
				if !merged && !opts.Force {
					fmt.Fprintf(errW, "[BLOCKED] 跳过未合入主干的孤儿分支: %s（强制删除请加 --force）\n", br)
					skipped++
					continue
				}
				if !opts.DryRun {
					if err := gitutil.DeleteBranch(st.MainRoot, br, opts.Force); err != nil {
						return false, fmt.Errorf("删除孤儿分支 %s 失败: %w", br, err)
					}
				}
				fmt.Fprintf(out, "%s 已删除孤儿分支: %s\n", tag, br)
				actions++
			}
		}
	}

	if actions == 0 && skipped == 0 && len(st.OrphanBranches) == 0 {
		fmt.Fprintln(out, "[INFO] 未发现需要回收的孤儿 worktree / 分支 / 绑定")
	}
	return skipped > 0, nil
}
