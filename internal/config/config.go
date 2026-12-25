// Package config 提供 exdevai.toml 的零依赖 TOML 子集解析器与默认值模型。
//
// 支持的干净子集：整行/行内注释、空行、单段节头 [section] 与两段节头 [verify.<target>]、
// 整数/布尔/字符串标量、字符串数组、以及供 steps 使用的内联表数组（均可跨多行、允许尾逗号）。
// 重复键、重复节头、未闭合引号/括号、未知节/键与类型不符一律返回带行号的明确错误。
// 文件缺失时全部字段取内置默认值，使 exdevai 在未配置的仓库也能开箱运行。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guohub8080/exdevai/internal/glob"
	"github.com/guohub8080/exdevai/internal/rules"
)

const (
	// FileName 是配置文件在仓库根下的固定文件名。
	FileName = "exdevai.toml"
	// LocalFileName 是仅存于本机、随 dev_temp/ 被 git 忽略的 verify 环境覆盖文件路径。
	LocalFileName = "dev_temp/exdevai.local.toml"
)

// Project 声明本项目的自选规范标签（软约束显式声明，便于跨仓 AI 与人一眼识别）。
type Project struct {
	Conventions []string // 本项目显式采纳的规范标签（如 ["ts-pkg", "verdaccio-local"]）；缺省为空
}

// Agents 收敛 AGENTS.md 尺寸上限与遍历时跳过的目录名。
type Agents struct {
	CheckSize    bool     // 是否启用 AGENTS.md 尺寸上限检查（默认 true；false 关闭）
	RootMaxLines int      // 根 AGENTS.md 行数上限
	RootMaxBytes int      // 根 AGENTS.md LF 规范化字节上限
	SubMaxLines  int      // 子目录 AGENTS.md 行数上限
	SubMaxBytes  int      // 子目录 AGENTS.md LF 规范化字节上限
	SkipDirs     []string // 遍历子目录时跳过的目录名
}

// Skip 报告名为 name 的目录是否在跳过名单内。
func (a Agents) Skip(name string) bool {
	for _, d := range a.SkipDirs {
		if d == name {
			return true
		}
	}
	return false
}

// Guards 是硬拦截开关。
type Guards struct {
	RequireDevTempIgnore bool                        // 校验 .gitignore 含 dev_temp/ 且 git 未跟踪 dev_temp 任何文件
	BlockAIPush          bool                        // hook pre-push / agent-guard 拦截 git push
	BlockTmpPaths        bool                        // hook agent-guard 拦截持久 /tmp/ 与 /private/tmp/ 写入 exdevai:allow-tmp
	Rules                []string                    // 已启用的内置局部硬约束（check 的第 6 项）；缺省为空 = 不启用、零开销
	RulesExclude         []string                    // 可选 POSIX glob 数组：文件扫描类内置规则跳过匹配路径（git-lf 不受影响）
	RuleConfigs          map[string]rules.RuleConfig // 可选单条规则自选范围与参数（[rules.<name>]）
}

// BaseCommitPlaceholder 是 changed_cmd 中用于替换为当前活跃工单 base_commit 的占位符。
const BaseCommitPlaceholder = "{{base_commit}}"

// Step 是一条门禁命令。
type Step struct {
	Cmd        string   // 命令行；dir 为空时在仓库根执行，相对路径基于仓库根
	ChangedCmd string   // 可选增量命令（非 --full 且存在活跃工单 base_commit 时优先选用，支持 {{base_commit}}）
	FullCmd    string   // 可选全量命令（--full 或 EXDEVAI_VERIFY_FULL=1 时优先选用）
	Inputs     []string // 可选非空 POSIX glob 数组：开启跨 worktree 步骤输入指纹缓存
	Dir        string
	OS         []string      // 可选操作系统白名单（规范化为 GOOS：darwin / linux / windows）；空表示全平台执行
	Timeout    time.Duration // 可选单步超时（<=0 时继承 VerifyTarget.Timeout）
}

// NormalizeOS 校验并规范化门禁步骤的 os 名称（严格小写：darwin、macos→darwin、linux、windows）。
func NormalizeOS(name string) (string, bool) {
	switch name {
	case "darwin", "macos":
		return "darwin", true
	case "linux", "windows":
		return name, true
	default:
		return "", false
	}
}

// MatchesOS 报告 goos（runtime.GOOS 或 macos 别名）是否命中该步骤的 os 过滤；未配置 os 时对全部平台生效。
func (s Step) MatchesOS(goos string) bool {
	if len(s.OS) == 0 {
		return true
	}
	norm, ok := NormalizeOS(goos)
	if !ok {
		norm = goos
	}
	for _, o := range s.OS {
		if o == norm {
			return true
		}
	}
	return false
}

// VerifyTarget 是一个具名门禁目标。
type VerifyTarget struct {
	Name          string
	Lock          string            // 可选跨进程资源互斥锁名（存 ~/.exdevai/locks/<name>.lock）
	LockTimeout   time.Duration     // 可选等锁超时（<=0 表示不限时；仅在配置 lock 时有效）
	LowPriority   bool              // 可选低优先级运行子进程，防止桌面 UI / GPU 卡死
	Timeout       time.Duration     // 可选单步默认超时（<=0 表示不限时）
	PrependPath   []string          // 可选前置加入 PATH 的目录列表（按声明顺序前置）
	Env           map[string]string // 可选额外注入环境变量（覆盖同名继承变量）
	EnvOrder      []string          // 保留 env 键定义顺序
	LocalOverride bool              // 是否命中了 dev_temp/exdevai.local.toml 的本机覆盖
	Steps         []Step
}

// Config 是 exdevai.toml 的完整模型。
type Config struct {
	Project Project
	Agents  Agents
	Guards  Guards
	Targets []VerifyTarget // 保持文件中的定义顺序
}

// Default 返回内置默认值。
func Default() Config {
	return Config{
		Agents: Agents{
			CheckSize:    true,
			RootMaxLines: 180,
			RootMaxBytes: 16384,
			SubMaxLines:  100,
			SubMaxBytes:  8192,
			SkipDirs: []string{
				"node_modules", "dev_temp", "target", "dist", "dist-playground",
				".git", "__pycache__", ".venv", "vendor",
			},
		},
		Guards: Guards{
			RequireDevTempIgnore: true,
			BlockAIPush:          true,
			BlockTmpPaths:        true,
		},
	}
}

// Target 按名称查找门禁目标。
func (c *Config) Target(name string) (VerifyTarget, bool) {
	for _, t := range c.Targets {
		if t.Name == name {
			return t, true
		}
	}
	return VerifyTarget{}, false
}

// TargetNames 按定义顺序返回全部目标名。
func (c *Config) TargetNames() []string {
	names := make([]string, 0, len(c.Targets))
	for _, t := range c.Targets {
		names = append(names, t.Name)
	}
	return names
}

// Load 读取仓库根下的 exdevai.toml，并在存在 dev_temp/exdevai.local.toml 时叠加本机 verify 环境覆盖；
// exdevai.toml 不存在时返回默认值，语法或语义错误返回带文件名的错误。
func Load(root string) (*Config, error) {
	path := filepath.Join(root, FileName)
	data, err := os.ReadFile(path)
	var cfg *Config
	switch {
	case errors.Is(err, fs.ErrNotExist):
		def := Default()
		cfg = &def
	case err != nil:
		return nil, fmt.Errorf("读取 %s: %w", FileName, err)
	default:
		cfg, err = Parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", FileName, err)
		}
	}
	localPath := filepath.Join(root, filepath.FromSlash(LocalFileName))
	localData, lerr := os.ReadFile(localPath)
	if errors.Is(lerr, fs.ErrNotExist) {
		return cfg, nil
	}
	if lerr != nil {
		return nil, fmt.Errorf("读取 %s: %w", LocalFileName, lerr)
	}
	if err := ApplyLocalOverride(cfg, localData); err != nil {
		return nil, fmt.Errorf("%s: %w", LocalFileName, err)
	}
	return cfg, nil
}

// Parse 解析 exdevai.toml 内容；未出现的键保持默认值。
func Parse(data []byte) (*Config, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("不是合法的 UTF-8 文本")
	}
	src := string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	doc, err := parseTokens(toks)
	if err != nil {
		return nil, err
	}
	return doc.build()
}

// ---- 词法 ----

type kind uint8

const (
	tEOF kind = iota
	tNewline
	tIdent
	tString
	tInt
	tBool
	tLBracket // [
	tRBracket // ]
	tLBrace   // {
	tRBrace   // }
	tEqual    // =
	tComma    // ,
	tDot      // .
)

type token struct {
	kind kind
	text string
	line int
}

var (
	intRe      = regexp.MustCompile(`^[+-]?[0-9]+$`)
	identRe    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	lockNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

var punctKind = map[byte]kind{'[': tLBracket, ']': tRBracket, '{': tLBrace, '}': tRBrace, '=': tEqual, ',': tComma, '.': tDot}

type lexer struct {
	src  string
	pos  int
	line int
	toks []token
}

func lex(src string) ([]token, error) {
	l := &lexer{src: src, line: 1}
	return l.run()
}

func (l *lexer) emit(k kind, text string) {
	l.toks = append(l.toks, token{kind: k, text: text, line: l.line})
}

func (l *lexer) run() ([]token, error) {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.pos++
		case c == '\n':
			l.emit(tNewline, "\n")
			l.pos++
			l.line++
		case c == '#':
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
		case punctKind[c] != 0:
			l.emit(punctKind[c], string(c))
			l.pos++
		case c == '"' || c == '\'':
			s, err := l.lexString()
			if err != nil {
				return nil, err
			}
			l.emit(tString, s)
		default:
			if err := l.lexBare(); err != nil {
				return nil, err
			}
		}
	}
	l.emit(tEOF, "")
	return l.toks, nil
}

func isBareDelim(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '#', '"', '\'':
		return true
	}
	return punctKind[c] != 0
}

// lexBare 读取一个裸词并归类为整数、布尔或标识符。
func (l *lexer) lexBare() error {
	start, line := l.pos, l.line
	for l.pos < len(l.src) && !isBareDelim(l.src[l.pos]) {
		l.pos++
	}
	w := l.src[start:l.pos]
	switch {
	case intRe.MatchString(w):
		l.emit(tInt, w)
	case w == "true" || w == "false":
		l.emit(tBool, w)
	case identRe.MatchString(w):
		l.emit(tIdent, w)
	default:
		return fmt.Errorf("第 %d 行: 非法的裸值 %q（字符串请加引号）", line, w)
	}
	return nil
}

// lexString 读取双引号（支持转义）或单引号（字面量）字符串；换行或文件结尾视为未闭合。
func (l *lexer) lexString() (string, error) {
	q, line := l.src[l.pos], l.line
	l.pos++
	if q == '\'' {
		j := strings.IndexByte(l.src[l.pos:], '\'')
		if j < 0 || strings.Contains(l.src[l.pos:l.pos+j], "\n") {
			return "", fmt.Errorf("第 %d 行: 未闭合的单引号字符串", line)
		}
		s := l.src[l.pos : l.pos+j]
		l.pos += j + 1
		return s, nil
	}
	var b strings.Builder
	for {
		if l.pos >= len(l.src) || l.src[l.pos] == '\n' {
			return "", fmt.Errorf("第 %d 行: 未闭合的双引号字符串", line)
		}
		c := l.src[l.pos]
		if c == '"' {
			l.pos++
			return b.String(), nil
		}
		if c != '\\' {
			b.WriteByte(c)
			l.pos++
			continue
		}
		if l.pos+1 >= len(l.src) {
			return "", fmt.Errorf("第 %d 行: 未闭合的双引号字符串", line)
		}
		e := l.src[l.pos+1]
		switch e {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case '"', '\\':
			b.WriteByte(e)
		case 'u', 'U':
			n := 4
			if e == 'U' {
				n = 8
			}
			if l.pos+2+n > len(l.src) {
				return "", fmt.Errorf("第 %d 行: 非法的 \\%c 转义", line, e)
			}
			v, err := strconv.ParseUint(l.src[l.pos+2:l.pos+2+n], 16, 32)
			if err != nil {
				return "", fmt.Errorf("第 %d 行: 非法的 \\%c 转义", line, e)
			}
			b.WriteRune(rune(v))
			l.pos += n
		default:
			return "", fmt.Errorf("第 %d 行: 不支持的转义 \\%c", line, e)
		}
		l.pos += 2
	}
}

// ---- 语法：先解析为通用树（保留行号与重复检测），再映射到 Config ----

type value struct {
	kind string // string | int | bool | array | inline
	str  string
	num  int64
	b    bool
	arr  []value
	tbl  *table
	line int
}

func (v value) is(kind string) bool { return v.kind == kind }

func (v value) describe() string {
	switch v.kind {
	case "string":
		return fmt.Sprintf("字符串 %q", v.str)
	case "int":
		return fmt.Sprintf("整数 %d", v.num)
	case "bool":
		return fmt.Sprintf("布尔 %t", v.b)
	case "array":
		return "数组"
	case "inline":
		return "内联表"
	}
	return v.kind
}

// table 是一个保持键序的表（节或内联表）。
type table struct {
	keys []string
	vals map[string]value
	line int
}

func newTable() *table { return &table{vals: map[string]value{}} }

type document struct {
	root     *table // 任何节头之前的键值对
	sections map[string]*table
	order    []string // 节头出现顺序（点号连接的名称）
}

type parser struct {
	toks []token
	i    int
}

func (p *parser) cur() token { return p.toks[p.i] }

func (p *parser) advance() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}
	return t
}

func (p *parser) fail(t token, format string, args ...any) error {
	return fmt.Errorf("第 %d 行: %s", t.line, fmt.Sprintf(format, args...))
}

func describeTok(t token) string {
	switch t.kind {
	case tEOF:
		return "文件结尾"
	case tNewline:
		return "换行"
	}
	return fmt.Sprintf("%q", t.text)
}

func (p *parser) expect(k kind, what string) (token, error) {
	t := p.cur()
	if t.kind != k {
		return t, p.fail(t, "期望 %s，实际为 %s", what, describeTok(t))
	}
	return p.advance(), nil
}

// skipBlank 跳过换行（数组与内联表内部允许跨行）。
func (p *parser) skipBlank() {
	for p.cur().kind == tNewline {
		p.advance()
	}
}

// endOfLine 要求当前位于换行或文件结尾，并吞掉该换行。
func (p *parser) endOfLine() error {
	t := p.cur()
	if t.kind == tEOF {
		return nil
	}
	if t.kind != tNewline {
		return p.fail(t, "行尾存在多余内容 %s", describeTok(t))
	}
	p.advance()
	return nil
}

func parseTokens(toks []token) (*document, error) {
	p := &parser{toks: toks}
	d := &document{root: newTable(), sections: map[string]*table{}}
	cur := d.root
	for {
		t := p.cur()
		if t.kind == tEOF {
			return d, nil
		}
		if t.kind == tNewline {
			p.advance()
			continue
		}
		if t.kind == tLBracket {
			p.advance()
			nameTok, err := p.expect(tIdent, "节名")
			if err != nil {
				return nil, err
			}
			names := []string{nameTok.text}
			if p.cur().kind == tDot {
				p.advance()
				sub, err := p.expect(tIdent, "子节名")
				if err != nil {
					return nil, err
				}
				names = append(names, sub.text)
			}
			if _, err := p.expect(tRBracket, "]"); err != nil {
				return nil, err
			}
			if p.cur().kind == tDot {
				return nil, p.fail(p.cur(), "节头最多两段（[section] 或 [verify.<target>]）")
			}
			if err := p.endOfLine(); err != nil {
				return nil, err
			}
			name := strings.Join(names, ".")
			if d.sections[name] != nil {
				return nil, p.fail(t, "重复节头 [%s]", name)
			}
			tbl := newTable()
			tbl.line = t.line
			d.sections[name] = tbl
			d.order = append(d.order, name)
			cur = tbl
			continue
		}
		keyTok, err := p.expect(tIdent, "键名")
		if err != nil {
			return nil, err
		}
		if p.cur().kind == tDot {
			return nil, p.fail(p.cur(), "不支持点号键 %q（仅节头可写作 [verify.<target>]）", keyTok.text)
		}
		if _, err := p.expect(tEqual, "="); err != nil {
			return nil, err
		}
		v, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		if cur.vals[keyTok.text].kind != "" {
			return nil, p.fail(keyTok, "重复键 %q", keyTok.text)
		}
		cur.keys = append(cur.keys, keyTok.text)
		cur.vals[keyTok.text] = v
		if err := p.endOfLine(); err != nil {
			return nil, err
		}
	}
}

func (p *parser) parseValue() (value, error) {
	t := p.advance()
	switch t.kind {
	case tString:
		return value{kind: "string", str: t.text, line: t.line}, nil
	case tInt:
		n, err := strconv.ParseInt(t.text, 10, 64)
		if err != nil {
			return value{}, p.fail(t, "整数超出范围 %q", t.text)
		}
		return value{kind: "int", num: n, line: t.line}, nil
	case tBool:
		return value{kind: "bool", b: t.text == "true", line: t.line}, nil
	case tLBracket:
		return p.parseArray(t)
	case tLBrace:
		return p.parseInline(t)
	}
	return value{}, p.fail(t, "期望值（字符串/整数/布尔/数组/内联表），实际为 %s", describeTok(t))
}

func (p *parser) parseArray(open token) (value, error) {
	items := []value{}
	for {
		p.skipBlank()
		if p.cur().kind == tEOF {
			return value{}, p.fail(p.cur(), "第 %d 行的 [ 未闭合", open.line)
		}
		if p.cur().kind == tRBracket {
			p.advance()
			return value{kind: "array", arr: items, line: open.line}, nil
		}
		item, err := p.parseValue()
		if err != nil {
			return value{}, err
		}
		items = append(items, item)
		p.skipBlank()
		switch p.cur().kind {
		case tComma:
			p.advance()
		case tRBracket:
		case tEOF:
			return value{}, p.fail(p.cur(), "第 %d 行的 [ 未闭合", open.line)
		default:
			return value{}, p.fail(p.cur(), "数组元素之后期望 , 或 ]，实际为 %s", describeTok(p.cur()))
		}
	}
}

func (p *parser) parseInline(open token) (value, error) {
	tbl := newTable()
	tbl.line = open.line
	for {
		p.skipBlank()
		switch p.cur().kind {
		case tRBrace:
			p.advance()
			return value{kind: "inline", tbl: tbl, line: open.line}, nil
		case tEOF:
			return value{}, p.fail(p.cur(), "第 %d 行的 { 未闭合", open.line)
		}
		keyTok, err := p.expect(tIdent, "内联表键名")
		if err != nil {
			return value{}, err
		}
		if _, err := p.expect(tEqual, "="); err != nil {
			return value{}, err
		}
		v, err := p.parseValue()
		if err != nil {
			return value{}, err
		}
		if tbl.vals[keyTok.text].kind != "" {
			return value{}, p.fail(keyTok, "重复键 %q", keyTok.text)
		}
		tbl.keys = append(tbl.keys, keyTok.text)
		tbl.vals[keyTok.text] = v
		p.skipBlank()
		switch p.cur().kind {
		case tComma:
			p.advance()
		case tRBrace:
		case tEOF:
			return value{}, p.fail(p.cur(), "第 %d 行的 { 未闭合", open.line)
		default:
			return value{}, p.fail(p.cur(), "内联表之后期望 , 或 }，实际为 %s", describeTok(p.cur()))
		}
	}
}

// ---- 语义：通用树 → Config ----

func (t *table) errf(key, format string, args ...any) error {
	return fmt.Errorf("第 %d 行: %s", t.vals[key].line, fmt.Sprintf(format, args...))
}

func (t *table) nonNegInt(key string) (int, error) {
	v := t.vals[key]
	if !v.is("int") {
		return 0, t.errf(key, "%s 期望非负整数，实际为 %s", key, v.describe())
	}
	if v.num < 0 {
		return 0, t.errf(key, "%s 不能为负数: %d", key, v.num)
	}
	if v.num > int64(^uint(0)>>1) {
		return 0, t.errf(key, "%s 超出整数范围: %d", key, v.num)
	}
	return int(v.num), nil
}

func (t *table) boolField(key string) (bool, error) {
	v := t.vals[key]
	if !v.is("bool") {
		return false, t.errf(key, "%s 期望布尔值（true/false），实际为 %s", key, v.describe())
	}
	return v.b, nil
}

func (c *Config) mapProject(t *table) error {
	for _, k := range t.keys {
		switch k {
		case "conventions":
			items, err := stringArray(t, k, "project.conventions")
			if err != nil {
				return err
			}
			seen := map[string]bool{}
			for _, item := range items {
				if seen[item] {
					return t.errf(k, "project.conventions 重复声明规范 %q", item)
				}
				seen[item] = true
			}
			if len(items) > 0 {
				c.Project.Conventions = items
			}
		default:
			return t.errf(k, "未知配置键 project.%s（支持 conventions）", k)
		}
	}
	return nil
}

func (c *Config) mapAgents(t *table) error {
	for _, k := range t.keys {
		var err error
		switch k {
		case "check_size":
			c.Agents.CheckSize, err = t.boolField(k)
		case "root_max_lines":
			c.Agents.RootMaxLines, err = t.nonNegInt(k)
		case "root_max_bytes":
			c.Agents.RootMaxBytes, err = t.nonNegInt(k)
		case "sub_max_lines":
			c.Agents.SubMaxLines, err = t.nonNegInt(k)
		case "sub_max_bytes":
			c.Agents.SubMaxBytes, err = t.nonNegInt(k)
		case "skip_dirs":
			c.Agents.SkipDirs, err = stringArray(t, k, "agents.skip_dirs")
		default:
			return t.errf(k, "未知配置键 agents.%s", k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) mapGuards(t *table) error {
	for _, k := range t.keys {
		var err error
		switch k {
		case "require_dev_temp_ignore":
			c.Guards.RequireDevTempIgnore, err = t.boolField(k)
		case "block_ai_push":
			c.Guards.BlockAIPush, err = t.boolField(k)
		case "block_tmp_paths":
			c.Guards.BlockTmpPaths, err = t.boolField(k)
		case "rules":
			c.Guards.Rules, err = t.ruleNames(k)
		case "rules_exclude":
			c.Guards.RulesExclude, err = t.excludeGlobs(k)
		default:
			return t.errf(k, "未知配置键 guards.%s", k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func stringArray(t *table, key, full string) ([]string, error) {
	v := t.vals[key]
	if !v.is("array") {
		return nil, t.errf(key, "%s 期望字符串数组，实际为 %s", full, v.describe())
	}
	out := make([]string, 0, len(v.arr))
	for i, it := range v.arr {
		if !it.is("string") || strings.TrimSpace(it.str) == "" {
			return nil, fmt.Errorf("第 %d 行: %s 第 %d 项须为非空字符串", it.line, full, i+1)
		}
		out = append(out, it.str)
	}
	return out, nil
}

// ruleNames 解析 guards.rules：必须是内置规则名组成的字符串数组（空数组表示不启用），重复项按配置错误报错。
func (t *table) ruleNames(key string) ([]string, error) {
	const full = "guards.rules"
	names, err := stringArray(t, key, full)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, nil // 空数组与省略等价：不启用任何规则
	}
	seen := map[string]bool{}
	for _, name := range names {
		if !rules.Valid(name) {
			return nil, t.errf(key, "%s 含未知规则名 %q（合法规则名: %s；详见 exdevai rules list）", full, name, strings.Join(rules.Names(), ", "))
		}
		if seen[name] {
			return nil, t.errf(key, "%s 重复勾选规则 %q", full, name)
		}
		seen[name] = true
	}
	return names, nil
}

// excludeGlobs 解析 glob 字符串数组（空数组等价于省略）。
func (t *table) excludeGlobs(key string) ([]string, error) {
	return t.globArray(key, "guards.rules_exclude")
}

func (t *table) globArray(key, full string) ([]string, error) {
	pats, err := stringArray(t, key, full)
	if err != nil {
		return nil, err
	}
	if len(pats) == 0 {
		return nil, nil
	}
	items := t.vals[key].arr
	for i, pat := range pats {
		if _, err := glob.Compile(pat); err != nil {
			return nil, fmt.Errorf("第 %d 行: %s 第 %d 项含非法 glob %q: %v", items[i].line, full, i+1, pat, err)
		}
	}
	return pats, nil
}

func (c *Config) mapRuleConfig(name string, t *table) error {
	if !rules.Valid(name) {
		return fmt.Errorf("第 %d 行: [rules.%s] 含未知规则名 %q（合法规则名: %s；详见 exdevai rules list）",
			t.line, name, name, strings.Join(rules.Names(), ", "))
	}
	if !rules.SupportsPathScope(name) && !rules.SupportsProbeURL(name) {
		return fmt.Errorf("第 %d 行: 规则 %q 不支持 [rules.%s] 自定义配置", t.line, name, name)
	}
	var rc rules.RuleConfig
	for _, k := range t.keys {
		var err error
		switch k {
		case "include":
			if !rules.SupportsPathScope(name) {
				return t.errf(k, "[rules.%s] 不支持 include（非文件扫描类规则）", name)
			}
			rc.Include, err = t.globArray(k, fmt.Sprintf("[rules.%s].include", name))
		case "exclude":
			if !rules.SupportsPathScope(name) {
				return t.errf(k, "[rules.%s] 不支持 exclude（非文件扫描类规则）", name)
			}
			rc.Exclude, err = t.globArray(k, fmt.Sprintf("[rules.%s].exclude", name))
		case "url":
			if !rules.SupportsProbeURL(name) {
				return t.errf(k, "[rules.%s] 不支持 url（仅 ts-pkg-verdaccio-probe 支持）", name)
			}
			v := t.vals[k]
			if !v.is("string") {
				return t.errf(k, "[rules.%s].url 期望字符串，实际为 %s", name, v.describe())
			}
			u := strings.TrimSpace(v.str)
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				return t.errf(k, "[rules.%s].url 必须以 http:// 或 https:// 开头，实际为 %q", name, v.str)
			}
			rc.URL = u
		default:
			return t.errf(k, "未知配置键 [rules.%s].%s（支持 include、exclude、url）", name, k)
		}
		if err != nil {
			return err
		}
	}
	if c.Guards.RuleConfigs == nil {
		c.Guards.RuleConfigs = map[string]rules.RuleConfig{}
	}
	c.Guards.RuleConfigs[name] = rc
	return nil
}

func (c *Config) mapTarget(name string, t *table) error {
	target := VerifyTarget{Name: name}
	for _, k := range t.keys {
		v := t.vals[k]
		switch k {
		case "steps":
			if !v.is("array") {
				return t.errf(k, "[verify.%s].steps 期望内联表数组，实际为 %s", name, v.describe())
			}
			for i, it := range v.arr {
				if !it.is("inline") {
					return fmt.Errorf("第 %d 行: [verify.%s].steps 第 %d 项须为内联表（如 { cmd = \"...\", dir = \"\" }）", it.line, name, i+1)
				}
				st, err := buildStep(name, i+1, it.tbl)
				if err != nil {
					return err
				}
				target.Steps = append(target.Steps, st)
			}
		case "lock":
			if !v.is("string") {
				return t.errf(k, "[verify.%s].lock 期望字符串，实际为 %s", name, v.describe())
			}
			if !lockNameRe.MatchString(v.str) {
				return t.errf(k, "[verify.%s].lock 含非法锁名 %q（须以小写字母或数字开头，仅含小写字母、数字、. _ -，最长 64 字符）", name, v.str)
			}
			target.Lock = v.str
		case "lock_timeout":
			var err error
			target.LockTimeout, err = parseDuration(t, k, fmt.Sprintf("[verify.%s].lock_timeout", name))
			if err != nil {
				return err
			}
		case "low_priority":
			var err error
			target.LowPriority, err = t.boolField(k)
			if err != nil {
				return err
			}
		case "timeout":
			var err error
			target.Timeout, err = parseDuration(t, k, fmt.Sprintf("[verify.%s].timeout", name))
			if err != nil {
				return err
			}
		case "prepend_path":
			var err error
			target.PrependPath, err = stringArray(t, k, fmt.Sprintf("[verify.%s].prepend_path", name))
			if err != nil {
				return err
			}
		case "env":
			envMap, envOrder, err := parseEnvMap(t, k, fmt.Sprintf("[verify.%s].env", name))
			if err != nil {
				return err
			}
			target.Env = envMap
			target.EnvOrder = envOrder
		default:
			return t.errf(k, "未知配置键 [verify.%s].%s（支持 steps、lock、lock_timeout、low_priority、timeout、prepend_path、env）", name, k)
		}
	}
	if target.LockTimeout > 0 && target.Lock == "" {
		return t.errf("lock_timeout", "[verify.%s].lock_timeout 仅在同时配置 lock 时有效", name)
	}
	c.Targets = append(c.Targets, target)
	return nil
}

func parseEnvMap(t *table, key, full string) (map[string]string, []string, error) {
	v := t.vals[key]
	if !v.is("inline") {
		return nil, nil, t.errf(key, "%s 期望内联表（如 { KEY = \"VAL\" }），实际为 %s", full, v.describe())
	}
	if len(v.tbl.keys) == 0 {
		return nil, nil, nil
	}
	envMap := make(map[string]string, len(v.tbl.keys))
	envOrder := make([]string, 0, len(v.tbl.keys))
	for _, ek := range v.tbl.keys {
		ev := v.tbl.vals[ek]
		if !ev.is("string") {
			return nil, nil, v.tbl.errf(ek, "%s.%s 期望字符串，实际为 %s", full, ek, ev.describe())
		}
		envMap[ek] = ev.str
		envOrder = append(envOrder, ek)
	}
	return envMap, envOrder, nil
}

func parseDuration(t *table, key, full string) (time.Duration, error) {
	v := t.vals[key]
	if !v.is("string") {
		return 0, t.errf(key, "%s 期望正时长字符串（如 \"30s\"、\"10m\"），实际为 %s", full, v.describe())
	}
	d, err := time.ParseDuration(strings.TrimSpace(v.str))
	if err != nil || d <= 0 {
		return 0, t.errf(key, "%s 期望正时长字符串（如 \"30s\"、\"10m\"），实际为 %q", full, v.str)
	}
	return d, nil
}

func buildStep(target string, idx int, t *table) (Step, error) {
	var st Step
	for _, k := range t.keys {
		v := t.vals[k]
		switch k {
		case "cmd", "dir":
			if !v.is("string") {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 %s 期望字符串，实际为 %s", target, idx, k, v.describe())
			}
			if k == "cmd" {
				if strings.Contains(v.str, BaseCommitPlaceholder) {
					return st, t.errf(k, "[verify.%s].steps 第 %d 项的 cmd 禁止包含 %s（无活跃工单或 --full 时无基线提交，增量占位符请写在 changed_cmd 中）", target, idx, BaseCommitPlaceholder)
				}
				st.Cmd = v.str
			} else {
				st.Dir = v.str
			}
		case "changed_cmd":
			if !v.is("string") {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 changed_cmd 期望字符串，实际为 %s", target, idx, v.describe())
			}
			if strings.TrimSpace(v.str) == "" {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 changed_cmd 须为非空字符串（不启用请省略该键）", target, idx)
			}
			st.ChangedCmd = v.str
		case "full_cmd":
			if !v.is("string") {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 full_cmd 期望字符串，实际为 %s", target, idx, v.describe())
			}
			if strings.TrimSpace(v.str) == "" {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 full_cmd 须为非空字符串（不启用请省略该键）", target, idx)
			}
			if strings.Contains(v.str, BaseCommitPlaceholder) {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 full_cmd 禁止包含 %s（全量模式无基线提交，增量占位符请写在 changed_cmd 中）", target, idx, BaseCommitPlaceholder)
			}
			st.FullCmd = v.str
		case "inputs":
			pats, err := t.globArray(k, fmt.Sprintf("[verify.%s].steps 第 %d 项的 inputs", target, idx))
			if err != nil {
				return st, err
			}
			if len(pats) == 0 {
				return st, t.errf(k, "[verify.%s].steps 第 %d 项的 inputs 数组不能为空（不启用缓存请省略 inputs）", target, idx)
			}
			st.Inputs = pats
		case "os":
			oses, err := parseStepOS(target, idx, t, k)
			if err != nil {
				return st, err
			}
			st.OS = oses
		case "timeout":
			d, err := parseDuration(t, k, fmt.Sprintf("[verify.%s].steps 第 %d 项的 timeout", target, idx))
			if err != nil {
				return st, err
			}
			st.Timeout = d
		default:
			return st, t.errf(k, "[verify.%s].steps 第 %d 项含未知键 %q（仅支持 cmd、changed_cmd、full_cmd、inputs、dir、os 与 timeout）", target, idx, k)
		}
	}
	if strings.TrimSpace(st.Cmd) == "" {
		return st, fmt.Errorf("第 %d 行: [verify.%s].steps 第 %d 项缺少非空的 cmd", t.line, target, idx)
	}
	return st, nil
}

// parseStepOS 解析并校验步骤的 os 键：支持单字符串或非空字符串数组，合法值严格小写（darwin / macos / linux / windows）。
func parseStepOS(target string, idx int, t *table, key string) ([]string, error) {
	v := t.vals[key]
	type item struct {
		raw  string
		line int
	}
	var raw []item
	switch v.kind {
	case "string":
		raw = []item{{raw: v.str, line: v.line}}
	case "array":
		if len(v.arr) == 0 {
			return nil, t.errf(key, "[verify.%s].steps 第 %d 项的 os 数组不能为空（全平台执行请省略 os）", target, idx)
		}
		raw = make([]item, 0, len(v.arr))
		for i, it := range v.arr {
			if !it.is("string") {
				return nil, fmt.Errorf("第 %d 行: [verify.%s].steps 第 %d 项的 os 第 %d 项须为字符串，实际为 %s", it.line, target, idx, i+1, it.describe())
			}
			raw = append(raw, item{raw: it.str, line: it.line})
		}
	default:
		return nil, t.errf(key, "[verify.%s].steps 第 %d 项的 os 期望字符串或字符串数组，实际为 %s", target, idx, v.describe())
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, it := range raw {
		norm, ok := NormalizeOS(it.raw)
		if !ok {
			return nil, fmt.Errorf("第 %d 行: [verify.%s].steps 第 %d 项的 os 含未知操作系统 %q（仅支持 darwin、macos、linux、windows，严格小写）", it.line, target, idx, it.raw)
		}
		if seen[norm] {
			return nil, fmt.Errorf("第 %d 行: [verify.%s].steps 第 %d 项的 os 重复指定操作系统 %q（规范化后为 %s）", it.line, target, idx, it.raw, norm)
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out, nil
}

func (d *document) build() (*Config, error) {
	if k := d.root.keys; len(k) > 0 {
		return nil, fmt.Errorf("第 %d 行: 顶层键 %q 不受支持（请放入 [project]、[agents]、[guards]、[rules.<name>] 或 [verify.<target>] 节）", d.root.vals[k[0]].line, k[0])
	}
	cfg := Default()
	for _, name := range d.order {
		head, sub, _ := strings.Cut(name, ".")
		tbl := d.sections[name]
		var err error
		switch head {
		case "project":
			if sub != "" {
				return nil, fmt.Errorf("第 %d 行: 不支持的节头 [%s]（[project] 不含子节）", tbl.line, name)
			}
			err = cfg.mapProject(tbl)
		case "agents":
			if sub != "" {
				return nil, fmt.Errorf("第 %d 行: 不支持的节头 [%s]（[agents] 不含子节）", tbl.line, name)
			}
			err = cfg.mapAgents(tbl)
		case "guards":
			if sub != "" {
				return nil, fmt.Errorf("第 %d 行: 不支持的节头 [%s]（[guards] 不含子节）", tbl.line, name)
			}
			err = cfg.mapGuards(tbl)
		case "rules":
			if sub == "" {
				return nil, fmt.Errorf("第 %d 行: rules 需要两段节头 [rules.<rule-name>]", tbl.line)
			}
			err = cfg.mapRuleConfig(sub, tbl)
		case "verify":
			if sub == "" {
				return nil, fmt.Errorf("第 %d 行: verify 需要两段节头 [verify.<target>]", tbl.line)
			}
			err = cfg.mapTarget(sub, tbl)
		default:
			return nil, fmt.Errorf("第 %d 行: 未知配置节 [%s]（支持 [project]、[agents]、[guards]、[rules.<name>]、[verify.<target>]）", tbl.line, name)
		}
		if err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

type localVerifyOverride struct {
	lock           string
	hasLock        bool
	lockTimeout    time.Duration
	hasLockTimeout bool
	lowPriority    bool
	hasLowPriority bool
	timeout        time.Duration
	hasTimeout     bool
	prependPath    []string
	env            map[string]string
	envOrder       []string
}

func parseLocalVerifyTable(section string, allowLock bool, t *table) (localVerifyOverride, error) {
	var ov localVerifyOverride
	for _, k := range t.keys {
		v := t.vals[k]
		var err error
		switch k {
		case "prepend_path":
			ov.prependPath, err = stringArray(t, k, fmt.Sprintf("[%s].prepend_path", section))
		case "env":
			ov.env, ov.envOrder, err = parseEnvMap(t, k, fmt.Sprintf("[%s].env", section))
		case "low_priority":
			ov.lowPriority, err = t.boolField(k)
			ov.hasLowPriority = true
		case "timeout":
			ov.timeout, err = parseDuration(t, k, fmt.Sprintf("[%s].timeout", section))
			ov.hasTimeout = true
		case "lock":
			if !allowLock {
				return ov, t.errf(k, "[%s] 不支持 lock（请放入具体 [verify.<target>] 节）", section)
			}
			if !v.is("string") {
				return ov, t.errf(k, "[%s].lock 期望字符串，实际为 %s", section, v.describe())
			}
			if !lockNameRe.MatchString(v.str) {
				return ov, t.errf(k, "[%s].lock 含非法锁名 %q（须以小写字母或数字开头，仅含小写字母、数字、. _ -，最长 64 字符）", section, v.str)
			}
			ov.lock = v.str
			ov.hasLock = true
		case "lock_timeout":
			if !allowLock {
				return ov, t.errf(k, "[%s] 不支持 lock_timeout（请放入具体 [verify.<target>] 节）", section)
			}
			ov.lockTimeout, err = parseDuration(t, k, fmt.Sprintf("[%s].lock_timeout", section))
			ov.hasLockTimeout = true
		default:
			if allowLock {
				return ov, t.errf(k, "未知本机覆盖键 [%s].%s（支持 prepend_path、env、lock、lock_timeout、low_priority、timeout）", section, k)
			}
			return ov, t.errf(k, "未知本机覆盖键 [%s].%s（支持 prepend_path、env、low_priority、timeout）", section, k)
		}
		if err != nil {
			return ov, err
		}
	}
	return ov, nil
}

// ApplyLocalOverride 解析 dev_temp/exdevai.local.toml 并叠加到 cfg 的门禁目标上。
// 本机覆盖仅允许 [verify]（全局默认）与 [verify.<target>]（单目标覆盖），严禁覆盖治理规则节。
func ApplyLocalOverride(cfg *Config, data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("不是合法的 UTF-8 文本")
	}
	src := string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	toks, err := lex(src)
	if err != nil {
		return err
	}
	doc, err := parseTokens(toks)
	if err != nil {
		return err
	}
	if k := doc.root.keys; len(k) > 0 {
		return fmt.Errorf("第 %d 行: 顶层键 %q 不受支持（请放入 [verify] 或 [verify.<target>] 节）", doc.root.vals[k[0]].line, k[0])
	}
	var globalOv *localVerifyOverride
	targetOvs := map[string]localVerifyOverride{}
	for _, name := range doc.order {
		head, sub, _ := strings.Cut(name, ".")
		tbl := doc.sections[name]
		if head != "verify" {
			return fmt.Errorf("第 %d 行: %s 仅允许覆盖 [verify] 与 [verify.<target>]，禁止覆盖 [%s]", tbl.line, LocalFileName, name)
		}
		if sub == "" {
			ov, err := parseLocalVerifyTable("verify", false, tbl)
			if err != nil {
				return err
			}
			globalOv = &ov
			continue
		}
		ov, err := parseLocalVerifyTable(name, true, tbl)
		if err != nil {
			return err
		}
		targetOvs[sub] = ov
	}
	for i := range cfg.Targets {
		dst := &cfg.Targets[i]
		if globalOv != nil {
			applyTargetOverride(dst, *globalOv)
		}
		if ov, ok := targetOvs[dst.Name]; ok {
			applyTargetOverride(dst, ov)
		}
		if dst.LockTimeout > 0 && dst.Lock == "" {
			return fmt.Errorf("[verify.%s].lock_timeout 仅在同时配置 lock 时有效", dst.Name)
		}
	}
	return nil
}

func applyTargetOverride(dst *VerifyTarget, ov localVerifyOverride) {
	dst.LocalOverride = true
	if ov.hasLock {
		dst.Lock = ov.lock
	}
	if ov.hasLockTimeout {
		dst.LockTimeout = ov.lockTimeout
	}
	if ov.hasLowPriority {
		dst.LowPriority = ov.lowPriority
	}
	if ov.hasTimeout {
		dst.Timeout = ov.timeout
	}
	if len(ov.prependPath) > 0 {
		seen := make(map[string]bool, len(ov.prependPath)+len(dst.PrependPath))
		merged := make([]string, 0, len(ov.prependPath)+len(dst.PrependPath))
		for _, p := range ov.prependPath {
			if !seen[p] {
				seen[p] = true
				merged = append(merged, p)
			}
		}
		for _, p := range dst.PrependPath {
			if !seen[p] {
				seen[p] = true
				merged = append(merged, p)
			}
		}
		dst.PrependPath = merged
	}
	if len(ov.envOrder) > 0 {
		if dst.Env == nil {
			dst.Env = make(map[string]string, len(ov.envOrder))
		}
		for _, k := range ov.envOrder {
			if _, exists := dst.Env[k]; !exists {
				dst.EnvOrder = append(dst.EnvOrder, k)
			}
			dst.Env[k] = ov.env[k]
		}
	}
}
