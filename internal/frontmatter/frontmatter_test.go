package frontmatter

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sample = `---
id: core-001-mvp
status: IN_PROGRESS # 行内注释
owner: 'go-worker'
base_commit: "4b8ebbf"
platforms_required:
  - macos
  - windows # 行内注释
writable_paths:
  - cmd/**
  - internal/**
tags: [a, 'b', "c"]
empty:
notes: "# 不是注释"
extra_key: 保留我
---

## 1. ORDER

正文 \r\n 保留
- 列表项不是 frontmatter
---

## 2. RECEIPT

- **交付提交**：
`

func TestParse(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for key, want := range map[string]string{
		"id": "core-001-mvp", "status": "IN_PROGRESS", "owner": "go-worker",
		"base_commit": "4b8ebbf", "notes": "# 不是注释", "extra_key": "保留我",
	} {
		if got, ok := m.Get(key); !ok || got != want {
			t.Errorf("Get(%q) = (%q, %v), 期望 (%q, true)", key, got, ok, want)
		}
	}
	if _, ok := m.Get("writable_paths"); ok {
		t.Error("列表键不应作为标量返回")
	}
	for key, want := range map[string][]string{
		"platforms_required": {"macos", "windows"},
		"writable_paths":     {"cmd/**", "internal/**"},
		"tags":               {"a", "b", "c"},
		"empty":              {},
	} {
		got, ok := m.List(key)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("List(%q) = (%q, %v), 期望 (%q, true)", key, got, ok, want)
		}
	}
	if _, ok := m.List("id"); ok {
		t.Error("标量键不应作为列表返回")
	}
	wantBody := "\n## 1. ORDER\n\n正文 \\r\\n 保留\n- 列表项不是 frontmatter\n---\n\n## 2. RECEIPT\n\n- **交付提交**：\n"
	if got := m.Body(); got != wantBody {
		t.Errorf("Body = %q, 期望 %q", got, wantBody)
	}
	keys := make([]string, 0, len(m.Fields()))
	for _, f := range m.Fields() {
		keys = append(keys, f.Key)
	}
	wantKeys := []string{"id", "status", "owner", "base_commit", "platforms_required", "writable_paths", "tags", "empty", "notes", "extra_key"}
	if strings.Join(keys, ",") != strings.Join(wantKeys, ",") {
		t.Errorf("键顺序 = %v, 期望 %v", keys, wantKeys)
	}
	if got := m.ListOrScalar("id"); !reflect.DeepEqual(got, []string{"core-001-mvp"}) {
		t.Errorf("ListOrScalar(标量) = %q", got)
	}
	if got := m.ListOrScalar("empty"); len(got) != 0 {
		t.Errorf("ListOrScalar(空列表) = %q", got)
	}
	if got := m.ListOrScalar("missing"); got != nil {
		t.Errorf("ListOrScalar(缺失) = %q", got)
	}
}

func TestParseVariants(t *testing.T) {
	// BOM + CRLF + 列表项与键同缩进
	doc := "\xef\xbb\xbf---\r\nid: x\r\nwritable_paths:\r\n- a/**\r\n- b\r\n---\r\nbody\r\n"
	m, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("BOM + CRLF 文档应可解析: %v", err)
	}
	if got, _ := m.List("writable_paths"); !reflect.DeepEqual(got, []string{"a/**", "b"}) {
		t.Errorf("CRLF 列表 = %q", got)
	}
	if m.Body() != "body\r\n" {
		t.Errorf("CRLF 正文应逐字节保留: %q", m.Body())
	}
	// 仅带注释的键、空行、注释行、带缩进的键
	m, err = Parse([]byte("---\n# 注释\n\n  id: y  \nlist: # 暂无\n---\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got, _ := m.Get("id"); got != "y" {
		t.Errorf("id = %q", got)
	}
	if got, ok := m.List("list"); !ok || len(got) != 0 {
		t.Errorf("list = (%q, %v), 期望空列表", got, ok)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"缺少起始 ---": "id: x\n---\n",
		"未闭合":      "---\nid: x\n",
		"重复键":      "---\nid: a\nid: b\n---\n",
		"孤儿列表项":    "---\n- a\n---\n",
		"非法行":      "---\nid: x\n??? ===\n---\n",
		"非法 UTF-8": "---\nid: \"\xff\"\n---\n",
		"空文档":      "",
	}
	for name, doc := range cases {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: 期望报错", name)
		}
	}
}

func TestSetScalarPreservesEverythingElse(t *testing.T) {
	doc := []byte("\xef\xbb\xbf---\r\nid: t\r\nstatus: OPEN # 状态注释\r\nwritable_paths:\r\n  - a/**\r\n---\r\n## 1. ORDER\r\n\r\nstatus: 正文里的 status 不动\r\n")
	out, err := UpdateStatus(doc, StatusClosed)
	if err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	want := "\xef\xbb\xbf---\r\nid: t\r\nstatus: CLOSED\r\nwritable_paths:\r\n  - a/**\r\n---\r\n## 1. ORDER\r\n\r\nstatus: 正文里的 status 不动\r\n"
	if string(out) != want {
		t.Errorf("更新结果不符:\n got: %q\nwant: %q", out, want)
	}
	// 幂等：再次更新得到同样结构
	again, err := UpdateStatus(out, StatusReadyForReview)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(again, []byte("status: READY_FOR_REVIEW\r\n")) || bytes.Count(again, []byte("status:")) != 2 {
		t.Errorf("再次更新不符: %q", again)
	}
	// LF 文档保持 LF
	out, err = UpdateStatus([]byte("---\nid: t\nstatus: OPEN\n---\nbody\n"), StatusInProgress)
	if err != nil || string(out) != "---\nid: t\nstatus: IN_PROGRESS\n---\nbody\n" {
		t.Errorf("LF 文档更新不符: %q, %v", out, err)
	}
}

func TestSetScalarRejectsListOrMissing(t *testing.T) {
	m, err := Parse([]byte("---\nstatus:\n  - OPEN\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	if out, ok := m.SetScalar("status", "X"); ok || out != nil {
		t.Error("列表键不应被标量更新")
	}
	if _, err := UpdateStatus([]byte("---\nstatus:\n  - OPEN\n---\n"), StatusClosed); err == nil {
		t.Error("status 为列表时应报错")
	}
	if _, err := UpdateStatus([]byte("no frontmatter"), StatusClosed); err == nil {
		t.Error("无 frontmatter时应报错")
	}
}

func TestHasHeading(t *testing.T) {
	cases := map[string]bool{
		"## 1. ORDER\n":                       true,
		"## 1. ORDER（仅 Planner 可写）\n":         true,
		"##   1.   ORDER\n":                   true,
		"前言\n## 1. ORDER\n后文\n":               true,
		"## 1. ORDERS\n":                      false, // 负向先行：ORDER 后不能紧跟字母
		"## 1.ORDER\n":                        false, // \s+ 要求空白
		"### 1. ORDER\n":                      false,
		"x ## 1. ORDER\n":                     false, // 须行首
		"## 1. ORDERS\n## 1. ORDER\n":         true,  // 跳过伪标题后继续寻找
		"## 2.RECEIPT\n":                      false,
		"## 2. RECEIPT_EXTRA\n":               true, // 负向先行只排除字母，下划线不排除
		"## 1. ORDER\n\n## 2. RECEIPT\n- x\n": true,
		"## 1. ORDER\r\n## 2. RECEIPT\r\n":    true,
		"":                                    false,
	}
	for body, want := range cases {
		m, err := Parse([]byte("---\nid: x\n---\n" + body))
		if err != nil {
			t.Fatalf("Parse(%q): %v", body, err)
		}
		name := "ORDER"
		if strings.Contains(body, "RECEIPT") {
			name = "RECEIPT"
		}
		if got := m.HasHeading(name); got != want {
			t.Errorf("HasHeading(%q, %q) = %v, 期望 %v", name, body, got, want)
		}
	}
	m, _ := Parse([]byte("---\nid: x\n---\n"))
	if m.HasHeading("NOPE") {
		t.Error("未知标题名应返回 false")
	}
}

func TestStatus(t *testing.T) {
	for _, s := range []Status{StatusDraft, StatusOpen, StatusInProgress, StatusBlocked, StatusPartialVerified, StatusReadyForReview, StatusClosed} {
		if !s.Valid() {
			t.Errorf("%s 应合法", s)
		}
	}
	for _, s := range []Status{"", "open", "IN-PROGRESS", "DONE"} {
		if s.Valid() {
			t.Errorf("%q 不应合法", s)
		}
	}
	for _, s := range []Status{StatusOpen, StatusInProgress, StatusPartialVerified} {
		if !s.IsActive() {
			t.Errorf("%s 应为活跃状态", s)
		}
	}
	for _, s := range []Status{StatusDraft, StatusBlocked, StatusReadyForReview, StatusClosed} {
		if s.IsActive() {
			t.Errorf("%s 不应为活跃状态", s)
		}
	}
	if len(AllStatuses()) != 7 {
		t.Errorf("AllStatuses = %v", AllStatuses())
	}
}

func TestReadTicket(t *testing.T) {
	tk, err := ReadTicket([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if tk.ID != "core-001-mvp" || tk.Status != StatusInProgress || tk.Owner != "go-worker" || tk.BaseCommit != "4b8ebbf" {
		t.Errorf("工单标量解析不符: %+v", tk)
	}
	if !reflect.DeepEqual(tk.WritablePaths, []string{"cmd/**", "internal/**"}) {
		t.Errorf("WritablePaths = %q", tk.WritablePaths)
	}
	if got := tk.Missing(); len(got) != 0 {
		t.Errorf("Missing = %q, 期望为空", got)
	}
	if req := tk.RequiredPlatforms(); !reflect.DeepEqual(req, []string{"macos", "windows"}) {
		t.Errorf("RequiredPlatforms = %q", req)
	}
	if !tk.HasHeading("ORDER") || !tk.HasHeading("RECEIPT") {
		t.Error("样例应含 ORDER 与 RECEIPT 标题")
	}

	// platforms_required 缺省视为 any；标量写法视为单元素列表
	tk, err = ReadTicket([]byte("---\nid: a\nstatus: OPEN\nowner: w\nbase_commit: 1234\nwritable_paths: cmd/**\nplatforms_required: any\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tk.Missing()) != 0 || !reflect.DeepEqual(tk.Platforms, []string{"any"}) || tk.RequiredPlatforms() != nil {
		t.Errorf("缺省/标量写法解析不符: %+v", tk)
	}
	tk, _ = ReadTicket([]byte("---\nid: a\n---\n"))
	if got := strings.Join(tk.Missing(), ","); got != "status,owner,base_commit,writable_paths" {
		t.Errorf("Missing = %q", got)
	}
	tk, _ = ReadTicket([]byte("---\nid: a\nwritable_paths: []\nplatforms_required: []\n---\n"))
	if got := strings.Join(tk.Missing(), ","); got != "status,owner,base_commit,writable_paths" {
		t.Errorf("空列表应视为缺失: %q", got)
	}
	if len(tk.Platforms) != 0 || tk.RequiredPlatforms() != nil {
		t.Errorf("显式空 platforms 应为空且无需矩阵: %+v", tk)
	}
	// depends_on 支持列表与标量；UpdateScalar 原地改写 base_commit 保留其余字节
	depDoc := "\xef\xbb\xbf---\r\nid: t-2\r\nstatus: OPEN\r\nowner: w\r\nbase_commit: 1111111\r\ndepends_on:\r\n  - t-1\r\nwritable_paths:\r\n  - src/**\r\n---\r\n\r\n## 1. ORDER\r\n\r\n## 2. RECEIPT\r\n"
	tk, err = ReadTicket([]byte(depDoc))
	if err != nil || !reflect.DeepEqual(tk.DependsOn, []string{"t-1"}) {
		t.Fatalf("DependsOn 解析不符: (%+v, %v)", tk, err)
	}
	updated, err := UpdateScalar([]byte(depDoc), "base_commit", "2222222")
	if err != nil {
		t.Fatalf("UpdateScalar 失败: %v", err)
	}
	if want := strings.Replace(depDoc, "base_commit: 1111111", "base_commit: 2222222", 1); string(updated) != want {
		t.Errorf("UpdateScalar 未原样保留其余字节:\n got: %q\nwant: %q", updated, want)
	}
	if _, err := UpdateScalar([]byte(depDoc), "missing_key", "x"); err == nil {
		t.Error("缺少标量键时 UpdateScalar 应报错")
	}
}

func TestLoadTicket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.md")
	if err := os.WriteFile(path, []byte("---\nid: a\nstatus: OPEN\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tk, err := LoadTicket(path)
	if err != nil || tk.ID != "a" || tk.Path != path {
		t.Fatalf("LoadTicket = (%+v, %v)", tk, err)
	}
	if _, err := LoadTicket(filepath.Join(t.TempDir(), "missing.md")); err == nil {
		t.Error("文件缺失应报错")
	}
}

// 本仓库的工单模板必须能被解析且必填键齐全。
func TestRepoTemplateParses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "handoffs", "TEMPLATE.md"))
	if err != nil {
		t.Skipf("未找到仓库模板: %v", err)
	}
	tk, err := ReadTicket(data)
	if err != nil {
		t.Fatalf("解析 handoffs/TEMPLATE.md 失败: %v", err)
	}
	if got := tk.Missing(); len(got) != 0 {
		t.Errorf("模板缺必填键: %q", got)
	}
	if !tk.HasHeading("ORDER") || !tk.HasHeading("RECEIPT") {
		t.Error("模板应含 ORDER 与 RECEIPT 标题")
	}
	if !reflect.DeepEqual(tk.Platforms, []string{"any"}) {
		t.Errorf("模板 platforms = %q", tk.Platforms)
	}
}

// Scalar / FlowScalar 的写法必须能被 Parse 原样回读：安全取值裸写保持可读，其余加双引号。
func TestScalarRoundTrip(t *testing.T) {
	cases := []struct{ in, want string }{
		{"go-worker", "go-worker"},
		{"macOS 本地 Node 文件监听", "macOS 本地 Node 文件监听"},
		{"cmd/**", "cmd/**"},
		{"a#b", "a#b"},
		{"a:b", "a:b"},
		{"", `""`},
		{"123", `"123"`},   // 裸写会被 YAML 读成数字
		{"true", `"true"`}, // …或布尔
		{"-1.5e3", `"-1.5e3"`},
		{"null", `"null"`},
		{"- dash", `"- dash"`},
		{"#hash", `"#hash"`},
		{"a #b", `"a #b"`}, // 空白后的 # 会被当成行内注释
		{"ends:", `"ends:"`},
		{" lead", `" lead"`},
		{"trail ", `"trail "`},
		{"a\ttab", "\"a\ttab\""},     // 原始制表符在双引号标量内合法，原样保留
		{`back\slash`, `back\slash`}, // 反斜杠与位于中间的引号在裸标量里没有特殊含义
		{`引号 " 与反斜杠 \`, `引号 " 与反斜杠 \`},
	}
	for _, c := range cases {
		if got := Scalar(c.in); got != c.want {
			t.Errorf("Scalar(%q) = %q, 期望 %q", c.in, got, c.want)
		}
		m, err := Parse([]byte("---\nkey: " + Scalar(c.in) + "\n---\n正文\n"))
		got, _ := m.Get("key")
		if err != nil || got != c.in {
			t.Errorf("Scalar(%q) 回读 = (%q, %v)", c.in, got, err)
		}
	}

	flow := []struct{ in, want string }{
		{"go", "go"}, {"a-b_c.d/e@f", "a-b_c.d/e@f"}, {"cmd/**", "cmd/**"}, {"c++", "c++"},
		{"", `""`}, {"win api", `"win api"`}, {"中文", `"中文"`}, {"12", `"12"`}, {"1.23", `"1.23"`}, {"true", `"true"`}, {"-1", `"-1"`}, {"null", `"null"`}, // 形似数字 / 布尔的元素必须加引号
		{"#sharp", `"#sharp"`}, {`含"引号"`, `"含\"引号\""`}, {`反斜杠\`, `"反斜杠\\"`},
	}
	for _, c := range flow {
		if got := FlowScalar(c.in); got != c.want {
			t.Errorf("FlowScalar(%q) = %q, 期望 %q", c.in, got, c.want)
		}
		m, err := Parse([]byte("---\nkey: [" + FlowScalar(c.in) + "]\n---\n"))
		got, _ := m.List("key")
		if err != nil || len(got) != 1 || got[0] != c.in {
			t.Errorf("FlowScalar(%q) 回读 = (%q, %v)", c.in, got, err)
		}
	}
}
