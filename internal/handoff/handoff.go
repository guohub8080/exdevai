// Package handoff 实现工单状态机命令：status（列表）、new（基于内置模板签发）、close（归档）。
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
func Status(root string, out io.Writer) error {
	tickets, err := governance.ActiveTickets(root)
	if err != nil {
		return err
	}
	if len(tickets) == 0 {
		fmt.Fprintln(out, "[INFO] 无活跃工单")
		return nil
	}
	fmt.Fprintln(out, "| id | status | owner | platforms | writable_paths |")
	fmt.Fprintln(out, "|---|---|---|---|---|")
	for _, tf := range tickets {
		if err := tf.Load(); err != nil {
			return fmt.Errorf("工单 %s: %w", tf.Rel, err)
		}
		t := tf.T
		fmt.Fprintf(out, "| %s | %s | %s | %s | %s |\n", t.ID, t.Status, t.Owner, strings.Join(t.Platforms, ","), strings.Join(t.WritablePaths, ", "))
	}
	return nil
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
	doc, err := render(id, owner, sha, platforms, write)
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
func render(id, owner, sha string, platforms, write []string) ([]byte, error) {
	tmpl, err := frontmatter.ReadTicket(templates.HandoffTemplate())
	if err != nil {
		return nil, fmt.Errorf("内置工单模板损坏: %w", err)
	}
	var b bytes.Buffer
	b.WriteString("---\n")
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

// Close 把 handoffs/active/ 下的工单 status 改为 CLOSED 并移动到 handoffs/archive/（ORDER 与 RECEIPT 正文原样保留）。
// ref 可以是工单 id 或指向 active 工单的路径。
func Close(root, ref string, out io.Writer) error {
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
	return nil
}

// activeName 把引用解析为 handoffs/active/ 下的文件名；指向其他位置的路径一律拒绝。
func activeName(root, ref string) (string, error) {
	if ref == "" {
		return "", errors.New("缺少工单 id 或路径")
	}
	if !strings.ContainsAny(ref, `/\`) {
		ref = strings.TrimSuffix(ref, ".md") + ".md"
		if strings.EqualFold(ref, "TEMPLATE.md") {
			return "", errors.New("TEMPLATE.md 是工单模板，不能归档")
		}
	} else {
		abs := filepath.FromSlash(glob.ToPOSIX(ref))
		if !filepath.IsAbs(abs) {
			if wd, err := os.Getwd(); err == nil {
				if candidate := filepath.Join(wd, abs); fileExists(candidate) {
					abs = candidate
				}
			}
			abs = filepath.Join(root, abs)
		}
		rel, ok := glob.Rel(root, "", abs)
		if !ok || !strings.HasPrefix(rel, activeDir+"/") {
			return "", fmt.Errorf("只能归档 %s/ 下的工单，实际引用: %s", activeDir, ref)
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
