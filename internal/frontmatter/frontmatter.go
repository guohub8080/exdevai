// Package frontmatter 提供工单 YAML frontmatter 的最小子集解析、必填键校验，
// 以及只改写单个标量（如 status）、其余字节原样保留的原地更新能力。
//
// 支持的子集：`key: value` 标量（裸值、单引号、双引号，裸值可带 ` #` 行内注释）、
// 块列表（`- item`）与行内列表（`[a, b]`）；注释行与空行被跳过；重复键报错。
// 结束 `---` 之后的正文逐字节保留，供 `## 1. ORDER` / `## 2. RECEIPT` 校验与表格解析。
package frontmatter

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Status 是工单状态机的取值。
type Status string

const (
	StatusDraft           Status = "DRAFT"
	StatusOpen            Status = "OPEN"
	StatusInProgress      Status = "IN_PROGRESS"
	StatusBlocked         Status = "BLOCKED"
	StatusPartialVerified Status = "PARTIAL_VERIFIED"
	StatusReadyForReview  Status = "READY_FOR_REVIEW"
	StatusClosed          Status = "CLOSED"
)

// AllStatuses 按状态机顺序列出全部合法取值。
func AllStatuses() []Status {
	return []Status{StatusDraft, StatusOpen, StatusInProgress, StatusBlocked, StatusPartialVerified, StatusReadyForReview, StatusClosed}
}

// Valid 报告状态是否在枚举内。
func (s Status) Valid() bool {
	for _, v := range AllStatuses() {
		if s == v {
			return true
		}
	}
	return false
}

// IsActive 报告状态是否属于参与写锁的活跃状态（OPEN / IN_PROGRESS / PARTIAL_VERIFIED）。
func (s Status) IsActive() bool {
	return s == StatusOpen || s == StatusInProgress || s == StatusPartialVerified
}

var (
	bom       = []byte("\xef\xbb\xbf")
	keyRe     = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*:(.*)$`)
	headingRe = map[string]*regexp.Regexp{
		"ORDER":   regexp.MustCompile(`(?m)^##\s+1\.\s+ORDER`),
		"RECEIPT": regexp.MustCompile(`(?m)^##\s+2\.\s+RECEIPT`),
	}
)

// Field 是 frontmatter 中的一个键；标量存 Value，列表存 List（空列表为非 nil 空切片）。
type Field struct {
	Key    string
	Value  string
	List   []string
	IsList bool
	line   int
}

// Meta 是解析后的 frontmatter 与正文的只读视图；SetScalar 基于其保存的原始字节产出新文档。
type Meta struct {
	raw    []byte // 去掉 BOM 的原文
	bom    bool
	lines  []line
	fields []Field
	byKey  map[string]int // 键 → fields 下标
	body   string
}

type line struct {
	start   int // 行内容起始（不含缩进裁剪）
	end     int // 行内容结束（不含行终止符）
	termEnd int // 行终止符结束
}

func splitLines(b []byte) []line {
	var ls []line
	for s := 0; s < len(b); {
		i := bytes.IndexByte(b[s:], '\n')
		if i < 0 {
			ls = append(ls, line{s, len(b), len(b)})
			break
		}
		e := s + i
		if e > s && b[e-1] == '\r' {
			e--
		}
		ls = append(ls, line{s, e, s + i + 1})
		s += i + 1
	}
	return ls
}

func (m *Meta) lineText(i int) string { return string(m.raw[m.lines[i].start:m.lines[i].end]) }

// Parse 解析带 frontmatter 的工单文档。
func Parse(data []byte) (*Meta, error) {
	m := &Meta{byKey: map[string]int{}}
	m.raw = data
	if bytes.HasPrefix(data, bom) {
		m.raw = data[len(bom):]
		m.bom = true
	}
	if !utf8.Valid(m.raw) {
		return nil, errors.New("不是合法的 UTF-8 文本")
	}
	m.lines = splitLines(m.raw)
	if len(m.lines) == 0 || strings.TrimSpace(m.lineText(0)) != "---" {
		return nil, errors.New("缺少 frontmatter：首行须为 ---")
	}
	closing := -1
	for i := 1; i < len(m.lines); i++ {
		if t := strings.TrimSpace(m.lineText(i)); t == "---" || t == "..." {
			closing = i
			break
		}
	}
	if closing < 0 {
		return nil, errors.New("frontmatter 未闭合：缺少结束 ---")
	}
	listIdx := -1 // 当前正在收集列表项的键在 fields 中的下标
	for i := 1; i < closing; i++ {
		trimmed := strings.TrimSpace(m.lineText(i))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "-" || strings.HasPrefix(trimmed, "- ") {
			if listIdx < 0 {
				return nil, fmt.Errorf("第 %d 行: 列表项缺少所属键", i+1)
			}
			m.fields[listIdx].List = append(m.fields[listIdx].List, scalarValue(strings.TrimSpace(trimmed[1:])))
			continue
		}
		listIdx = -1
		kv := keyRe.FindStringSubmatch(trimmed)
		if kv == nil {
			return nil, fmt.Errorf("第 %d 行: 无法解析 %q（期望 key: value 或 - item）", i+1, trimmed)
		}
		key, rest := kv[1], strings.TrimSpace(kv[2])
		if _, dup := m.byKey[key]; dup {
			return nil, fmt.Errorf("第 %d 行: 重复键 %q", i+1, key)
		}
		f := Field{Key: key, line: i}
		switch {
		case strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") && len(rest) >= 2:
			// 行内列表 [a, b]
			f.IsList = true
			f.List = []string{}
			if inner := strings.TrimSpace(rest[1 : len(rest)-1]); inner != "" {
				for _, item := range strings.Split(inner, ",") {
					f.List = append(f.List, scalarValue(strings.TrimSpace(item)))
				}
			}
		case scalarValue(rest) == "":
			// 仅有键（或仅带注释）：视为空列表，后续的 - item 归入该键
			f.IsList = true
			f.List = []string{}
			listIdx = len(m.fields)
		default:
			f.Value = scalarValue(rest)
		}
		m.fields = append(m.fields, f)
		m.byKey[key] = len(m.fields) - 1
	}
	m.body = string(m.raw[m.lines[closing].termEnd:])
	return m, nil
}

// scalarValue 去掉引号与行内注释，得到标量的实际文本。
func scalarValue(s string) string {
	if s == "" {
		return ""
	}
	if s[0] == '\'' {
		if j := strings.IndexByte(s[1:], '\''); j >= 0 {
			return s[1 : 1+j]
		}
		return strings.TrimSpace(s[1:])
	}
	if s[0] == '"' {
		var b strings.Builder
		for i := 1; i < len(s); i++ {
			if s[i] == '"' {
				return b.String()
			}
			if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
			}
			b.WriteByte(s[i])
		}
		return strings.TrimSpace(b.String())
	}
	// 裸值：以 # 开头或空白后的 # 视为注释
	if s[0] == '#' {
		return ""
	}
	if j := strings.Index(s, " #"); j >= 0 {
		s = s[:j]
	} else if j := strings.Index(s, "\t#"); j >= 0 {
		s = s[:j]
	}
	return strings.TrimSpace(s)
}

// Fields 按出现顺序返回全部键。
func (m *Meta) Fields() []Field { return m.fields }

// Get 返回标量键的值；列表键或不存在时返回 ("", false)。
func (m *Meta) Get(key string) (string, bool) {
	i, ok := m.byKey[key]
	if !ok || m.fields[i].IsList {
		return "", false
	}
	return m.fields[i].Value, true
}

// List 返回列表键的全部项；不存在时返回 (nil, false)。
func (m *Meta) List(key string) ([]string, bool) {
	i, ok := m.byKey[key]
	if !ok || !m.fields[i].IsList {
		return nil, false
	}
	return m.fields[i].List, true
}

// ListOrScalar 以列表形式返回键的取值：标量视为单元素列表，缺失或空值为 nil。
func (m *Meta) ListOrScalar(key string) []string {
	if i, ok := m.byKey[key]; ok {
		f := &m.fields[i]
		if f.IsList {
			return f.List
		}
		if f.Value != "" {
			return []string{f.Value}
		}
	}
	return nil
}

// Body 返回结束 `---` 之后的正文（逐字节保留，含其后的首个换行）。
func (m *Meta) Body() string { return m.body }

// HasHeading 报告正文是否含 `## 1. ORDER`（name = "ORDER"）或 `## 2. RECEIPT`（name = "RECEIPT"），
// 且标题词后不紧跟英文字母（等价于 spec 中的 (?![A-Za-z]) 负向先行断言）。
func (m *Meta) HasHeading(name string) bool {
	re := headingRe[name]
	if re == nil {
		return false
	}
	body := m.body
	for offset := 0; ; {
		loc := re.FindStringIndex(body[offset:])
		if loc == nil {
			return false
		}
		end := offset + loc[1]
		if end >= len(body) || !isASCIILetter(body[end]) {
			return true
		}
		offset = end
	}
}

func isASCIILetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// SetScalar 产出把 key 的标量值替换为 value 的新文档：只重写该行的值，
// 行终止符（LF/CRLF）、注释、其他键与正文全部逐字节保留。key 不存在或为列表时返回 (nil, false)。
func (m *Meta) SetScalar(key, value string) ([]byte, bool) {
	i, ok := m.byKey[key]
	if !ok || m.fields[i].IsList {
		return nil, false
	}
	ln := m.lines[m.fields[i].line]
	out := make([]byte, 0, len(m.raw)+len(value))
	if m.bom {
		out = append(out, bom...)
	}
	out = append(out, m.raw[:ln.start]...)
	out = append(out, key+": "+value...)
	out = append(out, m.raw[ln.end:]...)
	return out, true
}

// UpdateStatus 把工单文档的 status 原地改为目标值，其余字节保持不变。
func UpdateStatus(data []byte, status Status) ([]byte, error) {
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	out, ok := m.SetScalar("status", string(status))
	if !ok {
		return nil, errors.New("frontmatter 缺少标量键 status，无法更新状态")
	}
	return out, nil
}

// UpdateScalar 把工单文档的指定标量键原地改为目标值，其余字节保持不变。
func UpdateScalar(data []byte, key, value string) ([]byte, error) {
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	out, ok := m.SetScalar(key, value)
	if !ok {
		return nil, fmt.Errorf("frontmatter 缺少标量键 %s，无法更新", key)
	}
	return out, nil
}

// Ticket 是带类型的工单视图。
type Ticket struct {
	Path          string // 读取时的文件路径
	ID            string
	Status        Status
	Owner         string
	BaseCommit    string
	DependsOn     []string // 可选前置依赖工单 id 列表
	Platforms     []string // 缺省 ["any"]；显式为空时为空切片
	WritablePaths []string
	Meta          *Meta
}

// RequiredKeys 是必填键（platforms_required、depends_on 可选）。
var RequiredKeys = []string{"id", "status", "owner", "base_commit", "writable_paths"}

// ReadTicket 从文档字节构建工单视图（只做语法解析，不做必填校验）。
func ReadTicket(data []byte) (*Ticket, error) {
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	t := &Ticket{Meta: m}
	t.ID, _ = m.Get("id")
	t.Owner, _ = m.Get("owner")
	if s, ok := m.Get("status"); ok {
		t.Status = Status(s)
	}
	t.BaseCommit, _ = m.Get("base_commit")
	t.DependsOn = m.ListOrScalar("depends_on")
	t.Platforms = platformsOf(m)
	t.WritablePaths = m.ListOrScalar("writable_paths")
	return t, nil
}

// LoadTicket 读取并解析工单文件。
func LoadTicket(path string) (*Ticket, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	t, err := ReadTicket(data)
	if err != nil {
		return nil, err
	}
	t.Path = path
	return t, nil
}

// platformsOf 读取 platforms_required：缺省视为 ["any"]，显式为空则保持为空。
func platformsOf(m *Meta) []string {
	if i, ok := m.byKey["platforms_required"]; ok {
		if m.fields[i].IsList {
			return append([]string{}, m.fields[i].List...)
		}
		if v := m.fields[i].Value; v != "" {
			return []string{v}
		}
	}
	return []string{"any"}
}

// Missing 返回取值为空的必填键（按 RequiredKeys 顺序）；为空表示校验通过。
func (t *Ticket) Missing() []string {
	var missing []string
	for _, k := range RequiredKeys {
		var v string
		switch k {
		case "id":
			v = t.ID
		case "status":
			v = string(t.Status)
		case "owner":
			v = t.Owner
		case "base_commit":
			v = t.BaseCommit
		case "writable_paths":
			for _, p := range t.WritablePaths {
				if strings.TrimSpace(p) != "" {
					v = p
					break
				}
			}
		}
		if strings.TrimSpace(v) == "" {
			missing = append(missing, k)
		}
	}
	return missing
}

// HasHeading 见 Meta.HasHeading。
func (t *Ticket) HasHeading(name string) bool { return t.Meta.HasHeading(name) }

// RequiredPlatforms 返回需要跨平台验收矩阵的平台列表；
// 无需校验（缺省 any 或显式为空）时返回 nil。
func (t *Ticket) RequiredPlatforms() []string {
	if len(t.Platforms) == 0 {
		return nil
	}
	if len(t.Platforms) == 1 && strings.EqualFold(strings.TrimSpace(t.Platforms[0]), "any") {
		return nil
	}
	return t.Platforms
}
