package knowledgebase

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guohub8080/exdevai/internal/frontmatter"
)

var fixedTime = time.Date(2026, 12, 10, 18, 30, 0, 0, time.Local)

// newStore 在 t.TempDir() 中建一个知识库根目录，返回绑定了固定时间源的选项、输出缓冲区与根目录。
// 本包的每个用例都显式指定 Dir，绝不解析到宿主 HOME。
func newStore(t *testing.T) (Options, *bytes.Buffer, string) {
	t.Helper()
	dir := t.TempDir()
	var out bytes.Buffer
	return Options{Dir: dir, Out: &out, Now: func() time.Time { return fixedTime }}, &out, dir
}

func mustFail(t *testing.T, name string, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: 期望报错，实际成功", name)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: 错误信息应含 %q，实际: %v", name, want, err)
		}
	}
}

func TestDefaultDir(t *testing.T) {
	if EnvDir != "EXDEVAI_KNOWLEDGEBASE_DIR" {
		t.Errorf("环境变量名必须用全称: %q", EnvDir)
	}
	home := func() (string, error) { return "/users/someone", nil }
	// 环境变量优先（去首尾空白）
	if got, err := DefaultDir(func(string) string { return "  /data/cards  " }, home); err != nil || got != "/data/cards" {
		t.Errorf("环境变量优先: (%q, %v)", got, err)
	}
	// 环境变量为空 → <home>/.exdevai/knowledgebase
	if got, err := DefaultDir(func(string) string { return "   " }, home); err != nil || got != filepath.Join("/users/someone", ".exdevai", "knowledgebase") {
		t.Errorf("默认目录: (%q, %v)", got, err)
	}
	// 取不到主目录 → 明确报错并提示两条出路，而不是落到当前目录
	_, err := DefaultDir(func(string) string { return "" }, func() (string, error) { return "", errors.New("no home") })
	mustFail(t, "无主目录", err, EnvDir, "--dir")
	_, err = DefaultDir(func(string) string { return "" }, func() (string, error) { return "  ", nil })
	mustFail(t, "主目录为空白", err, EnvDir)
}

// 走真实的 os.Getenv / os.UserHomeDir 解析路径：把 HOME 指到 t.TempDir()，验证任何分支都不会落到宿主 ~/.exdevai。
func TestStoreResolutionUsesFakeHome(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	o := Options{Out: io.Discard}

	envDir := filepath.Join(t.TempDir(), "from-env")
	t.Setenv(EnvDir, envDir)
	if got, err := o.store(); err != nil || got != envDir {
		t.Errorf("环境变量优先: (%q, %v)", got, err)
	}
	// 相对路径的环境变量基于当前目录解析（如 EXDEVAI_KNOWLEDGEBASE_DIR=dev_temp/knowledgebase_smoke）
	t.Setenv(EnvDir, "dev_temp/knowledgebase_relative")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := o.store(); err != nil || got != filepath.Join(wd, "dev_temp", "knowledgebase_relative") {
		t.Errorf("相对路径环境变量: (%q, %v)", got, err)
	}
	// 环境变量为空 → <HOME>/.exdevai/knowledgebase，且只解析不创建目录
	t.Setenv(EnvDir, "")
	want := filepath.Join(fakeHome, ".exdevai", "knowledgebase")
	if got, err := o.store(); err != nil || got != want {
		t.Errorf("默认目录: (%q, %v), 期望 %q", got, err, want)
	}
	if _, err := os.Stat(filepath.Join(fakeHome, ".exdevai")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("解析目录不应产生任何落盘: %v", err)
	}
	// Options.Dir 与环境变量为空白时等价
	t.Setenv(EnvDir, "   ")
	if got, err := (Options{Dir: "  ", Out: io.Discard}).store(); err != nil || got != want {
		t.Errorf("空白 Dir: (%q, %v)", got, err)
	}
	// 没有 HOME 也没有环境变量 → 报错
	t.Setenv(EnvDir, "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if _, err := o.store(); err == nil {
		t.Error("既无环境变量又无主目录时应报错")
	}
}

func TestIndexEmpty(t *testing.T) {
	o, out, _ := newStore(t)
	dir := filepath.Join(o.Dir, "store") // 知识库目录尚不存在
	o.Dir = dir
	if err := Index(o, false); err != nil || out.String() != "[INFO] 知识库为空\n" {
		t.Errorf("空库: (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := InboxList(o); err != nil || out.String() != "[INFO] 收件箱为空\n" {
		t.Errorf("空收件箱: (%v, %q)", err, out.String())
	}
	// 只读操作不创建任何目录
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("index 不应创建目录: %v", err)
	}
}

func TestAddDefaultsToInboxAndWritesSpecFormat(t *testing.T) {
	o, out, dir := newStore(t)
	body := "现象：Node 的文件监听在不区分大小写的文件系统上漏事件。\n根因：路径大小写与真实文件名不一致。\n避坑：统一用 realpath 规范化后再 watch。\n"
	err := Add(o, AddOptions{
		ID:    "macos-node-watcher-case",
		Title: "macOS 本地 Node 文件监听踩大小写不敏感坑",
		Tags:  "local, macos,node",
		Body:  "  " + body + "\n\n",
	})
	if err != nil {
		t.Fatalf("Add 报错: %v", err)
	}
	path := filepath.Join(dir, "inbox", "macos-node-watcher-case.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("默认应写入收件箱: %v", err)
	}
	want := "---\n" +
		"id: macos-node-watcher-case\n" +
		"title: macOS 本地 Node 文件监听踩大小写不敏感坑\n" +
		"tags: [local, macos, node]\n" +
		"created: 2026-12-10\n" +
		"---\n\n" + body
	if string(data) != want {
		t.Errorf("经验卡格式不符:\n%s\n期望:\n%s", data, want)
	}
	if !strings.HasPrefix(out.String(), "[OK] 已写入待审提案: "+path+"（") || !strings.Contains(out.String(), "inbox approve macos-node-watcher-case") {
		t.Errorf("输出不符: %q", out.String())
	}
	// 正式区不受影响；提案只出现在收件箱视图
	out.Reset()
	if err := Index(o, false); err != nil || out.String() != "[INFO] 知识库为空\n" {
		t.Errorf("默认 add 不应直写正式区: (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := InboxList(o); err != nil {
		t.Fatal(err)
	}
	if want := "| macos-node-watcher-case | macOS 本地 Node 文件监听踩大小写不敏感坑 | local, macos, node |"; !strings.Contains(out.String(), want) {
		t.Errorf("收件箱列表应含提案:\n%s", out.String())
	}
	// 权限位仅在类 Unix 平台有意义（Windows 上可写文件恒报 0666）
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("经验卡权限应为 0644: (%v, %v)", info, err)
		}
	}
}

func TestAddDirect(t *testing.T) {
	o, out, dir := newStore(t)
	if err := Add(o, AddOptions{Title: "Rust unwrap 在 FFI 边界 panic", Tags: "rust, panic", Body: "现象 / 根因 / 避坑", Direct: true}); err != nil {
		t.Fatalf("Add 报错: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rust-unwrap-ffi-panic.md")); err != nil {
		t.Errorf("--direct 应直接写入正式区: %v\n输出: %s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, InboxDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("--direct 不应创建收件箱目录: %v", err)
	}
	if !strings.HasPrefix(out.String(), "[OK] 已写入正式经验卡: ") {
		t.Errorf("输出不符: %q", out.String())
	}
}

func TestAddGeneratesKebabCaseID(t *testing.T) {
	cases := []struct{ title, want string }{
		{"Fix Windows GBK crash in open()", "fix-windows-gbk-crash-in-open"},
		{"macOS 本地 Node 文件监听踩大小写不敏感坑", "macos-node"},
		{"修复缓存失效", "entry-20261210-183000"}, // 提取不出可用词：退回时间戳 id
		{"A", "entry-20261210-183000"},
		{"C++ crash  --  now!", "c-crash-now"},
		{"  readME_FILE  name ", "readme-file-name"},
		{"2024 总结", "2024"},
		{"long-title-" + strings.Repeat("and-on-", 13), "long-title-" + strings.Repeat("and-on-", 3) + "and-on"}, // 超长 slug 截到 40 字符内的整词边界
	}
	for _, c := range cases {
		o, _, dir := newStore(t)
		if err := Add(o, AddOptions{Title: c.title, Body: "现象 / 根因 / 避坑"}); err != nil {
			t.Fatalf("%q: Add 报错: %v", c.title, err)
		}
		if _, err := os.Stat(filepath.Join(dir, InboxDir, c.want+".md")); err != nil {
			t.Errorf("标题 %q 应生成 id %q: %v", c.title, c.want, err)
		}
		if !ValidID(c.want) {
			t.Errorf("自动生成的 id %q 不满足 ValidID", c.want)
		}
	}
}

func TestAddAutoIDCollision(t *testing.T) {
	o, _, dir := newStore(t)
	for i := 0; i < 2; i++ {
		if err := Add(o, AddOptions{Title: "same title", Body: "x"}); err != nil {
			t.Fatalf("第 %d 次 Add 报错: %v", i+1, err)
		}
	}
	for _, id := range []string{"same-title", "same-title-20261210-183000"} {
		if _, err := os.Stat(filepath.Join(dir, InboxDir, id+".md")); err != nil {
			t.Errorf("自动 id 重名时应追加时间戳后缀，缺少 %s: %v", id, err)
		}
	}
	// 时间戳 id 之间也会撞：同一秒内第三次添加才报错
	mustFail(t, "同秒第三次", Add(o, AddOptions{Title: "same title", Body: "x"}), "已存在", "--id")
	// 正式区已有同 id 时，收件箱的自动 id 同样避开
	direct, _, _ := newStore(t)
	if err := Add(direct, AddOptions{Title: "same title", Body: "x", Direct: true}); err != nil {
		t.Fatal(err)
	}
	if err := Add(direct, AddOptions{Title: "same title", Body: "y"}); err != nil {
		t.Fatalf("Add 报错: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirOf(direct), InboxDir, "same-title-20261210-183000.md")); err != nil {
		t.Errorf("应避开正式区的同 id 卡: %v", err)
	}
}

func dirOf(o Options) string { return o.Dir }

func TestAddRejectsInvalidAndDuplicateIDs(t *testing.T) {
	o, _, dir := newStore(t)
	for _, id := range []string{
		"../evil", "..", "../../evil", "a/b", `a\b`, "Foo", "-lead", "_lead", "a.b", ".hidden", "a b",
		"has:colon", "中文", "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
	} {
		err := Add(o, AddOptions{ID: id, Title: "标题", Body: "正文"})
		mustFail(t, "id "+id, err, "非法 id", "小写字母、数字")
	}
	for _, id := range []string{"ok-id", "ok_id", "a", "0abc", "a-b_c-1"} {
		if !ValidID(id) {
			t.Errorf("id %q 应合法", id)
		}
	}
	// 路径穿越被拒绝后，知识库之外不能出现任何文件
	if err := filepath.WalkDir(t.TempDir(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(path, dir) {
			t.Errorf("出现了知识库之外的文件: %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 空白 id 等同未传：自动生成
	if err := Add(o, AddOptions{ID: "  ", Title: "Blank ID", Body: "x"}); err != nil {
		t.Fatalf("空白 id 应自动生成: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, InboxDir, "blank-id.md")); err != nil {
		t.Errorf("空白 id 应自动生成: %v", err)
	}
	// 显式 id 重名：收件箱、正式区任一存在都拒绝，且不覆盖原卡
	mustFail(t, "收件箱重名", Add(o, AddOptions{ID: "blank-id", Title: "另一张", Body: "y"}), "待审提案已存在: blank-id")
	if err := Add(o, AddOptions{ID: "formal", Title: "正式", Body: "原正文", Direct: true}); err != nil {
		t.Fatal(err)
	}
	mustFail(t, "正式区重名", Add(o, AddOptions{ID: "formal", Title: "又一", Body: "z", Direct: true}), "正式经验卡已存在: formal")
	mustFail(t, "提案撞正式区", Add(o, AddOptions{ID: "formal", Title: "提案", Body: "z"}), "正式经验卡已存在: formal")
	if data, _ := os.ReadFile(filepath.Join(dir, "formal.md")); !strings.Contains(string(data), "原正文") {
		t.Errorf("重名写入不应覆盖原卡:\n%s", data)
	}
}

func TestAddValidation(t *testing.T) {
	o, _, _ := newStore(t)
	mustFail(t, "缺标题", Add(o, AddOptions{Body: "x"}), "--title")
	mustFail(t, "空白标题", Add(o, AddOptions{Title: "   ", Body: "x"}), "--title")
	mustFail(t, "多行标题", Add(o, AddOptions{Title: "第一行\n第二行", Body: "x"}), "单行")
	mustFail(t, "超长标题", Add(o, AddOptions{Title: strings.Repeat("长", MaxTitleRunes+1), Body: "x"}), "200")
	mustFail(t, "缺正文", Add(o, AddOptions{Title: "t"}), "--body 或 --body-file")
	mustFail(t, "空白正文", Add(o, AddOptions{Title: "t", Body: " \n\t "}), "--body 或 --body-file")
	mustFail(t, "正文二选一", Add(o, AddOptions{Title: "t", Body: "x", BodyFile: "x"}), "只能提供一个")
	mustFail(t, "body-file 不存在", Add(o, AddOptions{Title: "t", BodyFile: filepath.Join(t.TempDir(), "nope.md")}), "--body-file")
	file := filepath.Join(t.TempDir(), "card.md")
	if err := os.WriteFile(file, []byte("现象\xff根因"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustFail(t, "body-file 非 UTF-8", Add(o, AddOptions{Title: "t", BodyFile: file}), "UTF-8")
	mustFail(t, "tags 含控制字符", Add(o, AddOptions{Title: "t", Body: "x", Tags: "a\nb"}), "--tags", "控制字符")
	// 空项被忽略；中文标签、全角逗号与竖线都是合法的自由文本
	got, err := ParseTags(" go , ,并发,含,全角逗号 ， a|b ")
	if err != nil || !reflect.DeepEqual(got, []string{"go", "并发", "含", "全角逗号 ， a|b"}) {
		t.Errorf("ParseTags = (%q, %v)", got, err)
	}
	if got, err := ParseTags("   "); err != nil || len(got) != 0 {
		t.Errorf("空白 tags = (%q, %v)", got, err)
	}
}

func TestAddBodyFileNormalizesLineEndings(t *testing.T) {
	o, _, dir := newStore(t)
	file := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(file, []byte("第一行\r\n\r\n第二行  \r\n\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Add(o, AddOptions{Title: "body file", BodyFile: file, Tags: ""}); err != nil {
		t.Fatalf("Add 报错: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, InboxDir, "body-file.md"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\nid: body-file\ntitle: body file\ntags: []\ncreated: 2026-12-10\n---\n\n第一行\n\n第二行\n"; string(data) != want {
		t.Errorf("正文应统一 LF 并裁掉首尾空白:\n%q\n期望:\n%q", data, want)
	}
}

// 标题与标签含 YAML 敏感字符时必须被安全引用，且能被 frontmatter 解析器原样回读。
func TestAddQuotingRoundTrip(t *testing.T) {
	titles := []string{
		"123", "true", "0x10", "Fix: open() crash", "#hash title", "a #b", "- dash", "ends with colon:",
		`引号 " 与反斜杠 \ 混排`, "[bracket] {brace}", "@at", "*star", "|pipe|", "正常标题",
	}
	tags := []string{"go", "c++", "win api", "含\"引号\"", `反斜杠\标签`, "#sharp", "a,b", "12", "null", "", "中文标签"}
	for i, title := range titles {
		o, _, dir := newStore(t)
		if err := Add(o, AddOptions{ID: "t", Title: title, Tags: strings.Join(tags, ","), Body: "正文"}); err != nil {
			t.Fatalf("标题 %q: Add 报错: %v", title, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, InboxDir, "t.md"))
		if err != nil {
			t.Fatal(err)
		}
		c := parseCard("t", string(data))
		// 空项被忽略；含英文逗号的项按分隔符拆开（a,b → a 与 b）
		wantTags := []string{"go", "c++", "win api", "含\"引号\"", `反斜杠\标签`, "#sharp", "a", "b", "12", "null", "中文标签"}
		if c.Title != title {
			t.Errorf("标题 %d 回读不符: %q ≠ %q\n文件:\n%s", i, c.Title, title, data)
		}
		if i > 0 && !reflect.DeepEqual(c.Tags, wantTags) {
			t.Errorf("标题 %d 的 tags 回读不符: %q\n文件:\n%s", i, c.Tags, data)
		}
		// 第 3、4 行必须仍是 tags / created：标题里的换行符类字符不能撑破 frontmatter
		lines := strings.Split(string(data), "\n")
		if !strings.HasPrefix(lines[3], "tags: [") || !strings.HasPrefix(lines[4], "created: 2026-12-10") {
			t.Errorf("标题 %q 破坏了 frontmatter 结构:\n%s", title, data)
		}
	}
	// 含制表符等控制字符的标题被拒绝（控制字符进不了 YAML 单行标量）
	for _, title := range []string{"a\tb", "x\x00y", "a\x7fb"} {
		mustFail(t, "标题含控制字符", Add(Options{Dir: t.TempDir(), Out: io.Discard, Now: func() time.Time { return fixedTime }}, AddOptions{Title: title, Body: "x"}), "单行")
	}
}

func seedCards(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{
		"macos-node-watcher-case.md": "---\nid: macos-node-watcher-case\ntitle: macOS 本地 Node 文件监听踩大小写不敏感坑\ntags: [local, macos, node]\ncreated: 2026-12-10\n---\n\n现象：文件监听在大小写不敏感的卷上漏事件。\n根因：传入路径与真实文件名大小写不一致。\n避坑：先 realpath 再 watch。\n",
		"python-utf8-open.md":        "---\nid: python-utf8-open\ntitle: Python open() 在 Windows 上 GBK 解码崩溃\ntags: [python, windows, encoding]\ncreated: 2026-12-01\n---\n\n现象：Windows 默认 GBK，读 UTF-8 文件报 UnicodeDecodeError。\n避坑：open(..., encoding=\"utf-8\")。\n",
		"rust-unwrap.md":             "---\nid: rust-unwrap\ntitle: Rust unwrap 在 FFI 边界 panic\ntags: [rust, panic]\ncreated: 2026-11-20\n---\n\n现象：跨 FFI 边界 panic 导致进程中止。\n避坑：返回 Result 并处理错误。\n",
		// 手写卡：块列表 tags、CRLF 行尾
		"go-vet-clock.md": "---\r\nid: go-vet-clock\r\ntitle: go vet 报 time.Tick 误用\r\ntags:\r\n  - go\r\n  - vet\r\ncreated: 2026-10-01\r\n---\r\n\r\n现象：vet 报 stray tick。\r\n避坑：defer ticker.Stop()。\r\n",
		// 没有 frontmatter 的旧笔记：按纯正文处理，标题取首个非空行
		"legacy-note.md": "# 旧笔记：手写坑\n\n正文提到 windows 与 gbk。\n",
		// 缺 title 的卡：标题退回正文首行
		"no-title.md": "---\nid: no-title\ncreated: 2026-09-09\n---\n\n首行即标题：tick 与 clock\n",
		// 应被跳过的噪音
		".hidden.md":            "---\nid: hidden\n---\n",
		"notes.txt":             "不是经验卡\n",
		"invalid-utf8.md":       "title: \xff\xfe\n",
		"inbox/pending.md":      "---\nid: pending\ntitle: 待审提案\n---\n",
		"subdir/nested-card.md": "---\nid: nested\ntitle: 子目录里的卡\n---\n",
	}
	for rel, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func rows(out string) []string {
	var r []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		r = append(r, line)
	}
	return r
}

func TestIndexListsSortedCompactTable(t *testing.T) {
	o, out, dir := newStore(t)
	seedCards(t, dir)
	if err := Index(o, false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"| id | title | tags |",
		"|---|---|---|",
		"| go-vet-clock | go vet 报 time.Tick 误用 | go, vet |",
		"| legacy-note | 旧笔记：手写坑 |  |",
		"| macos-node-watcher-case | macOS 本地 Node 文件监听踩大小写不敏感坑 | local, macos, node |",
		"| no-title | 首行即标题：tick 与 clock |  |",
		"| python-utf8-open | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows, encoding |",
		"| rust-unwrap | Rust unwrap 在 FFI 边界 panic | rust, panic |",
	}
	if got := rows(out.String()); !reflect.DeepEqual(got, want) {
		t.Errorf("index 输出不符:\n%s\n期望:\n%s", out.String(), strings.Join(want, "\n"))
	}
}

func TestSearchScoringAndOrdering(t *testing.T) {
	o, out, dir := newStore(t)
	seedCards(t, dir)
	cases := []struct {
		name     string
		keywords []string
		want     []string
		infoOnly bool
	}{
		{"元数据命中排在正文命中之前", []string{"windows"}, []string{
			"| python-utf8-open | 2 | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows, encoding |",
			"| legacy-note | 1 | 旧笔记：手写坑 |  |"}, false},
		{"大小写不敏感", []string{"WINDOWS"}, []string{
			"| python-utf8-open | 2 | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows, encoding |",
			"| legacy-note | 1 | 旧笔记：手写坑 |  |"}, false},
		{"多关键词累加：id 与 tags 命中同样算元数据", []string{"gbk", "python"}, []string{
			"| python-utf8-open | 4 | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows, encoding |",
			"| legacy-note | 1 | 旧笔记：手写坑 |  |"}, false},
		{"同一关键词同时命中元数据与正文只计一次", []string{"unwrap"}, []string{
			"| rust-unwrap | 2 | Rust unwrap 在 FFI 边界 panic | rust, panic |"}, false},
		{"回退标题同样算元数据；同分按 id 升序", []string{"tick"}, []string{
			"| go-vet-clock | 2 | go vet 报 time.Tick 误用 | go, vet |",
			"| no-title | 2 | 首行即标题：tick 与 clock |  |"}, false},
		{"标签命中", []string{"encoding"}, []string{
			"| python-utf8-open | 2 | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows, encoding |"}, false},
		{"无命中不是错误", []string{"不存在关键词"}, []string{"[INFO] 没有匹配的经验卡"}, true},
	}
	for _, c := range cases {
		out.Reset()
		if err := Search(o, c.keywords); err != nil {
			t.Fatalf("%s: Search 报错: %v", c.name, err)
		}
		got := rows(out.String())
		if !c.infoOnly {
			if len(got) < 2 || got[0] != "| id | score | title | tags |" || got[1] != "|---|---|---|---|" {
				t.Errorf("%s: 表头不符:\n%s", c.name, out.String())
			}
			got = got[2:]
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: 输出不符:\n%s\n期望:\n%s", c.name, out.String(), strings.Join(c.want, "\n"))
		}
	}
	// 关键词去空白、去空项；全部为空才是用法错误
	out.Reset()
	if err := Search(o, []string{" ", "node", ""}); err != nil || strings.Count(out.String(), "\n") != 3 {
		t.Errorf("空白关键词应被忽略: (%v, %q)", err, out.String())
	}
	mustFail(t, "无关键词", Search(o, nil), "至少一个")
	mustFail(t, "关键词全为空白", Search(o, []string{"  ", " "}), "至少一个")
	// search 只检索正式卡：收件箱提案不参与
	out.Reset()
	if err := Search(o, []string{"pending"}); err != nil || out.String() != "[INFO] 没有匹配的经验卡\n" {
		t.Errorf("收件箱提案不应被检索到: (%v, %q)", err, out.String())
	}
}

func TestShow(t *testing.T) {
	o, out, dir := newStore(t)
	seedCards(t, dir)
	if err := Show(o, false, []string{"legacy-note"}); err != nil || out.String() != "# 旧笔记：手写坑\n\n正文提到 windows 与 gbk。\n" {
		t.Errorf("show 单卡: (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := Show(o, false, []string{"no-title", "rust-unwrap"}); err != nil {
		t.Fatal(err)
	}
	raw1, _ := os.ReadFile(filepath.Join(dir, "no-title.md"))
	raw2, _ := os.ReadFile(filepath.Join(dir, "rust-unwrap.md"))
	// 多卡之间空一行；CRLF 卡原样输出（不做行尾转换）
	if want := strings.TrimRight(string(raw1), "\n") + "\n\n" + strings.ReplaceAll(string(raw2), "\r\n", "\n"); out.String() != want {
		t.Errorf("show 多卡不符:\n%q\n期望:\n%q", out.String(), want)
	}
	out.Reset()
	if err := Show(o, true, []string{"pending"}); err != nil || out.String() != "---\nid: pending\ntitle: 待审提案\n---\n" {
		t.Errorf("show --inbox: (%v, %q)", err, out.String())
	}
	// 任一 id 不存在即报错，且不输出部分结果
	out.Reset()
	mustFail(t, "部分缺失", Show(o, false, []string{"rust-unwrap", "nope", "gone"}), "经验卡不存在", "nope, gone")
	if out.Len() != 0 {
		t.Errorf("有 id 缺失时不应输出部分结果: %q", out.String())
	}
	out.Reset()
	mustFail(t, "收件箱卡不在正式区", Show(o, false, []string{"pending"}), "正式区", "--inbox")
	out.Reset()
	mustFail(t, "正式区卡不在收件箱", Show(o, true, []string{"rust-unwrap"}), "收件箱")
	if out.Len() != 0 {
		t.Errorf("不应输出部分结果: %q", out.String())
	}
	// 路径穿越与非法 id 一律拒绝
	for _, id := range []string{"../legacy-note", "../../etc/passwd", "..", ".hidden", "subdir/nested-card", "", "a\\b"} {
		out.Reset()
		mustFail(t, "id "+id, Show(o, false, []string{id}), "非法经验卡 id")
		if out.Len() != 0 {
			t.Errorf("非法 id %q 不应有输出: %q", id, out.String())
		}
	}
	mustFail(t, "无 id", Show(o, false, nil), "至少一个")
}

func TestIndexEscapesTableBreakingCharacters(t *testing.T) {
	o, out, dir := newStore(t)
	if err := os.WriteFile(filepath.Join(dir, "pipe.md"), []byte("---\nid: pipe\ntitle: a|b|c\ncreated: 2026-12-10\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Index(o, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "| pipe | a\\|b\\|c |  |") {
		t.Errorf("竖线应被转义以保持表格结构:\n%s", out.String())
	}
	if got := cell("a|b\r\nc"); got != `a\|b c` {
		t.Errorf("cell = %q", got)
	}
}

func TestInboxApproveAndReject(t *testing.T) {
	o, out, dir := newStore(t)
	if err := Add(o, AddOptions{ID: "proposal-1", Title: "待审提案", Body: "现象 / 根因 / 避坑"}); err != nil {
		t.Fatal(err)
	}
	if err := Add(o, AddOptions{ID: "formal-1", Title: "正式卡", Body: "已入库", Direct: true}); err != nil {
		t.Fatal(err)
	}
	proposal := filepath.Join(dir, InboxDir, "proposal-1.md")
	before, err := os.ReadFile(proposal)
	if err != nil {
		t.Fatal(err)
	}

	// 正式区已有同 id 时不能入库
	mustFail(t, "撞正式区", Approve(o, "formal-1"), "待审提案不存在")
	mustFail(t, "approve 不存在", Approve(o, "ghost"), "待审提案不存在: ghost")
	mustFail(t, "reject 不存在", Reject(o, "ghost"), "待审提案不存在: ghost")
	for _, id := range []string{"../formal-1", "..", ".hidden", "a/b", ""} {
		mustFail(t, "approve 非法 id "+id, Approve(o, id), "非法经验卡 id")
		mustFail(t, "reject 非法 id "+id, Reject(o, id), "非法经验卡 id")
	}

	out.Reset()
	if err := Approve(o, " proposal-1 "); err != nil {
		t.Fatalf("approve 报错: %v", err)
	}
	if want := "[OK] 已入库: " + filepath.Join(dir, "proposal-1.md") + "\n"; out.String() != want {
		t.Errorf("approve 输出不符: %q", out.String())
	}
	if _, err := os.Lstat(proposal); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("入库后收件箱不应再留有提案: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "proposal-1.md"))
	if err != nil || !bytes.Equal(after, before) {
		t.Errorf("入库应原样移动全文: (%v)", err)
	}
	out.Reset()
	if err := InboxList(o); err != nil || out.String() != "[INFO] 收件箱为空\n" {
		t.Errorf("入库后收件箱应为空: (%v, %q)", err, out.String())
	}

	// 再次投递同 id 的提案：正式区已有同 id 卡 → 入库被拒；reject 删除
	if err := Add(o, AddOptions{Title: "其他标题", ID: "zz-proposal", Body: "再投一次"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Reject(o, "zz-proposal"); err != nil {
		t.Fatalf("reject 报错: %v", err)
	}
	if want := "[OK] 已删除提案: " + filepath.Join(dir, InboxDir, "zz-proposal.md") + "\n"; out.String() != want {
		t.Errorf("reject 输出不符: %q", out.String())
	}
	if _, err := os.Lstat(filepath.Join(dir, InboxDir, "zz-proposal.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reject 后提案应被删除: %v", err)
	}
	mustFail(t, "重复 reject", Reject(o, "zz-proposal"), "待审提案不存在")
}

func TestApproveRejectsWhenFormalCardExists(t *testing.T) {
	o, _, dir := newStore(t)
	if err := Add(o, AddOptions{Title: "提案", ID: "dup", Body: "提案正文"}); err != nil {
		t.Fatal(err)
	}
	// 模拟外部同步：正式区出现了同 id 的卡
	if err := os.WriteFile(filepath.Join(dir, "dup.md"), []byte("---\nid: dup\ntitle: 已有\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustFail(t, "正式区已有同 id", Approve(o, "dup"), "正式经验卡已存在: dup")
	proposal, err := os.ReadFile(filepath.Join(dir, InboxDir, "dup.md"))
	if err != nil || !strings.Contains(string(proposal), "提案正文") {
		t.Errorf("入库被拒时提案必须原样保留: (%v, %q)", err, proposal)
	}
}

func TestGeneratedCardParsesWithFrontmatter(t *testing.T) {
	o, _, dir := newStore(t)
	if err := Add(o, AddOptions{Title: "  Go 1.23: min/max 内建函数", Tags: "go,1.23", Body: "现象 / 根因 / 避坑", Direct: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "go-1-23-min-max.md"))
	if err != nil {
		t.Fatalf("自动 id 不符: %v", err)
	}
	m, err := frontmatter.Parse(data)
	if err != nil {
		t.Fatalf("生成的经验卡应能被解析: %v\n%s", err, data)
	}
	if id, _ := m.Get("id"); id != "go-1-23-min-max" {
		t.Errorf("id = %q", id)
	}
	if title, _ := m.Get("title"); title != "Go 1.23: min/max 内建函数" {
		t.Errorf("title 回读不符: %q\n%s", title, data)
	}
}

// isUsageErr 报告 err 是否是入参缺失或格式非法导致的 UsageError。
func isUsageErr(err error) bool {
	var usageErr *UsageError
	return errors.As(err, &usageErr)
}

// 只有入参缺失或格式非法才是 UsageError（CLI 会为其附上用法提示）；重名、不存在等状态错误不是。
func TestUsageErrorsAreTyped(t *testing.T) {
	o, _, _ := newStore(t)
	if err := Add(o, AddOptions{ID: "taken", Title: "t", Body: "x"}); err != nil { // 收件箱里有 taken
		t.Fatal(err)
	}
	if err := Add(o, AddOptions{ID: "formal", Title: "t", Body: "x", Direct: true}); err != nil {
		t.Fatal(err)
	}
	invalidUTF8 := filepath.Join(t.TempDir(), "invalid-utf8.md")
	if err := os.WriteFile(invalidUTF8, []byte("a\xffb"), 0o644); err != nil {
		t.Fatal(err)
	}
	usageCases := map[string]error{
		"缺标题":            Add(o, AddOptions{Body: "x"}),
		"标题超长":           Add(o, AddOptions{Title: strings.Repeat("长", MaxTitleRunes+1), Body: "x"}),
		"缺正文":            Add(o, AddOptions{Title: "t"}),
		"正文二选一":          Add(o, AddOptions{Title: "t", Body: "x", BodyFile: "x"}),
		"非法 id":          Add(o, AddOptions{Title: "t", Body: "x", ID: "../evil"}),
		"tags 非法":        Add(o, AddOptions{Title: "t", Body: "x", Tags: "a\nb"}),
		"body 文件缺失":      Add(o, AddOptions{Title: "t", BodyFile: filepath.Join(t.TempDir(), "nope")}),
		"body 文件非 UTF-8": Add(o, AddOptions{Title: "t", BodyFile: invalidUTF8}),
		"search 无关键词":    Search(o, nil),
		"search 关键词全空白":  Search(o, []string{" "}),
		"show 无 id":      Show(o, false, nil),
		"show 非法 id":     Show(o, false, []string{"../x"}),
		"approve 非法 id":  Approve(o, ".."),
		"reject 非法 id":   Reject(o, "a/b"),
	}
	for name, err := range usageCases {
		if err == nil || !isUsageErr(err) {
			t.Errorf("%s: 应为 UsageError，实际 (%T, %v)", name, err, err)
		}
	}
	stateCases := map[string]error{
		"收件箱重名":      Add(o, AddOptions{ID: "taken", Title: "t", Body: "x"}),
		"正式区重名":      Add(o, AddOptions{ID: "formal", Title: "t", Body: "x"}),
		"经验卡不存在":     Show(o, false, []string{"ghost"}),
		"提案不存在":      Approve(o, "ghost"),
		"reject 不存在": Reject(o, "ghost"),
	}
	for name, err := range stateCases {
		if err == nil || isUsageErr(err) {
			t.Errorf("%s: 状态错误不应是 UsageError，实际 (%T, %v)", name, err, err)
		}
	}
}

func TestBuiltinKnowledgebaseCardsValid(t *testing.T) {
	fsys := BuiltinFS()
	cards, err := listCardsFS(fsys)
	if err != nil {
		t.Fatalf("listCardsFS(BuiltinFS()) = %v", err)
	}
	if len(cards) < 18 {
		t.Fatalf("内置共享卡数量 = %d, 期望至少 18", len(cards))
	}
	seen := make(map[string]bool, len(cards))
	for _, c := range cards {
		seen[c.ID] = true
		if !ValidID(c.ID) {
			t.Errorf("内置卡 id 非法: %q", c.ID)
		}
		raw, err := fs.ReadFile(fsys, c.ID+".md")
		if err != nil {
			t.Fatalf("读取内置卡 %s.md 失败: %v", c.ID, err)
		}
		if bytes.Contains(raw, []byte("\r")) {
			t.Errorf("内置卡 %s.md 必须使用 LF 行尾", c.ID)
		}
		m, err := frontmatter.Parse(raw)
		if err != nil {
			t.Errorf("内置卡 %s.md frontmatter 解析失败: %v", c.ID, err)
			continue
		}
		if gotID, _ := m.Get("id"); gotID != c.ID {
			t.Errorf("内置卡 %s.md frontmatter id = %q, 期望 %q", c.ID, gotID, c.ID)
		}
		if strings.TrimSpace(c.Title) == "" || c.Title == "（无标题）" {
			t.Errorf("内置卡 %s.md 缺少 title", c.ID)
		}
		if len(c.Tags) == 0 {
			t.Errorf("内置卡 %s.md 缺少 tags", c.ID)
		}
		if created, _ := m.Get("created"); strings.TrimSpace(created) == "" {
			t.Errorf("内置卡 %s.md 缺少 created", c.ID)
		}
		if strings.TrimSpace(c.Body) == "" {
			t.Errorf("内置卡 %s.md 正文为空", c.ID)
		}
	}
	for _, id := range []string{"rust-multi-agent-build-tuning", "ts-local-verdaccio-registry", "ffmpeg-9-0-noautorotate-display-matrix"} {
		if !seen[id] {
			t.Errorf("内置共享库应包含 %q", id)
		}
	}
	// 确认脱敏：ts-local-verdaccio-registry 不含个人 GitHub 用户名
	if raw, err := fs.ReadFile(fsys, "ts-local-verdaccio-registry.md"); err != nil || bytes.Contains(raw, []byte("guohub8080")) {
		t.Errorf("ts-local-verdaccio-registry.md 应脱敏个人用户名: err=%v", err)
	}
}

func TestBuiltinMergeLocalOverrideAndInboxIsolation(t *testing.T) {
	o, out, dir := newStore(t)
	o.Dir = filepath.Join(dir, "empty-local") // 尚不存在
	o.BuiltinFS = fstest.MapFS{
		"alpha-shared.md": &fstest.MapFile{
			Data: []byte("---\nid: alpha-shared\ntitle: 内置 Alpha 经验\ntags: [rust, cargo]\ncreated: 2026-12-11\n---\r\n\r\n内置正文 sccache\r\n"),
		},
		"zeta-shared.md": &fstest.MapFile{
			Data: []byte("---\nid: zeta-shared\ntitle: 内置 Zeta 经验\ntags: [go]\ncreated: 2026-12-11\n---\n\n内置 Zeta 正文\n"),
		},
	}

	// 1) 空本机目录下，正式区直接可见内置卡且不落盘
	if err := Index(o, false); err != nil {
		t.Fatalf("Index 失败: %v", err)
	}
	wantIndex := "| id | title | tags |\n|---|---|---|\n| alpha-shared | 内置 Alpha 经验 | rust, cargo |\n| zeta-shared | 内置 Zeta 经验 | go |\n"
	if out.String() != wantIndex {
		t.Errorf("Index = %q, 期望 %q", out.String(), wantIndex)
	}
	if _, err := os.Stat(o.Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("只读 Index 不应创建本机目录: %v", err)
	}

	// 2) 收件箱严格隔离：不混入内置卡，show --inbox 也查不到内置卡
	out.Reset()
	if err := InboxList(o); err != nil || out.String() != "[INFO] 收件箱为空\n" {
		t.Errorf("InboxList 不应混入内置卡: (%v, %q)", err, out.String())
	}
	if err := Show(o, true, []string{"alpha-shared"}); err == nil || !strings.Contains(err.Error(), "收件箱") {
		t.Errorf("Show --inbox 不应回退到内置卡: %v", err)
	}

	// 3) Search 与 Show 命中内置卡（CRLF 规范化为 LF）
	out.Reset()
	if err := Search(o, []string{"sccache"}); err != nil || !strings.Contains(out.String(), "| alpha-shared | 1 | 内置 Alpha 经验 | rust, cargo |") {
		t.Errorf("Search 应命中内置卡: (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := Show(o, false, []string{"alpha-shared"}); err != nil || strings.Contains(out.String(), "\r") || !strings.Contains(out.String(), "内置正文 sccache\n") {
		t.Errorf("Show 应返回规范化 LF 的内置卡: (%v, %q)", err, out.String())
	}

	// 4) add 自动生成的 id 避开内置卡重名（追加时间戳，避免意外遮蔽内置卡）
	out.Reset()
	if err := Add(o, AddOptions{Title: "alpha shared", Body: "新卡正文"}); err != nil {
		t.Fatalf("自动 id Add 失败: %v", err)
	}
	wantAuto := "alpha-shared-" + fixedTime.Format("20060102-150405")
	if !strings.Contains(out.String(), wantAuto+".md") {
		t.Errorf("自动生成 id 应避开内置卡并追加时间戳 %q，实际: %q", wantAuto, out.String())
	}

	// 5) 显式 --id 允许本机覆盖内置卡（经 inbox approve 入库后在 Index / Search / Show 全面生效）
	out.Reset()
	if err := Add(o, AddOptions{ID: "alpha-shared", Title: "本机覆盖 Alpha", Tags: "rust, override", Body: "本机覆盖正文"}); err != nil {
		t.Fatalf("显式 --id 覆盖内置卡应允许写入收件箱: %v", err)
	}
	out.Reset()
	if err := Approve(o, "alpha-shared"); err != nil {
		t.Fatalf("Approve 覆盖内置卡失败: %v", err)
	}
	out.Reset()
	if err := Index(o, false); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "| alpha-shared |") != 1 || !strings.Contains(out.String(), "| alpha-shared | 本机覆盖 Alpha | rust, override |") {
		t.Errorf("本机卡应覆盖而非重复内置卡:\n%s", out.String())
	}
	out.Reset()
	if err := Show(o, false, []string{"alpha-shared"}); err != nil || !strings.Contains(out.String(), "本机覆盖正文") || strings.Contains(out.String(), "内置正文") {
		t.Errorf("Show 应优先输出本机覆盖卡: (%v, %q)", err, out.String())
	}
	out.Reset()
	if err := Search(o, []string{"sccache"}); err != nil || out.String() != "[INFO] 没有匹配的经验卡\n" {
		t.Errorf("Search 应按本机覆盖后的正文匹配: (%v, %q)", err, out.String())
	}
}
