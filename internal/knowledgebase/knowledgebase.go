// Package knowledgebase 实现柔性个人填坑库：纯文本 Markdown 经验卡 + 极简 YAML frontmatter。
//
// 存储目录默认 <home>/.exdevai/knowledgebase，可用环境变量 EXDEVAI_KNOWLEDGEBASE_DIR 覆盖：
// 正式经验卡位于 <dir>/<id>.md，待审提案位于 <dir>/inbox/<id>.md。目录本身可以是独立 Git 仓库，
// 由使用者自行跨 macOS / Windows 同步。tags 只作语义检索线索，本包不做任何刚性过滤。
package knowledgebase

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guohub8080/exdevai/internal/frontmatter"
)

const (
	// EnvDir 是覆盖知识库根目录的环境变量名。
	EnvDir = "EXDEVAI_KNOWLEDGEBASE_DIR"
	// InboxDir 是待审提案收件箱在知识库根目录下的子目录名。
	InboxDir = "inbox"
)

// UsageError 表示命令行入参缺失或格式非法（如没有 --title、id 含非法字符），
// 区别于重名、不存在等状态错误：CLI 只为它附上用法提示。
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

// usageError / usageErrorf 构造 UsageError。
func usageError(msg string) error { return &UsageError{msg: msg} }

func usageErrorf(format string, args ...any) error {
	return &UsageError{msg: fmt.Sprintf(format, args...)}
}

// Options 是各子命令的公共入参。
type Options struct {
	Dir string           // 知识库根目录；为空时按 DefaultDir 解析
	Out io.Writer        // 标准输出
	Now func() time.Time // 写入 created 与生成时间戳 id 所用的时间源；为空时取 time.Now
}

// DefaultDir 返回知识库根目录：环境变量 EXDEVAI_KNOWLEDGEBASE_DIR 优先，其次 <home>/.exdevai/knowledgebase。
// 读环境变量与取用户主目录的方式由调用方注入，测试用假实现替代，绝不触碰宿主 HOME。
func DefaultDir(lookupEnv func(string) string, userHomeDir func() (string, error)) (string, error) {
	if v := strings.TrimSpace(lookupEnv(EnvDir)); v != "" {
		return v, nil
	}
	home, err := userHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法确定用户主目录；请设置环境变量 %s 或用 --dir 指定知识库目录", EnvDir)
	}
	return filepath.Join(home, ".exdevai", "knowledgebase"), nil
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// store 把 Options 中的知识库根目录解析为绝对路径（相对路径基于当前目录，如 dev_temp/knowledgebase_smoke）。
func (o Options) store() (string, error) {
	dir := strings.TrimSpace(o.Dir)
	if dir == "" {
		var err error
		if dir, err = DefaultDir(os.Getenv, os.UserHomeDir); err != nil {
			return "", err
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("解析知识库目录 %q 失败: %w", dir, err)
	}
	return abs, nil
}

// area 返回正式区（inbox=false）或收件箱（inbox=true）的绝对路径。
func (o Options) area(inbox bool) (string, error) {
	root, err := o.store()
	if err != nil {
		return "", err
	}
	if inbox {
		return filepath.Join(root, InboxDir), nil
	}
	return root, nil
}

// ---- 经验卡 ----

// Card 是一张经验卡的只读视图。
type Card struct {
	ID    string // 以文件名为准：<id>.md
	Title string
	Tags  []string
	Body  string
	Raw   string // 文件全文（show 原样输出）
}

// parseCard 解析经验卡：title 取 frontmatter，缺失时退回正文首个非空行（去掉 Markdown 标题井号）。
// 没有 frontmatter 或解析失败的文件按纯正文处理：目录是柔性的，不因格式问题丢卡。
func parseCard(id, raw string) Card {
	c := Card{ID: id, Raw: raw, Body: strings.TrimSpace(raw), Title: fallbackTitle(strings.TrimSpace(raw))}
	m, err := frontmatter.Parse([]byte(raw))
	if err != nil {
		return c
	}
	c.Body = strings.TrimSpace(m.Body())
	c.Title = fallbackTitle(c.Body)
	if title, ok := m.Get("title"); ok && strings.TrimSpace(title) != "" {
		c.Title = strings.TrimSpace(title)
	}
	c.Tags = m.ListOrScalar("tags")
	return c
}

func fallbackTitle(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); line != "" {
			return line
		}
	}
	return "（无标题）"
}

// listCards 读取 dir 下全部 *.md 经验卡并按 id 排序；目录不存在视为空库。
// 隐藏文件、子目录与不是合法 UTF-8 的文件被跳过。
func listCards(dir string) ([]Card, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cards []Card
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) { // 断掉的符号链接等：跳过，不影响其余卡
			continue
		}
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(raw) {
			continue
		}
		cards = append(cards, parseCard(strings.TrimSuffix(name, ".md"), string(raw)))
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i].ID < cards[j].ID })
	return cards, nil
}

// cell 把文本转为表格单元：竖线与换行会破坏 Markdown 表格结构。
func cell(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(s)
	return strings.ReplaceAll(s, "|", `\|`)
}

func tagsText(tags []string) string { return strings.Join(tags, ", ") }

// Index 表格打印经验卡目录（id | title | tags，按 id 排序）；inbox 为 true 时列出待审提案。
// 为空时打印 [INFO] 并正常返回：空库不是错误。
func Index(o Options, inbox bool) error {
	dir, err := o.area(inbox)
	if err != nil {
		return err
	}
	cards, err := listCards(dir)
	if err != nil {
		return fmt.Errorf("读取知识库目录失败: %w", err)
	}
	if len(cards) == 0 {
		if inbox {
			fmt.Fprintln(o.Out, "[INFO] 收件箱为空")
		} else {
			fmt.Fprintln(o.Out, "[INFO] 知识库为空")
		}
		return nil
	}
	fmt.Fprintln(o.Out, "| id | title | tags |")
	fmt.Fprintln(o.Out, "|---|---|---|")
	for _, c := range cards {
		fmt.Fprintf(o.Out, "| %s | %s | %s |\n", c.ID, cell(c.Title), cell(tagsText(c.Tags)))
	}
	return nil
}

// Search 用多个关键词对所有正式卡做大小写不敏感匹配：每个关键词命中 id / title / tags 记 2 分，
// 仅命中正文记 1 分（元数据命中加权）；按得分降序、id 升序输出 id | score | title | tags。
// 无命中时打印 [INFO] 并正常返回。
func Search(o Options, keywords []string) error {
	var kws []string
	for _, k := range keywords {
		if k = strings.TrimSpace(k); k != "" {
			kws = append(kws, strings.ToLower(k))
		}
	}
	if len(kws) == 0 {
		return usageError("search 需要至少一个非空关键词")
	}
	dir, err := o.area(false)
	if err != nil {
		return err
	}
	cards, err := listCards(dir)
	if err != nil {
		return fmt.Errorf("读取知识库目录失败: %w", err)
	}
	type hit struct {
		card  Card
		score int
	}
	var hits []hit
	for _, c := range cards {
		meta := strings.ToLower(c.ID + "\n" + c.Title + "\n" + strings.Join(c.Tags, "\n"))
		body := strings.ToLower(c.Body)
		score := 0
		for _, k := range kws {
			if strings.Contains(meta, k) {
				score += 2
			} else if strings.Contains(body, k) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{card: c, score: score})
		}
	}
	if len(hits) == 0 {
		fmt.Fprintln(o.Out, "[INFO] 没有匹配的经验卡")
		return nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].card.ID < hits[j].card.ID
	})
	fmt.Fprintln(o.Out, "| id | score | title | tags |")
	fmt.Fprintln(o.Out, "|---|---|---|---|")
	for _, h := range hits {
		fmt.Fprintf(o.Out, "| %s | %d | %s | %s |\n", h.card.ID, h.score, cell(h.card.Title), cell(tagsText(h.card.Tags)))
	}
	return nil
}

// Show 打印指定经验卡的全文（默认正式区，inbox 为 true 时查收件箱）。
// 任一 id 不存在或非法时返回错误，且不输出部分结果。
func Show(o Options, inbox bool, ids []string) error {
	if len(ids) == 0 {
		return usageError("show 需要至少一个经验卡 id")
	}
	dir, err := o.area(inbox)
	if err != nil {
		return err
	}
	var docs, missing []string
	for _, ref := range ids {
		id := strings.TrimSpace(ref)
		if !SafeID(id) {
			return usageErrorf("非法经验卡 id %q（不能为空、不能以 . 开头、不能含路径分隔符）", ref)
		}
		raw, err := os.ReadFile(cardPath(dir, id))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, id)
		case err != nil:
			return err
		default:
			docs = append(docs, strings.TrimRight(string(raw), "\n")+"\n")
		}
	}
	if len(missing) > 0 {
		where := "正式区；收件箱里的提案请加 --inbox"
		if inbox {
			where = "收件箱"
		}
		return fmt.Errorf("经验卡不存在（%s）: %s", where, strings.Join(missing, ", "))
	}
	for i, doc := range docs {
		if i > 0 {
			fmt.Fprintln(o.Out)
		}
		fmt.Fprint(o.Out, doc)
	}
	return nil
}
