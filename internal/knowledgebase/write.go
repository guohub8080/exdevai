package knowledgebase

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/guohub8080/exdevai/internal/frontmatter"
)

const (
	// MaxTitleRunes 是标题的长度上限。
	MaxTitleRunes = 200
	// maxSlugRunes 是自动生成 id 中来自标题部分的长度上限（留出时间戳后缀的空间）。
	maxSlugRunes = 40
	// idRule 是新建经验卡 id 的规则说明。
	idRule = "仅允许小写字母、数字、- 与 _，且以字母或数字开头，最长 64 个字符"
)

var validIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidID 报告 id 能否用于新建经验卡：仅 [a-z0-9_-]、以字母或数字开头、最长 64，天然杜绝 ../ 之类的路径穿越。
func ValidID(id string) bool { return validIDRe.MatchString(id) }

// SafeID 报告 id 能否安全地用作知识库目录下的文件名主干（用于查找已有卡）：
// 非空、不以 . 开头、不含路径分隔符、冒号与控制字符。外部同步来的卡不受 ValidID 的字符集限制。
func SafeID(id string) bool {
	if id == "" || strings.HasPrefix(id, ".") || strings.ContainsAny(id, `/\:`) {
		return false
	}
	return strings.IndexFunc(id, unicode.IsControl) < 0
}

// AddOptions 是 add 的入参。
type AddOptions struct {
	Title    string
	ID       string // 为空时由标题 / 时间戳自动生成
	Tags     string // 逗号分隔
	Body     string // --body
	BodyFile string // --body-file，与 Body 二选一
	Direct   bool   // 直接写入正式区（默认写入 inbox/ 待人工审阅）
}

// Add 写入一张经验卡：默认进入 inbox/ 待审，Direct 为 true 时直接写入正式区。
// 正式区与收件箱任一已有同 id 的卡都报错；显式传入的 id 必须满足 ValidID。
func Add(o Options, a AddOptions) error {
	title := strings.TrimSpace(a.Title)
	if title == "" {
		return usageError("add 需要用 --title 提供非空标题")
	}
	if strings.IndexFunc(title, unicode.IsControl) >= 0 || utf8.RuneCountInString(title) > MaxTitleRunes || !utf8.ValidString(title) {
		return usageErrorf("标题须为单行文本且不超过 %d 个字符", MaxTitleRunes)
	}
	tags, err := ParseTags(a.Tags)
	if err != nil {
		return err
	}
	body, err := a.body()
	if err != nil {
		return err
	}
	root, err := o.store()
	if err != nil {
		return err
	}
	now := o.now()
	id := strings.TrimSpace(a.ID)
	switch {
	case id == "":
		exists := func(candidate string) bool {
			return cardExists(root, candidate) ||
				cardExists(filepath.Join(root, InboxDir), candidate) ||
				builtinCardExists(o.BuiltinFS, candidate)
		}
		if id, err = generateID(title, now, exists); err != nil {
			return err
		}
	case !ValidID(id):
		return usageErrorf("非法 id %q（%s）", a.ID, idRule)
	default:
		if cardExists(root, id) {
			return fmt.Errorf("正式经验卡已存在: %s", id)
		}
		if cardExists(filepath.Join(root, InboxDir), id) {
			return fmt.Errorf("待审提案已存在: %s（请先处理收件箱中的同名提案）", id)
		}
	}
	path := filepath.Join(root, id+".md")
	noun := "正式经验卡"
	if !a.Direct {
		path = filepath.Join(root, InboxDir, id+".md")
		noun = "待审提案"
	}
	if err := writeCard(path, renderCard(id, title, tags, now, body)); err != nil {
		return fmt.Errorf("写入%s失败: %w", noun, err)
	}
	if a.Direct {
		fmt.Fprintf(o.Out, "[OK] 已写入正式经验卡: %s\n", path)
		return nil
	}
	fmt.Fprintf(o.Out, "[OK] 已写入待审提案: %s（审阅: exdevai knowledgebase inbox list，通过 inbox approve %s，否决 inbox reject %s）\n", path, id, id)
	return nil
}

// body 取得 add 的正文：--body 与 --body-file 必须且只能提供一个，且不能为空白。
func (a AddOptions) body() (string, error) {
	hasBody := strings.TrimSpace(a.Body) != ""
	hasFile := strings.TrimSpace(a.BodyFile) != ""
	switch {
	case hasBody && hasFile:
		return "", usageError("--body 与 --body-file 只能提供一个")
	case !hasBody && !hasFile:
		return "", usageError("add 需要用 --body 或 --body-file 提供非空正文")
	case hasBody:
		if !utf8.ValidString(a.Body) {
			return "", usageError("--body 不是合法的 UTF-8 文本")
		}
		return a.Body, nil
	}
	data, err := os.ReadFile(a.BodyFile)
	if err != nil {
		return "", usageErrorf("无法读取 --body-file %s: %v", a.BodyFile, err)
	}
	if !utf8.Valid(data) {
		return "", usageErrorf("--body-file %s 不是合法的 UTF-8 文本", a.BodyFile)
	}
	return string(data), nil
}

// ParseTags 把逗号分隔的 tags 解析为去空白、去空项的列表。tags 是自由文本，这里不做任何子集过滤，
// 只拦截会破坏卡片格式的控制字符。
func ParseTags(s string) ([]string, error) {
	var tags []string
	for i, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.IndexFunc(item, unicode.IsControl) >= 0 || !utf8.ValidString(item) {
			return nil, usageErrorf("--tags 第 %d 项 %q 含控制字符或不是合法的 UTF-8 文本", i+1, item)
		}
		tags = append(tags, item)
	}
	return tags, nil
}

// slugFromTitle 把标题转成 kebab-case：保留字母与数字（转小写），其余字符一律折叠为单个 -。
func slugFromTitle(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range title {
		switch {
		case 'a' <= r && r <= 'z' || '0' <= r && r <= '9':
			b.WriteRune(r)
			dash = false
		case 'A' <= r && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	// 截断到整词边界，避免把一个词拦腰截断
	if utf8.RuneCountInString(slug) > maxSlugRunes {
		slug = string([]rune(slug)[:maxSlugRunes])
		if i := strings.LastIndexByte(slug, '-'); i > 0 {
			slug = slug[:i]
		}
		slug = strings.TrimRight(slug, "-")
	}
	return slug
}

// generateID 由标题生成 kebab-case id；标题里提取不出可用词（如纯中文）时退回时间戳 id。
// 自动 id 与现有卡重名时追加时间戳后缀，仍重名才报错。
func generateID(title string, now time.Time, exists func(string) bool) (string, error) {
	stamp := now.Format("20060102-150405")
	id := slugFromTitle(title)
	if utf8.RuneCountInString(id) < 2 {
		id = "entry-" + stamp
	}
	if !exists(id) {
		return id, nil
	}
	if stamped := id + "-" + stamp; !exists(stamped) {
		return stamped, nil
	}
	return "", fmt.Errorf("自动生成的 id %q 已存在，请用 --id 另行指定", id+"-"+stamp)
}

// renderCard 生成经验卡全文：frontmatter（id / title / tags / created）+ 空行 + 正文，统一 LF 行尾。
func renderCard(id, title string, tags []string, created time.Time, body string) []byte {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", id)
	fmt.Fprintf(&b, "title: %s\n", frontmatter.Scalar(title))
	b.WriteString("tags: [")
	for i, tag := range tags {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(frontmatter.FlowScalar(tag))
	}
	b.WriteString("]\n")
	fmt.Fprintf(&b, "created: %s\n", created.Format("2006-01-02"))
	b.WriteString("---\n\n")
	b.WriteString(body)
	b.WriteString("\n")
	return []byte(b.String())
}

// cardPath 返回 dir 下 id 对应的经验卡路径（调用方已校验 id）。
func cardPath(dir, id string) string { return filepath.Join(dir, id+".md") }

// cardExists 报告 dir 下是否存在 id 对应的经验卡（普通文件、目录或符号链接均算占用）。
func cardExists(dir, id string) bool {
	_, err := os.Lstat(cardPath(dir, id))
	return err == nil
}

// builtinCardExists 报告只读内置共享卡集合中是否存在 id 对应的经验卡。
func builtinCardExists(fsys fs.FS, id string) bool {
	if fsys == nil {
		return false
	}
	_, err := fs.Stat(fsys, id+".md")
	return err == nil
}

func writeCard(path string, doc []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// O_EXCL：绝不让并发或重名写入悄悄覆盖已有经验卡
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s 已存在", path)
		}
		return err
	}
	if _, err := f.Write(doc); err != nil {
		f.Close()
		os.Remove(path) // 写盘中途失败（如磁盘已满）不留下半截经验卡
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// ---- 收件箱 ----

// InboxList 列出收件箱中的待审提案（同 Index 的收件箱视图）。
func InboxList(o Options) error { return Index(o, true) }

// Approve 把收件箱中的提案原子移入正式区（同一文件系统内 rename，不会出现两边都有或都没有的中间态）。
// 提案不存在、或正式区已有同 id 的卡时返回错误。
func Approve(o Options, ref string) error {
	root, id, src, err := proposalPath(o, ref)
	if err != nil {
		return err
	}
	dst := cardPath(root, id)
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("正式经验卡已存在: %s（如需更新请直接编辑该卡）", id)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("移入正式区失败: %w", err)
	}
	fmt.Fprintf(o.Out, "[OK] 已入库: %s\n", dst)
	return nil
}

// Reject 删除收件箱中的提案；提案不存在时返回错误。
func Reject(o Options, ref string) error {
	_, _, src, err := proposalPath(o, ref)
	if err != nil {
		return err
	}
	if err := os.Remove(src); err != nil {
		return fmt.Errorf("删除提案失败: %w", err)
	}
	fmt.Fprintf(o.Out, "[OK] 已删除提案: %s\n", src)
	return nil
}

// proposalPath 去空白、校验 ref 并定位收件箱中的提案，返回知识库根目录、规范化后的 id 与提案路径。
func proposalPath(o Options, ref string) (root, id, src string, err error) {
	id = strings.TrimSpace(ref)
	if !SafeID(id) {
		return "", "", "", usageErrorf("非法经验卡 id %q（不能为空、不能以 . 开头、不能含路径分隔符）", ref)
	}
	if root, err = o.store(); err != nil {
		return "", "", "", err
	}
	src = cardPath(filepath.Join(root, InboxDir), id)
	if _, err = os.Lstat(src); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", "", fmt.Errorf("待审提案不存在: %s", id)
		}
		return "", "", "", err
	}
	return root, id, src, nil
}
