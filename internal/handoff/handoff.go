// Package handoff 实现工单状态机命令：status（列表）、new（基于内置模板签发）、
// claim（认领并按 worktree 绑定）、close（归档）与 sync-base（刷新活跃工单的 base_commit）。
package handoff

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
	"github.com/guohub8080/exdevai/internal/governance"
	"github.com/guohub8080/exdevai/internal/templates"
)

const (
	activeDir  = "handoffs/active"
	archiveDir = "handoffs/archive"
)

var (
	idRe       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	platformRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	nameRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.md$`)
)

// NewOptions 是 exdevai handoff new 的选项。
type NewOptions struct {
	ID        string
	Owner     string   // 为空时填 unassigned
	Platforms []string // 为空时填 any
	Write     []string // 为空时填 internal/**
	Depends   []string // 可选前置依赖工单 id 列表（--depends a,b）
}

// ClaimOptions 是 exdevai handoff claim 的选项。
type ClaimOptions struct {
	Ref      string // 工单 id 或路径
	Owner    string // 可选：非空时更新 frontmatter owner
	Worktree bool   // 是否基于当前 HEAD 创建隔离 git worktree
	Dir      string // 可选：worktree 目录（为空默认 dev_temp/worktrees/<id>）
	Branch   string // 可选：worktree 分支名（为空默认 work/<id>；仅与 Worktree 联用）
	Commit   bool   // 是否显式暂存该工单并生成规范认领提交
}

// CloseOptions 是 exdevai handoff close 的选项。
type CloseOptions struct {
	RefreshDependents bool // 归档后将依赖本工单的 OPEN/DRAFT 下游工单 base_commit 刷新为当前 HEAD
}

// SplitList 把逗号分隔的列表参数拆成去空白、去空项的切片。
func SplitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Status 表格打印 handoffs/active/ 下的工单；没有工单时打印 [INFO]。
// 若任一活跃工单声明了 depends_on，则追加 depends_on 列展示就绪状态（READY / WAIT）。
func Status(root string, out io.Writer) error {
	tickets, err := governance.ActiveTickets(root)
	if err != nil {
		return err
	}
	if len(tickets) == 0 {
		fmt.Fprintln(out, "[INFO] 无活跃工单")
		return nil
	}
	activeStatus := make(map[string]frontmatter.Status, len(tickets))
	hasDepends := false
	for _, tf := range tickets {
		if err := tf.Load(); err != nil {
			return fmt.Errorf("工单 %s: %w", tf.Rel, err)
		}
		activeStatus[tf.T.ID] = tf.T.Status
		if len(tf.T.DependsOn) > 0 {
			hasDepends = true
		}
	}
	if !hasDepends {
		fmt.Fprintln(out, "| id | status | owner | platforms | writable_paths |")
		fmt.Fprintln(out, "|---|---|---|---|---|")
		for _, tf := range tickets {
			t := tf.T
			fmt.Fprintf(out, "| %s | %s | %s | %s | %s |\n", t.ID, t.Status, t.Owner, strings.Join(t.Platforms, ","), strings.Join(t.WritablePaths, ", "))
		}
		return nil
	}
	archived := archivedIDs(root)
	fmt.Fprintln(out, "| id | status | owner | platforms | writable_paths | depends_on |")
	fmt.Fprintln(out, "|---|---|---|---|---|---|")
	for _, tf := range tickets {
		t := tf.T
		fmt.Fprintf(out, "| %s | %s | %s | %s | %s | %s |\n",
			t.ID, t.Status, t.Owner, strings.Join(t.Platforms, ","), strings.Join(t.WritablePaths, ", "),
			formatDepends(t.DependsOn, activeStatus, archived))
	}
	return nil
}

// archivedIDs 返回 handoffs/archive/ 下已归档工单的 id 集合（以去 .md 后缀的文件名与 frontmatter id 共同索引）。
func archivedIDs(root string) map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(archiveDir)))
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		out[strings.TrimSuffix(name, ".md")] = true
		if tk, lerr := frontmatter.LoadTicket(filepath.Join(root, filepath.FromSlash(archiveDir), name)); lerr == nil && tk.ID != "" {
			out[tk.ID] = true
		}
	}
	return out
}

func unreadyDepends(deps []string, active map[string]frontmatter.Status, archived map[string]bool) []string {
	var waiting []string
	for _, raw := range deps {
		dep := strings.TrimSpace(raw)
		if dep == "" {
			continue
		}
		if st, ok := active[dep]; ok {
			waiting = append(waiting, dep+":"+string(st))
			continue
		}
		if archived[dep] {
			continue
		}
		waiting = append(waiting, dep+":missing")
	}
	return waiting
}

func formatDepends(deps []string, active map[string]frontmatter.Status, archived map[string]bool) string {
	if len(deps) == 0 {
		return "-"
	}
	waiting := unreadyDepends(deps, active, archived)
	if len(waiting) == 0 {
		return "READY (" + strings.Join(deps, ", ") + ")"
	}
	return "WAIT (" + strings.Join(waiting, ", ") + ")"
}

// New 基于内置模板在 handoffs/active/<id>.md 生成新工单（status: OPEN，base_commit 取 HEAD 短 SHA）。
func New(root string, o NewOptions, out io.Writer) error {
	id := strings.TrimSuffix(strings.TrimSpace(o.ID), ".md")
	if strings.Contains(id, "..") || strings.EqualFold(id, "TEMPLATE") || !idRe.MatchString(id) {
		return fmt.Errorf("非法工单 id %q（字母或数字开头，仅含字母、数字、- _ .）", o.ID)
	}
	owner := strings.TrimSpace(o.Owner)
	if owner == "" {
		owner = "unassigned"
	}
	platforms := o.Platforms
	if len(platforms) == 0 {
		platforms = []string{"any"}
	}
	for _, p := range platforms {
		if !platformRe.MatchString(p) {
			return fmt.Errorf("非法平台名 %q（仅含字母、数字、- _ .）", p)
		}
	}
	if len(platforms) > 1 {
		for _, p := range platforms {
			if strings.EqualFold(p, "any") {
				return errors.New("平台 any 表示不限平台，不能与其他平台并列")
			}
		}
	}
	write := o.Write
	if len(write) == 0 {
		write = []string{"internal/**"}
	}
	if _, err := glob.CompileAll(write); err != nil {
		return fmt.Errorf("--write 含非法 glob: %w", err)
	}
	var depends []string
	if len(o.Depends) > 0 {
		seenDep := map[string]bool{}
		depends = make([]string, 0, len(o.Depends))
		for _, raw := range o.Depends {
			dep := strings.TrimSuffix(strings.TrimSpace(raw), ".md")
			if strings.Contains(dep, "..") || strings.EqualFold(dep, "TEMPLATE") || !idRe.MatchString(dep) {
				return fmt.Errorf("--depends 含非法工单 id %q（字母或数字开头，仅含字母、数字、- _ .）", raw)
			}
			if dep == id {
				return fmt.Errorf("--depends 不能依赖自身 %q", id)
			}
			if seenDep[dep] {
				return fmt.Errorf("--depends 重复指定工单 %q", dep)
			}
			seenDep[dep] = true
			depends = append(depends, dep)
		}
	}
	rel := activeDir + "/" + id + ".md"
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if _, err := os.Lstat(abs); err == nil {
		return fmt.Errorf("工单已存在: %s", rel)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	sha, err := gitutil.ShortSHA(root)
	if err != nil {
		return fmt.Errorf("无法读取 HEAD 的短 SHA（%s 须是已有提交的 Git 仓库）: %w", root, err)
	}
	doc, err := render(id, owner, sha, platforms, write, depends)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(abs, doc, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", rel, err)
	}
	fmt.Fprintf(out, "[OK] 已创建工单: %s（status: OPEN，base_commit: %s）\n", rel, sha)
	return nil
}

// render 用内置模板的键序与正文生成新工单文档。
func render(id, owner, sha string, platforms, write, depends []string) ([]byte, error) {
	tmpl, err := frontmatter.ReadTicket(templates.HandoffTemplate())
	if err != nil {
		return nil, fmt.Errorf("内置工单模板损坏: %w", err)
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	wroteDepends := false
	for _, f := range tmpl.Meta.Fields() {
		scalar, isScalar := "", false
		var list []string
		switch f.Key {
		case "id":
			scalar, isScalar = id, true
		case "status":
			scalar, isScalar = string(frontmatter.StatusOpen), true
		case "owner":
			scalar, isScalar = owner, true
		case "base_commit":
			scalar, isScalar = sha, true
		case "depends_on":
			if len(depends) == 0 {
				continue
			}
			list = depends
			wroteDepends = true
		case "platforms_required":
			list = platforms
		case "writable_paths":
			list = write
		default: // 模板中的其他键原样保留
			if f.IsList {
				list = f.List
			} else {
				scalar, isScalar = f.Value, true
			}
		}
		if isScalar {
			fmt.Fprintf(&b, "%s: %s\n", f.Key, frontmatter.Scalar(scalar))
			if f.Key == "base_commit" && len(depends) > 0 && !wroteDepends {
				b.WriteString("depends_on:\n")
				for _, d := range depends {
					fmt.Fprintf(&b, "  - %s\n", frontmatter.Scalar(d))
				}
				wroteDepends = true
			}
			continue
		}
		fmt.Fprintf(&b, "%s:\n", f.Key)
		for _, v := range list {
			fmt.Fprintf(&b, "  - %s\n", frontmatter.Scalar(v))
		}
	}
	b.WriteString("---\n")
	b.WriteString(fillMatrix(tmpl.Meta.Body(), platforms))
	return b.Bytes(), nil
}

// fillMatrix 用必验平台重建模板 RECEIPT 中的验收矩阵行（保持其余正文逐字节不变）。
func fillMatrix(body string, platforms []string) string {
	lines := strings.Split(body, "\n")
	for i := 0; i+1 < len(lines); i++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "| 平台 |") || !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "|-") {
			continue
		}
		j := i + 2
		for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
			j++
		}
		rows := make([]string, 0, len(platforms))
		for _, p := range platforms {
			rows = append(rows, "| "+p+" |  |  |  | PENDING |")
		}
		out := make([]string, 0, len(lines)+len(rows))
		out = append(out, lines[:i+2]...)
		out = append(out, rows...)
		out = append(out, lines[j:]...)
		return strings.Join(out, "\n")
	}
	return body
}

// Claim 认领一张 OPEN 活跃工单：校验状态与 depends_on 就绪度，按需基于当前 HEAD 创建隔离 worktree，
// 将目标工作树的私有 git-dir 绑定到该工单（<git-dir>/exdevai_ticket），并原地更新 frontmatter
// （status → IN_PROGRESS、可选 owner、base_commit → 认领前 HEAD 短 SHA，绝不触碰 ORDER/RECEIPT 正文）；
// 若启用 Commit，则显式暂存工单文件并生成规范认领提交。
func Claim(root string, o ClaimOptions, out io.Writer) error {
	if strings.TrimSpace(o.Branch) != "" && !o.Worktree {
		return errors.New("--branch 仅在与 --worktree 联用时有效")
	}
	name, err := activeNameFor(root, strings.TrimSpace(o.Ref), "认领")
	if err != nil {
		return err
	}
	rel := activeDir + "/" + name
	src := filepath.Join(root, filepath.FromSlash(rel))
	if !fileExists(src) {
		return fmt.Errorf("工单不存在: %s", rel)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tk, err := frontmatter.ReadTicket(data)
	if err != nil {
		return fmt.Errorf("工单 %s: %w", rel, err)
	}
	id := strings.TrimSpace(tk.ID)
	if id == "" {
		id = strings.TrimSuffix(name, ".md")
	}
	switch tk.Status {
	case frontmatter.StatusOpen:
	case frontmatter.StatusDraft:
		return fmt.Errorf("工单 %s 当前状态为 DRAFT，请先置为 OPEN 后再认领", id)
	default:
		return fmt.Errorf("工单 %s 当前状态为 %s，仅允许认领 OPEN 状态的工单", id, tk.Status)
	}
	if len(tk.DependsOn) > 0 {
		activeTickets, err := governance.ActiveTickets(root)
		if err != nil {
			return err
		}
		activeStatus := make(map[string]frontmatter.Status, len(activeTickets))
		for _, tf := range activeTickets {
			if err := tf.Load(); err != nil {
				return fmt.Errorf("工单 %s: %w", tf.Rel, err)
			}
			activeStatus[tf.T.ID] = tf.T.Status
		}
		if waiting := unreadyDepends(tk.DependsOn, activeStatus, archivedIDs(root)); len(waiting) > 0 {
			return fmt.Errorf("工单 %s 的前置依赖尚未就绪: WAIT (%s)", id, strings.Join(waiting, ", "))
		}
	}

	baseSHA, err := gitutil.ShortSHA(root)
	if err != nil {
		return fmt.Errorf("无法读取 HEAD 的短 SHA（%s 须是已有提交的 Git 仓库）: %w", root, err)
	}

	targetRoot := root
	if o.Worktree {
		wtDir := strings.TrimSpace(o.Dir)
		if wtDir == "" {
			wtDir = "dev_temp/worktrees/" + id
		}
		wtAbs := filepath.FromSlash(glob.ToPOSIX(wtDir))
		if !filepath.IsAbs(wtAbs) {
			wtAbs = filepath.Join(root, wtAbs)
		}
		wtAbs = filepath.Clean(wtAbs)
		if _, err := os.Lstat(wtAbs); err == nil {
			return fmt.Errorf("worktree 目录已存在: %s", wtDir)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		branch := strings.TrimSpace(o.Branch)
		if branch == "" {
			branch = "work/" + id
		}
		if err := os.MkdirAll(filepath.Dir(wtAbs), 0o755); err != nil {
			return fmt.Errorf("创建 worktree 父目录失败: %w", err)
		}
		if err := gitutil.WorktreeAdd(root, wtAbs, branch); err != nil {
			return fmt.Errorf("创建 worktree 失败: %w", err)
		}
		targetRoot = wtAbs
		fmt.Fprintf(out, "[OK] 已创建 worktree: %s（branch: %s，base: %s）\n", glob.ToPOSIX(wtDir), branch, baseSHA)
	}

	targetTicket := filepath.Join(targetRoot, filepath.FromSlash(rel))
	targetData := data
	if fileExists(targetTicket) {
		targetData, err = os.ReadFile(targetTicket)
		if err != nil {
			return fmt.Errorf("读取 %s: %w", rel, err)
		}
	}
	updated, err := frontmatter.UpdateStatus(targetData, frontmatter.StatusInProgress)
	if err != nil {
		return fmt.Errorf("工单 %s: %w", rel, err)
	}
	owner := strings.TrimSpace(o.Owner)
	if owner != "" {
		updated, err = frontmatter.UpdateScalar(updated, "owner", frontmatter.Scalar(owner))
		if err != nil {
			return fmt.Errorf("工单 %s: %w", rel, err)
		}
	}
	updated, err = frontmatter.UpdateScalar(updated, "base_commit", frontmatter.Scalar(baseSHA))
	if err != nil {
		return fmt.Errorf("工单 %s: %w", rel, err)
	}
	if err := os.MkdirAll(filepath.Dir(targetTicket), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(targetTicket, updated, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", rel, err)
	}

	bindingPath, err := governance.BindTicket(targetRoot, id)
	if err != nil {
		return fmt.Errorf("绑定工作树工单失败: %w", err)
	}
	if owner != "" {
		fmt.Fprintf(out, "[OK] 已认领工单: %s（status: IN_PROGRESS，owner: %s，base_commit: %s）\n", rel, owner, baseSHA)
	} else {
		fmt.Fprintf(out, "[OK] 已认领工单: %s（status: IN_PROGRESS，base_commit: %s）\n", rel, baseSHA)
	}
	fmt.Fprintf(out, "[OK] 已绑定工作树工单: %s → %s\n", id, filepath.ToSlash(bindingPath))

	if o.Commit {
		if err := gitutil.AddPaths(targetRoot, rel); err != nil {
			return fmt.Errorf("暂存工单 %s 失败: %w", rel, err)
		}
		msg := "docs(handoff): claim " + id
		if err := gitutil.CommitOnly(targetRoot, msg, rel); err != nil {
			return fmt.Errorf("生成认领提交失败: %w", err)
		}
		commitSHA, _ := gitutil.ShortSHA(targetRoot)
		fmt.Fprintf(out, "[OK] 已生成认领提交: %s（%s）\n", commitSHA, msg)
	}
	return nil
}

// Close 把 handoffs/active/ 下的工单 status 改为 CLOSED 并移动到 handoffs/archive/（ORDER 与 RECEIPT 正文原样保留）。
// ref 可以是工单 id 或指向 active 工单的路径。
func Close(root, ref string, out io.Writer) error {
	return CloseWithOptions(root, ref, CloseOptions{}, out)
}

// CloseWithOptions 归档活跃工单，并可选地将依赖本工单的 OPEN/DRAFT 下游工单 base_commit 刷新为当前 HEAD。
func CloseWithOptions(root, ref string, opts CloseOptions, out io.Writer) error {
	name, err := activeName(root, strings.TrimSpace(ref))
	if err != nil {
		return err
	}
	src := filepath.Join(root, filepath.FromSlash(activeDir), name)
	if !fileExists(src) {
		return fmt.Errorf("工单不存在: %s/%s", activeDir, name)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	closedTK, err := frontmatter.ReadTicket(data)
	if err != nil {
		return fmt.Errorf("工单 %s/%s: %w", activeDir, name, err)
	}
	updated, err := frontmatter.UpdateStatus(data, frontmatter.StatusClosed)
	if err != nil {
		return fmt.Errorf("工单 %s/%s: %w", activeDir, name, err)
	}
	dstRel := archiveDir + "/" + name
	dst := filepath.Join(root, filepath.FromSlash(dstRel))
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("归档目标已存在: %s", dstRel)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// 先移动再改写：任何一步失败时工单始终只存在于一个位置
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("移动工单失败: %w", err)
	}
	if err := os.WriteFile(dst, updated, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", dstRel, err)
	}
	fmt.Fprintf(out, "[OK] 工单已归档: %s/%s → %s（status: CLOSED）\n", activeDir, name, dstRel)

	closedID := strings.TrimSpace(closedTK.ID)
	if closedID == "" {
		closedID = strings.TrimSuffix(name, ".md")
	}
	if cleared, cerr := governance.ClearBoundTicketIfMatches(root, closedID, strings.TrimSuffix(name, ".md")); cerr != nil {
		return fmt.Errorf("清理工作树工单绑定失败: %w", cerr)
	} else if cleared {
		fmt.Fprintf(out, "[INFO] 已清理当前工作树工单绑定: %s\n", closedID)
	}
	return handleClosedDependents(root, closedID, opts.RefreshDependents, out)
}

func handleClosedDependents(root, closedID string, refresh bool, out io.Writer) error {
	active, err := governance.ActiveTickets(root)
	if err != nil {
		return err
	}
	var dependents []*governance.TicketFile
	for _, tf := range active {
		if err := tf.Load(); err != nil {
			continue
		}
		for _, dep := range tf.T.DependsOn {
			if strings.TrimSpace(dep) == closedID {
				dependents = append(dependents, tf)
				break
			}
		}
	}
	if len(dependents) == 0 {
		return nil
	}
	if !refresh {
		var openIDs []string
		for _, tf := range dependents {
			if tf.T.Status == frontmatter.StatusOpen || tf.T.Status == frontmatter.StatusDraft {
				openIDs = append(openIDs, tf.T.ID)
			}
		}
		if len(openIDs) > 0 {
			fmt.Fprintf(out, "[INFO] 发现依赖 %s 的待开工工单: %s（合入主干后可执行 exdevai handoff sync-base --all 刷新 base_commit）\n",
				closedID, strings.Join(openIDs, ", "))
		}
		return nil
	}
	sha, err := gitutil.ShortSHA(root)
	if err != nil {
		return fmt.Errorf("刷新下游工单 base_commit 失败: 无法读取 HEAD 的短 SHA: %w", err)
	}
	for _, tf := range dependents {
		if tf.T.Status != frontmatter.StatusOpen && tf.T.Status != frontmatter.StatusDraft {
			fmt.Fprintf(out, "[INFO] 下游工单 %s 当前状态为 %s，跳过刷新 base_commit\n", tf.T.ID, tf.T.Status)
			continue
		}
		if err := refreshTicketBase(tf, sha, out); err != nil {
			return err
		}
	}
	return nil
}

// SyncBase 将指定活跃工单（或 all=true 时全部 OPEN/DRAFT 活跃工单）的 base_commit 刷新为当前 HEAD 短 SHA。
func SyncBase(root, ref string, all bool, out io.Writer) error {
	sha, err := gitutil.ShortSHA(root)
	if err != nil {
		return fmt.Errorf("无法读取 HEAD 的短 SHA（%s 须是已有提交的 Git 仓库）: %w", root, err)
	}
	if all {
		active, err := governance.ActiveTickets(root)
		if err != nil {
			return err
		}
		count := 0
		for _, tf := range active {
			if err := tf.Load(); err != nil {
				return fmt.Errorf("工单 %s: %w", tf.Rel, err)
			}
			if tf.T.Status != frontmatter.StatusOpen && tf.T.Status != frontmatter.StatusDraft {
				continue
			}
			if err := refreshTicketBase(tf, sha, out); err != nil {
				return err
			}
			count++
		}
		if count == 0 {
			fmt.Fprintln(out, "[INFO] 无可刷新的 OPEN / DRAFT 活跃工单")
		}
		return nil
	}
	name, err := activeName(root, strings.TrimSpace(ref))
	if err != nil {
		return err
	}
	rel := activeDir + "/" + name
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if !fileExists(abs) {
		return fmt.Errorf("工单不存在: %s", rel)
	}
	tf := &governance.TicketFile{Rel: rel, Abs: abs}
	if err := tf.Load(); err != nil {
		return fmt.Errorf("工单 %s: %w", rel, err)
	}
	return refreshTicketBase(tf, sha, out)
}

func refreshTicketBase(tf *governance.TicketFile, sha string, out io.Writer) error {
	oldBase := strings.TrimSpace(tf.T.BaseCommit)
	if oldBase == sha {
		fmt.Fprintf(out, "[INFO] 工单 %s 的 base_commit 已是最新 (%s)\n", tf.Rel, sha)
		return nil
	}
	data, err := os.ReadFile(tf.Abs)
	if err != nil {
		return err
	}
	updated, err := frontmatter.UpdateScalar(data, "base_commit", frontmatter.Scalar(sha))
	if err != nil {
		return fmt.Errorf("工单 %s: %w", tf.Rel, err)
	}
	if err := os.WriteFile(tf.Abs, updated, 0o644); err != nil {
		return fmt.Errorf("写入 %s: %w", tf.Rel, err)
	}
	fmt.Fprintf(out, "[OK] 已刷新工单 base_commit: %s（%s → %s）\n", tf.Rel, oldBase, sha)
	return nil
}

// activeName 把引用解析为 handoffs/active/ 下的文件名；指向其他位置的路径一律拒绝。
func activeName(root, ref string) (string, error) {
	return activeNameFor(root, ref, "归档")
}

func activeNameFor(root, ref, action string) (string, error) {
	if ref == "" {
		return "", errors.New("缺少工单 id 或路径")
	}
	if !strings.ContainsAny(ref, `/\`) {
		ref = strings.TrimSuffix(ref, ".md") + ".md"
		if strings.EqualFold(ref, "TEMPLATE.md") {
			return "", fmt.Errorf("TEMPLATE.md 是工单模板，不能%s", action)
		}
	} else {
		abs := filepath.FromSlash(glob.ToPOSIX(ref))
		if !filepath.IsAbs(abs) {
			if wd, err := os.Getwd(); err == nil {
				if candidate := filepath.Join(wd, abs); fileExists(candidate) {
					abs = candidate
				}
			}
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(root, abs)
			}
		}
		rel, ok := glob.Rel(root, "", abs)
		if !ok || !strings.HasPrefix(rel, activeDir+"/") {
			return "", fmt.Errorf("只能%s %s/ 下的工单，实际引用: %s", action, activeDir, ref)
		}
		ref = strings.TrimPrefix(rel, activeDir+"/")
	}
	if !nameRe.MatchString(ref) {
		return "", fmt.Errorf("非法工单文件名 %q", ref)
	}
	return ref, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
