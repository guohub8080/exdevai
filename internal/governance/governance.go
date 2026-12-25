// Package governance 实现全部机械治理检查（exdevai check 的 5 项守卫，勾选 guards.rules 后追加第 6 项内置局部硬约束）
// 以及工单写锁越界检查（exdevai scope）。
package governance

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
	"github.com/guohub8080/exdevai/internal/rules"
)

const (
	activeDir         = "handoffs/active"
	archiveDir        = "handoffs/archive"
	templatePath      = "handoffs/TEMPLATE.md"
	statusEnum        = "DRAFT | OPEN | IN_PROGRESS | BLOCKED | PARTIAL_VERIFIED | READY_FOR_REVIEW | CLOSED"
	TicketBindingFile = "exdevai_ticket"
)

// Options 是 check / scope 的公共入参。
type Options struct {
	Root         string
	Cfg          *config.Config
	Out, ErrW    io.Writer
	Ticket       string   // 显式指定的工单（id 或路径），优先级最高
	EnvTicket    string   // EXDEVAI_TICKET
	NoStrictSize bool     // check：AGENTS.md 超限仅打 [INFO]
	AllHits      bool     // check：内置规则打印全部命中，不做 50 处截断
	Commits      []string // scope：显式提交列表
}

// TicketFile 是仓库内的一张工单文件。
type TicketFile struct {
	Rel string // 仓库根相对的 POSIX 路径
	Abs string
	T   *frontmatter.Ticket
}

// Load 读取并解析工单。
func (tf *TicketFile) Load() error {
	data, err := os.ReadFile(tf.Abs)
	if err != nil {
		return err
	}
	t, err := frontmatter.ReadTicket(data)
	if err != nil {
		return fmt.Errorf("frontmatter 解析失败: %w", err)
	}
	tf.T = t
	return nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ActiveTickets 列出 handoffs/active/ 下的工单文件（跳过 . 开头与非 .md），按文件名排序；目录不存在时为空。
func ActiveTickets(root string) ([]*TicketFile, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(activeDir)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", activeDir, err)
	}
	var out []*TicketFile
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		out = append(out, &TicketFile{Rel: activeDir + "/" + name, Abs: filepath.Join(root, filepath.FromSlash(activeDir), name)})
	}
	return out, nil
}

// ResolveTicket 把工单引用解析为仓库内的工单文件；引用为空时返回 found=false。
// 引用可以是工单 id（handoffs/active/<id>.md）或路径（绝对、相对当前目录、相对仓库根）。
func ResolveTicket(root, ref string) (*TicketFile, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, false, nil
	}
	tf, err := locateTicket(root, ref)
	if err != nil {
		return nil, false, err
	}
	if err := tf.Load(); err != nil {
		return nil, false, fmt.Errorf("工单 %s 加载失败: %w", tf.Rel, err)
	}
	return tf, true, nil
}

func locateTicket(root, ref string) (*TicketFile, error) {
	var candidates []string
	if isPathRef(ref) {
		p := filepath.FromSlash(glob.ToPOSIX(ref))
		if filepath.IsAbs(p) {
			candidates = []string{p, p + ".md"}
		} else {
			wd, _ := os.Getwd()
			candidates = []string{filepath.Join(wd, p), filepath.Join(wd, p) + ".md", filepath.Join(root, p), filepath.Join(root, p) + ".md"}
		}
	} else {
		candidates = []string{filepath.Join(root, filepath.FromSlash(activeDir), ref+".md")}
	}
	for _, c := range candidates {
		if fileExists(c) {
			rel, ok := glob.Rel(root, "", c)
			if !ok {
				rel = filepath.ToSlash(c)
			}
			return &TicketFile{Rel: rel, Abs: c}, nil
		}
	}
	return nil, fmt.Errorf("工单不存在: %s", ref)
}

// isPathRef 报告引用是否按路径（而非 id）解析。
func isPathRef(ref string) bool {
	return strings.ContainsAny(ref, `/\`) || strings.HasSuffix(ref, ".md")
}

// TicketBindingPath 返回当前仓库或 worktree 私有 git 目录下的工单绑定文件路径（<git-dir>/exdevai_ticket）。
func TicketBindingPath(root string) (string, error) {
	gitDir, err := gitutil.GitDir(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(gitDir, TicketBindingFile), nil
}

// BindTicket 将工单 id 写入当前仓库或 worktree 的私有 <git-dir>/exdevai_ticket，实现按 worktree 物理隔离。
func BindTicket(root, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", fmt.Errorf("非法工单绑定 id %q", id)
	}
	p, err := TicketBindingPath(root)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(id+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("写入工作树工单绑定 %s: %w", p, err)
	}
	return p, nil
}

// ReadBoundTicket 读取当前仓库或 worktree 的 <git-dir>/exdevai_ticket；非 Git 仓库或文件不存在/为空时返回 ("", false, nil)。
func ReadBoundTicket(root string) (string, bool, error) {
	p, err := TicketBindingPath(root)
	if err != nil {
		return "", false, nil
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("读取工作树工单绑定 %s: %w", p, err)
	}
	id := strings.TrimSpace(string(data))
	if id == "" {
		return "", false, nil
	}
	return id, true, nil
}

// ClearBoundTicketIfMatches 在当前 <git-dir>/exdevai_ticket 指向 ids 中任一工单时将其删除；不匹配或不存在时静默返回 false。
func ClearBoundTicketIfMatches(root string, ids ...string) (bool, error) {
	p, err := TicketBindingPath(root)
	if err != nil {
		return false, nil
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取工作树工单绑定 %s: %w", p, err)
	}
	cur := strings.TrimSpace(string(data))
	if cur == "" {
		return false, nil
	}
	matched := false
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && cur == id {
			matched = true
			break
		}
	}
	if !matched {
		return false, nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("删除工作树工单绑定 %s: %w", p, err)
	}
	return true, nil
}

// resolveBoundTicket 校验 <git-dir>/exdevai_ticket 指向的活跃工单是否存在且处于 IN_PROGRESS / PARTIAL_VERIFIED。
func resolveBoundTicket(root string) (*TicketFile, bool, error) {
	id, ok, err := ReadBoundTicket(root)
	if err != nil || !ok {
		return nil, false, err
	}
	cleanID := strings.TrimSuffix(id, ".md")
	if cleanID == "" || strings.ContainsAny(cleanID, `/\`) || strings.Contains(cleanID, "..") {
		return nil, false, nil
	}
	rel := activeDir + "/" + cleanID + ".md"
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if !fileExists(abs) {
		return nil, false, nil
	}
	tf := &TicketFile{Rel: rel, Abs: abs}
	if err := tf.Load(); err != nil {
		return nil, false, fmt.Errorf("工作树绑定工单 %s 加载失败: %w", rel, err)
	}
	if tf.T.Status != frontmatter.StatusInProgress && tf.T.Status != frontmatter.StatusPartialVerified {
		return nil, false, nil
	}
	return tf, true, nil
}

// PickTicket 选定写锁工单：
//  1. 显式引用 arg（仅 scope）
//  2. 环境变量 EXDEVAI_TICKET
//  3. 当前 git-dir 下的 exdevai_ticket 绑定文件（对应活跃工单存在且处于 IN_PROGRESS / PARTIAL_VERIFIED）
//  4. 仓库内唯一一张 IN_PROGRESS 工单
//
// 没有任何可用来源时返回 found=false；IN_PROGRESS 多于一张且未通过前三级指定时返回错误。
func PickTicket(root, arg, env string) (*TicketFile, bool, error) {
	for _, ref := range []string{arg, env} {
		if tf, found, err := ResolveTicket(root, ref); found || err != nil {
			return tf, found, err
		}
	}
	if tf, found, err := resolveBoundTicket(root); found || err != nil {
		return tf, found, err
	}
	inProgress, err := InProgressTickets(root)
	if err != nil {
		return nil, false, err
	}
	switch len(inProgress) {
	case 0:
		return nil, false, nil
	case 1:
		return inProgress[0], true, nil
	}
	ids := make([]string, 0, len(inProgress))
	for _, tf := range inProgress {
		ids = append(ids, tf.T.ID)
	}
	return nil, false, fmt.Errorf("存在 %d 张 IN_PROGRESS 工单（%s），请显式指定工单路径、设置 EXDEVAI_TICKET 或通过 exdevai handoff claim 绑定当前工作树", len(ids), strings.Join(ids, ", "))
}

// InProgressTickets 返回全部 status == IN_PROGRESS 的活跃工单；任一工单解析失败即报错。
func InProgressTickets(root string) ([]*TicketFile, error) {
	all, err := ActiveTickets(root)
	if err != nil {
		return nil, err
	}
	var out []*TicketFile
	for _, tf := range all {
		if err := tf.Load(); err != nil {
			return nil, fmt.Errorf("工单 %s: %w", tf.Rel, err)
		}
		if tf.T.Status == frontmatter.StatusInProgress {
			out = append(out, tf)
		}
	}
	return out, nil
}

// ResolveVerifyBaseCommit 按优先级非阻塞解析当前活跃工单的 base_commit，供 exdevai verify 注入与增量命令使用：
//  1. envTicket（非空时通过 ResolveTicket 加载；加载失败静默返回 ""）
//  2. 当前工作树 <git-dir>/exdevai_ticket 绑定的活跃工单（存在且处于 IN_PROGRESS / PARTIAL_VERIFIED / READY_FOR_REVIEW）
//  3. handoffs/active/ 下唯一一张 IN_PROGRESS 工单（0 张或多于 1 张均静默返回 ""）
//
// 最终结果须通过 gitutil.IsValidSHA 与 gitutil.CommitExists 校验，否则返回 ""，绝不阻断 verify。
func ResolveVerifyBaseCommit(root, envTicket string) string {
	if strings.TrimSpace(envTicket) != "" {
		tf, found, err := ResolveTicket(root, envTicket)
		if err != nil || !found {
			return ""
		}
		return validVerifyBaseCommit(root, tf.T.BaseCommit)
	}
	if id, ok, err := ReadBoundTicket(root); err == nil && ok {
		cleanID := strings.TrimSuffix(id, ".md")
		if cleanID != "" && !strings.ContainsAny(cleanID, `/\`) && !strings.Contains(cleanID, "..") {
			rel := activeDir + "/" + cleanID + ".md"
			abs := filepath.Join(root, filepath.FromSlash(rel))
			if fileExists(abs) {
				tf := &TicketFile{Rel: rel, Abs: abs}
				if err := tf.Load(); err == nil {
					switch tf.T.Status {
					case frontmatter.StatusInProgress, frontmatter.StatusPartialVerified, frontmatter.StatusReadyForReview:
						return validVerifyBaseCommit(root, tf.T.BaseCommit)
					}
				}
			}
		}
	}
	inProgress, err := InProgressTickets(root)
	if err != nil || len(inProgress) != 1 {
		return ""
	}
	return validVerifyBaseCommit(root, inProgress[0].T.BaseCommit)
}

func validVerifyBaseCommit(root, base string) string {
	base = strings.TrimSpace(base)
	if !gitutil.IsValidSHA(base) {
		return ""
	}
	ok, err := gitutil.CommitExists(root, base)
	if err != nil || !ok {
		return ""
	}
	return base
}

// ---- check ----

// ticketDoc 是已解析的工单文档。
type ticketDoc struct {
	Rel        string // 仓库根相对的 POSIX 路径
	T          *frontmatter.Ticket
	isTemplate bool
}

// loadTickets 读取 TEMPLATE.md（存在时）与 handoffs/active/*.md；解析失败的记为 [FAIL] 明细。
func loadTickets(root string) (docs []*ticketDoc, fails []string, err error) {
	add := func(rel string) error {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("读取工单 %s: %w", rel, err)
		}
		t, err := frontmatter.ReadTicket(data)
		if err != nil {
			fails = append(fails, fmt.Sprintf("[FAIL] 工单解析失败: %s: %v", rel, err))
			return nil
		}
		docs = append(docs, &ticketDoc{Rel: rel, T: t, isTemplate: rel == templatePath})
		return nil
	}
	if fileExists(filepath.Join(root, filepath.FromSlash(templatePath))) {
		if err := add(templatePath); err != nil {
			return nil, nil, err
		}
	}
	active, err := ActiveTickets(root)
	if err != nil {
		return nil, nil, err
	}
	for _, tf := range active {
		if err := add(tf.Rel); err != nil {
			return nil, nil, err
		}
	}
	return docs, fails, nil
}

// Check 依次执行 5 项机械检查，汇总输出全部 [FAIL] 后返回是否通过。
// guards.rules 非空时追加第 6 项"内置局部硬约束"，汇总进度相应变为 [n/6]；未勾选时保持 [5/5]。
// 返回 error 表示环境错误（文件不可读、git 执行失败等），调用方映射为 exit 2。
func Check(o Options) (bool, error) {
	docs, parseFails, err := loadTickets(o.Root)
	if err != nil {
		return false, err
	}
	total := 5
	if len(o.Cfg.Guards.Rules) > 0 {
		total = 6
	}
	type step struct {
		n    int
		name string
	}
	passed := 0
	report := func(s step, ok bool) {
		if ok {
			fmt.Fprintf(o.Out, "[OK] [%d/%d] %s\n", s.n, total, s.name)
			passed++
		}
	}
	if len(o.Cfg.Project.Conventions) > 0 {
		fmt.Fprintf(o.Out, "[INFO] 项目自选规范: %s\n", strings.Join(o.Cfg.Project.Conventions, ", "))
	}
	report(step{1, "工单格式与状态"}, checkTickets(o, docs, parseFails))
	report(step{2, "跨平台验收矩阵一致性"}, checkMatrix(o, docs))
	report(step{3, "活跃工单写锁不相交"}, checkLocks(o, docs))
	ok, err := checkSizes(o)
	if err != nil {
		return false, err
	}
	report(step{4, "AGENTS.md 尺寸上限"}, ok)
	ok, err = checkDevTemp(o)
	if err != nil {
		return false, err
	}
	report(step{5, "dev_temp 守卫"}, ok)

	if total == 6 {
		ok, err := rules.Run(rules.Options{
			Root:        o.Root,
			Out:         o.Out,
			Exclude:     o.Cfg.Guards.RulesExclude,
			RuleConfigs: o.Cfg.Guards.RuleConfigs,
			AllHits:     o.AllHits,
		}, o.Cfg.Guards.Rules)
		if err != nil {
			return false, err
		}
		report(step{6, "内置局部硬约束"}, ok)
	}

	if passed == total {
		fmt.Fprintf(o.Out, "[OK] exdevai check 通过 (%d/%d)\n", passed, total)
		return true, nil
	}
	fmt.Fprintf(o.Out, "[FAIL] exdevai check 未通过 (%d/%d 项通过)\n", passed, total)
	return false, nil
}

// checkTickets 校验必填键、status 枚举、active 下禁止 CLOSED 与正文标题。
func checkTickets(o Options, docs []*ticketDoc, parseFails []string) bool {
	ok := true
	for _, f := range parseFails {
		fmt.Fprintln(o.Out, f)
		ok = false
	}
	for _, d := range docs {
		for _, f := range validateTicket(d) {
			fmt.Fprintln(o.Out, f)
			ok = false
		}
	}
	if ok {
		fmt.Fprintf(o.Out, "[INFO] 已校验 %d 张工单（TEMPLATE + handoffs/active）\n", len(docs))
	}
	return ok
}

// validateTicket 返回工单的全部格式问题（每条为一行 [FAIL]）。
func validateTicket(d *ticketDoc) []string {
	var fails []string
	for _, k := range d.T.Missing() {
		fails = append(fails, fmt.Sprintf("[FAIL] 工单 %s: 缺少必填键 %q", d.Rel, k))
	}
	if s := d.T.Status; s != "" && !s.Valid() {
		fails = append(fails, fmt.Sprintf("[FAIL] 工单 %s: 非法 status %q（须为 %s）", d.Rel, s, statusEnum))
	}
	if !d.isTemplate && d.T.Status == frontmatter.StatusClosed {
		fails = append(fails, fmt.Sprintf("[FAIL] 工单 %s: handoffs/active/ 下禁止 CLOSED（验收归档请执行 exdevai handoff close %s）", d.Rel, d.T.ID))
	}
	if !d.isTemplate && len(d.T.DependsOn) > 0 {
		seenDep := map[string]bool{}
		for _, dep := range d.T.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				fails = append(fails, fmt.Sprintf("[FAIL] 工单 %s: depends_on 包含空项", d.Rel))
				continue
			}
			if dep == d.T.ID {
				fails = append(fails, fmt.Sprintf("[FAIL] 工单 %s: depends_on 不能依赖自身 (%s)", d.Rel, dep))
				continue
			}
			if seenDep[dep] {
				fails = append(fails, fmt.Sprintf("[FAIL] 工单 %s: depends_on 重复依赖 %q", d.Rel, dep))
				continue
			}
			seenDep[dep] = true
		}
	}
	if !d.T.HasHeading("ORDER") {
		fails = append(fails, fmt.Sprintf(`[FAIL] 工单 %s: 正文缺少 "## 1. ORDER" 标题`, d.Rel))
	}
	if !d.T.HasHeading("RECEIPT") {
		fails = append(fails, fmt.Sprintf(`[FAIL] 工单 %s: 正文缺少 "## 2. RECEIPT" 标题`, d.Rel))
	}
	return fails
}

// checkLocks 校验参与写锁的活跃工单两两之间 writable_paths 不相交。
func checkLocks(o Options, docs []*ticketDoc) bool {
	type lock struct {
		id   string
		pats []*glob.Pattern
	}
	var locks []*lock
	ok := true
	for _, d := range docs {
		if !d.T.Status.IsActive() {
			continue
		}
		l := &lock{id: d.T.ID}
		for _, p := range d.T.WritablePaths {
			pat, err := glob.Compile(p)
			if err != nil {
				fmt.Fprintf(o.Out, "[FAIL] 工单 %s: writable_paths 含非法 glob %q: %v\n", d.Rel, p, err)
				ok = false
				continue
			}
			l.pats = append(l.pats, pat)
		}
		locks = append(locks, l)
	}
	for i, a := range locks {
		for _, b := range locks[i+1:] {
			pairs := glob.OverlapLists(a.pats, b.pats)
			if len(pairs) == 0 {
				continue
			}
			ok = false
			fmt.Fprintf(o.Out, "[FAIL] 活跃工单写锁相交: %s × %s\n", a.id, b.id)
			for _, p := range pairs {
				fmt.Fprintf(o.Out, "         - %s ∩ %s\n", p[0], p[1])
			}
		}
	}
	if ok {
		ids := make([]string, 0, len(locks))
		for _, l := range locks {
			ids = append(ids, l.id)
		}
		fmt.Fprintf(o.Out, "[INFO] 参与写锁的活跃工单 %d 张（OPEN / IN_PROGRESS / PARTIAL_VERIFIED）", len(locks))
		if len(ids) > 0 {
			fmt.Fprintf(o.Out, ": %s", strings.Join(ids, ", "))
		}
		fmt.Fprintln(o.Out)
	}
	return ok
}

// Measure 计算 AGENTS.md 的行数与 LF 规范化后的 UTF-8 字节数。
// 行数按 \r\n 或 \n 拆分（末尾换行不计空行）；字节数先把 \r\n 替换为 \n 再统计。
func Measure(data []byte) (lines, size int) {
	lf := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	size = len(lf)
	lines = bytes.Count(lf, []byte("\n"))
	if size > 0 && lf[size-1] != '\n' {
		lines++
	}
	return lines, size
}

// agentsFiles 返回需要检查的 AGENTS.md：仓库根优先，其后为深度 ≤ 3 的子目录
// （跳过 skip_dirs、. 开头目录与不可读子树；不跟随符号链接）。
func agentsFiles(root string, cfg *config.Config) ([]string, error) {
	var out []string
	if fileExists(filepath.Join(root, "AGENTS.md")) {
		out = append(out, "AGENTS.md")
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		depth := strings.Count(filepath.ToSlash(rel), "/") + 1 // 仓库根直属子项深度为 1
		if d.IsDir() {
			name := d.Name()
			if depth > 3 || cfg.Agents.Skip(name) || strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if depth > 1 && d.Name() == "AGENTS.md" { // 根 AGENTS.md 已单独加入
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("遍历 AGENTS.md 失败: %w", err)
	}
	return out, nil
}

// checkSizes 执行 AGENTS.md 行数与 LF 字节上限检查。
func checkSizes(o Options) (bool, error) {
	if !o.Cfg.Agents.CheckSize {
		fmt.Fprintln(o.Out, "[INFO] AGENTS.md 尺寸检查已关闭（agents.check_size = false）")
		return true, nil
	}
	files, err := agentsFiles(o.Root, o.Cfg)
	if err != nil {
		return false, err
	}
	ok := true
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(o.Root, filepath.FromSlash(rel)))
		if err != nil {
			return false, fmt.Errorf("读取 %s: %w", rel, err)
		}
		lines, size := Measure(data)
		maxLines, maxBytes := o.Cfg.Agents.SubMaxLines, o.Cfg.Agents.SubMaxBytes
		if rel == "AGENTS.md" {
			maxLines, maxBytes = o.Cfg.Agents.RootMaxLines, o.Cfg.Agents.RootMaxBytes
		}
		var over []string
		if lines > maxLines {
			over = append(over, fmt.Sprintf("行数 %d > %d", lines, maxLines))
		}
		if size > maxBytes {
			over = append(over, fmt.Sprintf("LF 字节 %d > %d", size, maxBytes))
		}
		if len(over) > 0 {
			prefix := "[FAIL]"
			if !o.NoStrictSize {
				ok = false
			} else {
				prefix = "[INFO]"
			}
			fmt.Fprintf(o.Out, "%s AGENTS.md 超限: %s（%s）\n", prefix, rel, strings.Join(over, "，"))
		} else if rel == "AGENTS.md" { // 仅根文件打印尺寸明细，避免子目录文件刷屏
			fmt.Fprintf(o.Out, "[INFO] %s: 行数 %d/%d，LF 字节 %d/%d\n", rel, lines, maxLines, size, maxBytes)
		}
	}
	return ok, nil
}

// checkDevTemp 执行 dev_temp/ 守卫：根 .gitignore 含有效规则，且 git 未跟踪 dev_temp 下任何文件。
func checkDevTemp(o Options) (bool, error) {
	if !o.Cfg.Guards.RequireDevTempIgnore {
		fmt.Fprintln(o.Out, "[INFO] dev_temp 守卫已关闭（guards.require_dev_temp_ignore = false）")
		return true, nil
	}
	ok := true
	data, err := os.ReadFile(filepath.Join(o.Root, ".gitignore"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fmt.Fprintln(o.Out, "[FAIL] 根 .gitignore 不存在：请加入 dev_temp/ 规则（或执行 exdevai init）")
		ok = false
	case err != nil:
		return false, fmt.Errorf("读取 .gitignore: %w", err)
	case !gitutil.GitignoreHas(data, "dev_temp"):
		fmt.Fprintln(o.Out, "[FAIL] 根 .gitignore 缺少 dev_temp/ 忽略规则")
		ok = false
	}
	tracked, err := gitutil.TrackedNames(o.Root, "dev_temp")
	if err != nil {
		return false, fmt.Errorf("检查 dev_temp 跟踪状态失败: %w", err)
	}
	if len(tracked) > 0 {
		ok = false
		fmt.Fprintf(o.Out, "[FAIL] dev_temp 下有 %d 个被 git 误跟踪的文件（请 git rm --cached）:\n", len(tracked))
		for _, p := range tracked {
			fmt.Fprintf(o.Out, "         - %s\n", p)
		}
	}
	if ok {
		fmt.Fprintln(o.Out, "[INFO] .gitignore 含 dev_temp 规则，且 git 未跟踪 dev_temp 下任何文件")
	}
	return ok, nil
}
