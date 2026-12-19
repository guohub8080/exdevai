package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
	"github.com/guohub8080/exdevai/internal/templates"
)

// isolateHome 把 HOME / USERPROFILE 指到 t.TempDir() 并清空 EXDEVAI_KNOWLEDGEBASE_DIR：
// knowledgebase 与 skill 的默认目录全部落在临时目录内，测试绝不触碰宿主的 ~/.exdevai 或 ~/.agents。
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("EXDEVAI_KNOWLEDGEBASE_DIR", "")
	t.Setenv("EXDEVAI_SHARED_CACHE_DIR", "")
	return home
}

// chdirTemp 把当前目录切到 t.TempDir()（一个 Git 仓库之外的环境），测试结束自动切回。
func chdirTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	return dir
}

// expectUsage 断言一次调用是以 [ERROR] 提示的用法错误（exit 2），且 stdout 没有任何输出。
func expectUsage(t *testing.T, name string, code int, out, errOut string, wants ...string) {
	t.Helper()
	if code != 2 || !strings.HasPrefix(errOut, "[ERROR]") {
		t.Errorf("%s: 期望用法错误 exit 2，实际 (%d, %q, %q)", name, code, out, errOut)
	}
	if out != "" {
		t.Errorf("%s: 用法错误不应有 stdout 输出: %q", name, out)
	}
	for _, want := range wants {
		if !strings.Contains(errOut, want) {
			t.Errorf("%s: stderr 应含 %q，实际: %q", name, want, errOut)
		}
	}
}

func TestKnowledgebaseCLI(t *testing.T) {
	home := isolateHome(t)
	dir := filepath.Join(home, "cards")
	t.Setenv("EXDEVAI_KNOWLEDGEBASE_DIR", dir)
	run := func(args ...string) (int, string, string) { return execCLI("", args...) }

	// 空本机库传 --local-only 不是错误；默认（不传 --local-only）直接含内置共享卡
	if code, out, errOut := run("knowledgebase", "index", "--local-only"); code != 0 || out != "[INFO] 知识库为空\n" || errOut != "" {
		t.Errorf("空库 index --local-only = (%d, %q, %q)", code, out, errOut)
	}
	// 用法错误一律 exit 2，且不产生任何落盘
	for name, args := range map[string][]string{
		"缺子命令":                   {"knowledgebase"},
		"未知子命令":                  {"knowledgebase", "fly"},
		"index 位置参数":             {"knowledgebase", "index", "x"},
		"index 布尔选项带值":           {"knowledgebase", "index", "--inbox=yes"},
		"index local-only 带值":    {"knowledgebase", "index", "--local-only=yes"},
		"search 缺关键词":            {"knowledgebase", "search"},
		"search 关键词全空白":          {"knowledgebase", "search", " "},
		"search local-only 带值":   {"knowledgebase", "search", "rust", "--local-only=1"},
		"show 缺 id":              {"knowledgebase", "show"},
		"show local-only 带值":     {"knowledgebase", "show", "--local-only=1", "a"},
		"add 缺标题":                {"knowledgebase", "add", "--body", "x"},
		"add 缺正文":                {"knowledgebase", "add", "--title", "t"},
		"add 位置参数":               {"knowledgebase", "add", "t"},
		"未知选项":                   {"knowledgebase", "index", "--verbose"},
		"inbox 缺操作":              {"knowledgebase", "inbox"},
		"inbox 未知操作":             {"knowledgebase", "inbox", "fly"},
		"inbox approve 缺 id":     {"knowledgebase", "inbox", "approve"},
		"inbox reject 多余 id":     {"knowledgebase", "inbox", "reject", "a", "b"},
		"inbox list 位置参数":        {"knowledgebase", "inbox", "list", "x"},
	} {
		code, out, errOut := run(args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai knowledgebase")
	}
	// 非法 id 与路径穿越被拒绝，知识库之外不出现任何文件
	for name, args := range map[string][]string{
		"add 路径穿越":   {"knowledgebase", "add", "--title", "t", "--body", "x", "--id", "../../evil"},
		"add 大写 id":  {"knowledgebase", "add", "--title", "t", "--body", "x", "--id", "Bad-ID"},
		"show 路径穿越":  {"knowledgebase", "show", "../cards"},
		"approve 穿越": {"knowledgebase", "inbox", "approve", ".."},
	} {
		code, out, errOut := run(args...)
		expectUsage(t, name, code, out, errOut, "非法")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("用法错误不应创建知识库目录: %v", err)
	}

	// 完整流程：投递提案 → 审阅 → 入库 → 检索 / 阅读
	id := "python-open-windows-gbk"
	body := "现象：Windows 默认 GBK，读 UTF-8 文件报 UnicodeDecodeError。\n避坑：open(..., encoding=\"utf-8\")。\n"
	code, out, _ := run("knowledgebase", "add",
		"--title", "Python open() 在 Windows 上 GBK 解码崩溃", "--tags", "python,windows", "--body", body)
	proposal := filepath.Join(dir, "inbox", id+".md")
	if code != 0 || out != "[OK] 已写入待审提案: "+proposal+"（审阅: exdevai knowledgebase inbox list，通过 inbox approve "+id+"，否决 inbox reject "+id+"）\n" {
		t.Fatalf("add = (%d, %q)", code, out)
	}
	if data, err := os.ReadFile(proposal); err != nil {
		t.Fatal(err)
	} else if want := "---\nid: " + id + "\ntitle: Python open() 在 Windows 上 GBK 解码崩溃\ntags: [python, windows]\ncreated: " +
		time.Now().Format("2006-01-02") + "\n---\n\n" + body; string(data) != want {
		t.Errorf("经验卡内容不符:\n%s\n期望:\n%s", data, want)
	}
	if _, err := os.Stat(filepath.Join(dir, id+".md")); !os.IsNotExist(err) {
		t.Errorf("默认 add 不应直写正式区: %v", err)
	}

	// --direct 直接写入正式区；显式 id 重名一律 exit 2 且不覆盖
	code, out, _ = run("knowledgebase", "add", "--title", "t", "--id", "direct-card", "--body", "y", "--direct")
	if code != 0 || out != "[OK] 已写入正式经验卡: "+filepath.Join(dir, "direct-card.md")+"\n" {
		t.Errorf("add --direct = (%d, %q)", code, out)
	}
	// 重名属于状态错误而非用法错误：提示保持简短，不附整段用法
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"撞正式区": {[]string{"knowledgebase", "add", "--title", "t", "--id", "direct-card", "--body", "y"}, "[ERROR] 正式经验卡已存在: direct-card\n"},
		"撞收件箱": {[]string{"knowledgebase", "add", "--title", "t", "--id", id, "--body", "y"}, "[ERROR] 待审提案已存在: " + id + "（请先处理收件箱中的同名提案）\n"},
	} {
		code, out, errOut := run(c.args...)
		if code != 2 || out != "" || errOut != c.want {
			t.Errorf("%s = (%d, %q, %q)", name, code, out, errOut)
		}
	}

	// 目录：index --local-only 只看本机正式区；inbox list 等价于 index --inbox
	code, out, _ = run("knowledgebase", "index", "--local-only")
	if code != 0 || out != "| id | title | tags |\n|---|---|---|\n| direct-card | t |  |\n" {
		t.Errorf("index --local-only = (%d, %q)", code, out)
	}
	proposalRow := "| " + id + " | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows |\n"
	inboxList := "| id | title | tags |\n|---|---|---|\n" + proposalRow
	if code, out, _ = run("knowledgebase", "inbox", "list"); code != 0 || out != inboxList {
		t.Errorf("inbox list = (%d, %q)", code, out)
	}
	if code, out, _ = run("knowledgebase", "index", "--inbox"); code != 0 || out != inboxList {
		t.Errorf("index --inbox = (%d, %q)", code, out)
	}

	// show：提案要用 --inbox 才能读到
	code, out, _ = run("knowledgebase", "show", "--inbox", id)
	if code != 0 || !strings.HasPrefix(out, "---\nid: "+id+"\n") || !strings.HasSuffix(out, body) {
		t.Errorf("show --inbox = (%d, %q)", code, out)
	}
	if code, _, errOut := run("knowledgebase", "show", id); code != 2 || !strings.Contains(errOut, "经验卡不存在") || strings.Contains(errOut, "用法:") {
		t.Errorf("提案不在正式区 = (%d, %q)", code, errOut)
	}

	// approve 原子入库；之后正式区可检索、可阅读，收件箱清空
	formal := filepath.Join(dir, id+".md")
	if code, out, _ = run("knowledgebase", "inbox", "approve", id); code != 0 || out != "[OK] 已入库: "+formal+"\n" {
		t.Errorf("approve = (%d, %q)", code, out)
	}
	if _, err := os.Stat(proposal); !os.IsNotExist(err) {
		t.Errorf("入库后收件箱不应留有提案: %v", err)
	}
	if code, out, _ = run("knowledgebase", "inbox", "list"); code != 0 || out != "[INFO] 收件箱为空\n" {
		t.Errorf("入库后 inbox list = (%d, %q)", code, out)
	}
	if code, out, _ = run("knowledgebase", "index", "--local-only"); code != 0 || out != "| id | title | tags |\n|---|---|---|\n| direct-card | t |  |\n"+proposalRow {
		t.Errorf("入库后 index --local-only = (%d, %q)", code, out)
	}
	card, err := os.ReadFile(formal)
	if err != nil {
		t.Fatal(err)
	}
	if code, out, _ = run("knowledgebase", "show", id, "direct-card"); code != 0 || !strings.HasPrefix(out, string(card)+"\n---\nid: direct-card\n") {
		t.Errorf("show 多卡应在卡间空一行 = (%d, %q)", code, out)
	}
	if code, out, _ = run("knowledgebase", "search", "GBK"); code != 0 || out != "| id | score | title | tags |\n|---|---|---|---|\n| "+id+" | 2 | Python open() 在 Windows 上 GBK 解码崩溃 | python, windows |\n" {
		t.Errorf("search 应大小写不敏感 = (%d, %q)", code, out)
	}
	if code, out, _ = run("knowledgebase", "search", "nothing-here"); code != 0 || out != "[INFO] 没有匹配的经验卡\n" {
		t.Errorf("search 无命中 = (%d, %q)", code, out)
	}
	if code, _, errOut := run("knowledgebase", "inbox", "approve", id); code != 2 || !strings.Contains(errOut, "待审提案不存在") || strings.Contains(errOut, "用法:") {
		t.Errorf("重复 approve = (%d, %q)", code, errOut)
	}

	// reject 删除提案
	if code, _, _ := run("knowledgebase", "add", "--title", "t", "--id", "doomed", "--body", "x"); code != 0 {
		t.Fatalf("add = %d", code)
	}
	doomed := filepath.Join(dir, "inbox", "doomed.md")
	if code, out, _ := run("knowledgebase", "inbox", "reject", "doomed"); code != 0 || out != "[OK] 已删除提案: "+doomed+"\n" {
		t.Errorf("reject = (%d, %q)", code, out)
	}
	if code, _, errOut := run("knowledgebase", "inbox", "reject", "doomed"); code != 2 || errOut != "[ERROR] 待审提案不存在: doomed\n" {
		t.Errorf("重复 reject = (%d, %q)", code, errOut)
	}

	// --dir 覆盖环境变量；选项写在位置参数之后同样生效
	other := filepath.Join(home, "other")
	if code, out, _ := run("knowledgebase", "search", "gbk", "--local-only", "--dir", other); code != 0 || out != "[INFO] 没有匹配的经验卡\n" {
		t.Errorf("--dir 覆盖环境变量 = (%d, %q)", code, out)
	}
	if code, out, _ := run("knowledgebase", "index", "--local-only", "--dir="+other); code != 0 || out != "[INFO] 知识库为空\n" {
		t.Errorf("--dir=<path> 形式 = (%d, %q)", code, out)
	}
	// --body-file
	note := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(note, []byte("来自文件的现象 / 根因 / 避坑\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := run("knowledgebase", "add", "--title", "from file", "--id", "from-file", "--body-file", note); code != 0 || !strings.Contains(out, "from-file.md") {
		t.Errorf("add --body-file = (%d, %q)", code, out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "inbox", "from-file.md")); !strings.HasSuffix(string(data), "---\n\n来自文件的现象 / 根因 / 避坑\n") {
		t.Errorf("--body-file 正文应统一 LF:\n%s", data)
	}
}

// 目录解析的优先级：EXDEVAI_KNOWLEDGEBASE_DIR > <HOME>/.exdevai/knowledgebase；都没有时明确报错。
func TestKnowledgebaseDirResolutionCLI(t *testing.T) {
	home := isolateHome(t)
	// 未设置环境变量：落到 <HOME>/.exdevai/knowledgebase（这里是被 t.TempDir() 替换的假 HOME）
	if code, out, _ := execCLI("", "knowledgebase", "add", "--title", "falls back", "--body", "x"); code != 0 {
		t.Fatalf("add = (%d, %q)", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".exdevai", "knowledgebase", "inbox", "falls-back.md")); err != nil {
		t.Errorf("未设置环境变量时应写入 <HOME>/.exdevai/knowledgebase: %v", err)
	}
	// 相对路径的环境变量基于当前目录；三个新命令在 Git 仓库之外同样可用
	cwd := chdirTemp(t)
	t.Setenv("EXDEVAI_KNOWLEDGEBASE_DIR", "dev_temp/knowledgebase_smoke")
	if code, out, errOut := execCLI("", "knowledgebase", "index"); code != 0 || !strings.Contains(out, "| rust-multi-agent-build-tuning |") || errOut != "" {
		t.Errorf("默认 index 应含内置共享卡 = (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut := execCLI("", "knowledgebase", "index", "--local-only"); code != 0 || out != "[INFO] 知识库为空\n" || errOut != "" {
		t.Errorf("相对路径环境变量 + --local-only + 仓库外运行 = (%d, %q, %q)", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(cwd, "dev_temp")); !os.IsNotExist(err) {
		t.Errorf("index 不应创建目录: %v", err)
	}
	if code, _, _ := execCLI("", "knowledgebase", "add", "--title", "relative", "--body", "x"); code != 0 {
		t.Fatalf("add = %d", code)
	}
	if _, err := os.Stat(filepath.Join(cwd, "dev_temp", "knowledgebase_smoke", "inbox", "relative.md")); err != nil {
		t.Errorf("相对路径应基于当前目录: %v", err)
	}
	// 既无环境变量又无主目录：exit 2 并提示两条出路，而不是落到当前目录
	t.Setenv("EXDEVAI_KNOWLEDGEBASE_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	code, _, errOut := execCLI("", "knowledgebase", "add", "--title", "t", "--body", "x")
	expectUsage(t, "无法确定目录", code, "", errOut, "EXDEVAI_KNOWLEDGEBASE_DIR", "--dir")
	// --dir 仍然可用
	if code, out, _ := execCLI("", "knowledgebase", "index", "--local-only", "--dir", filepath.Join(cwd, "explicit")); code != 0 || out != "[INFO] 知识库为空\n" {
		t.Errorf("--dir 应绕过主目录解析 = (%d, %q)", code, out)
	}
}

// 全新空 HOME 下内置共享卡开箱即用；--local-only 只看本机；本机同 id 覆盖内置卡。
func TestKnowledgebaseBuiltinAndLocalOnlyCLI(t *testing.T) {
	isolateHome(t)
	run := func(args ...string) (int, string, string) { return execCLI("", args...) }

	// 默认 index / search / show 直接命中内置卡
	code, out, errOut := run("knowledgebase", "index")
	if code != 0 || errOut != "" {
		t.Fatalf("默认 index = (%d, %q, %q)", code, out, errOut)
	}
	for _, id := range []string{"rust-multi-agent-build-tuning", "ts-local-verdaccio-registry", "ffmpeg-9-0-noautorotate-display-matrix"} {
		if !strings.Contains(out, "| "+id+" |") {
			t.Errorf("默认 index 缺少内置卡 %q:\n%s", id, out)
		}
	}
	if code, out, errOut = run("knowledgebase", "search", "rust", "sccache"); code != 0 || errOut != "" || !strings.Contains(out, "| rust-multi-agent-build-tuning |") {
		t.Errorf("默认 search 应命中内置 Rust 卡: (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut = run("knowledgebase", "show", "rust-multi-agent-build-tuning"); code != 0 || errOut != "" || !strings.Contains(out, "CARGO_TARGET_DIR") {
		t.Errorf("默认 show 应输出内置 Rust 卡全文: (%d, %q, %q)", code, out, errOut)
	}

	// --local-only 与 --inbox 不包含内置卡
	if code, out, errOut = run("knowledgebase", "index", "--local-only"); code != 0 || out != "[INFO] 知识库为空\n" || errOut != "" {
		t.Errorf("--local-only 空本机库 = (%d, %q, %q)", code, out, errOut)
	}
	if code, _, errOut = run("knowledgebase", "show", "--local-only", "rust-multi-agent-build-tuning"); code != 2 || !strings.Contains(errOut, "经验卡不存在") {
		t.Errorf("show --local-only 不应回退内置卡: (%d, %q)", code, errOut)
	}
	if code, _, errOut = run("knowledgebase", "show", "--inbox", "rust-multi-agent-build-tuning"); code != 2 || !strings.Contains(errOut, "经验卡不存在") {
		t.Errorf("show --inbox 不应回退内置卡: (%d, %q)", code, errOut)
	}

	// 本机同 id 覆盖内置卡
	if code, _, errOut = run("knowledgebase", "add", "--id", "rust-multi-agent-build-tuning", "--title", "本机定制 Rust 卡", "--tags", "rust,custom", "--body", "本机覆盖正文", "--direct"); code != 0 {
		t.Fatalf("本机覆盖 add 失败: (%d, %q)", code, errOut)
	}
	if code, out, _ = run("knowledgebase", "show", "rust-multi-agent-build-tuning"); code != 0 || !strings.Contains(out, "本机覆盖正文") || strings.Contains(out, "CARGO_TARGET_DIR") {
		t.Errorf("show 应输出本机覆盖内容: (%d, %q)", code, out)
	}
	if code, out, _ = run("knowledgebase", "index"); code != 0 || strings.Count(out, "| rust-multi-agent-build-tuning |") != 1 || !strings.Contains(out, "| rust-multi-agent-build-tuning | 本机定制 Rust 卡 | rust, custom |") {
		t.Errorf("index 应合并去重并显示本机覆盖标题:\n%s", out)
	}
}

func TestKnowledgebasePublishCLI(t *testing.T) {
	isolateHome(t)
	run := func(args ...string) (int, string, string) { return execCLI("", args...) }

	// 用法错误一律 exit 2
	for name, args := range map[string][]string{
		"publish 缺 id":          {"knowledgebase", "publish"},
		"publish 多余 id":         {"knowledgebase", "publish", "a", "b"},
		"publish 非法 repo":       {"knowledgebase", "publish", "--dry-run", "--repo", "bad", "a"},
		"publish dry-run 带值":    {"knowledgebase", "publish", "--dry-run=yes", "a"},
		"publish 非法 id":         {"knowledgebase", "publish", "--dry-run", "../evil"},
	} {
		code, out, errOut := run(args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai knowledgebase publish")
	}

	// 本机卡不存在 → exit 2
	if code, _, errOut := run("knowledgebase", "publish", "--dry-run", "no-such-card"); code != 2 || !strings.Contains(errOut, "本机经验卡不存在") {
		t.Errorf("缺卡 = (%d, %q)", code, errOut)
	}

	// 收件箱中合法卡 --inbox --dry-run → exit 0
	if code, _, errOut := run("knowledgebase", "add", "--id", "clean-card", "--title", "通用卡", "--tags", "go,ci", "--body", "纯通用内容"); code != 0 {
		t.Fatalf("add 失败: (%d, %q)", code, errOut)
	}
	if code, out, errOut := run("knowledgebase", "publish", "--inbox", "--dry-run", "clean-card"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] 安检通过（dry-run，未上传）") {
		t.Errorf("dry-run 通过 = (%d, %q, %q)", code, out, errOut)
	}

	// 含本机个人路径的卡 → 安检阻断 exit 1（[FAIL]）
	if code, _, errOut := run("knowledgebase", "add", "--id", "bad-leak", "--title", "含路径卡", "--tags", "win", "--body", `路径 C:\Users\pop\work`, "--direct"); code != 0 {
		t.Fatalf("add 失败: (%d, %q)", code, errOut)
	}
	if code, out, errOut := run("knowledgebase", "publish", "--dry-run", "bad-leak"); code != 1 || !strings.Contains(out, `Users\pop`) || !strings.HasPrefix(errOut, "[FAIL] 安检未通过") {
		t.Errorf("安检阻断应 exit 1: (%d, %q, %q)", code, out, errOut)
	}

	// pull 用法错误校验（不触发真实网络）
	for name, args := range map[string][]string{
		"pull 多余位置参数": {"knowledgebase", "pull", "extra"},
		"pull 非法 repo":  {"knowledgebase", "pull", "--repo", "bad"},
		"pull 非法分支":   {"knowledgebase", "pull", "--branch", "../evil"},
		"pull 未知选项":   {"knowledgebase", "pull", "--force"},
	} {
		code, out, errOut := run(args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai knowledgebase pull")
	}

	// CLI 读取三层切换：共享缓存目录一旦存在 .pull.json，无需重编二进制即可看到新拉取的共享卡，且不复活已移除内置卡
	sharedCache := filepath.Join(t.TempDir(), "pulled-cache")
	if err := os.MkdirAll(sharedCache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedCache, "fresh-pulled-card.md"),
		[]byte("---\nid: fresh-pulled-card\ntitle: 纯文本增量拉取的新卡\ntags: [pull, hot-update]\ncreated: 2026-12-15\n---\n\n无需重编二进制即可生效\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedCache, ".pull.json"), []byte(`{"repo":"guohub8080/exdevai","branch":"main","count":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := run("knowledgebase", "index", "--shared-dir", sharedCache); code != 0 || errOut != "" ||
		!strings.Contains(out, "| fresh-pulled-card | 纯文本增量拉取的新卡 |") || strings.Contains(out, "rust-multi-agent-build-tuning") {
		t.Errorf("pull 缓存接管后 CLI index 不符: (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut := run("knowledgebase", "show", "--shared-dir", sharedCache, "fresh-pulled-card"); code != 0 || errOut != "" ||
		!strings.Contains(out, "无需重编二进制即可生效") {
		t.Errorf("pull 缓存接管后 CLI show 不符: (%d, %q, %q)", code, out, errOut)
	}
	if code, out, _ := run("knowledgebase", "index", "--local-only", "--shared-dir", sharedCache); code != 0 || strings.Contains(out, "fresh-pulled-card") {
		t.Errorf("--local-only 应忽略 pull 共享缓存: (%d, %q)", code, out)
	}
}

func TestUpgradeCLIAndAutoUpgradeCommandFilter(t *testing.T) {
	isolateHome(t)
	// 1) upgrade -h 与用法错误（不触发真实网络）
	if code, out, errOut := execCLI("", "upgrade", "-h"); code != 0 || errOut != "" || !strings.Contains(out, "--check") || !strings.Contains(out, "--force") {
		t.Fatalf("upgrade -h = (%d, %q, %q)", code, out, errOut)
	}
	for name, args := range map[string][]string{
		"upgrade 位置参数":   {"upgrade", "extra"},
		"upgrade 非法 repo": {"upgrade", "--check", "--repo", "invalid"},
		"upgrade 布尔带值":   {"upgrade", "--check=true"},
		"upgrade 未知选项":   {"upgrade", "--unknown"},
	} {
		code, out, errOut := execCLI("", args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai upgrade")
	}

	// 2) shouldAutoUpgrade 白名单与豁免边界
	for _, allowed := range [][]string{
		{"check"},
		{"--root", ".", "handoff", "status"},
		{"init", "--all"},
		{"sync"},
		{"verify", "go"},
		{"scope"},
		{"knowledgebase", "index"},
		{"rules", "list"},
		{"skill", "install"},
	} {
		if !shouldAutoUpgrade(allowed) {
			t.Errorf("shouldAutoUpgrade(%v) 应为 true", allowed)
		}
	}
	for _, blocked := range [][]string{
		{},
		{"--help"},
		{"version"},
		{"-v"},
		{"upgrade"},
		{"upgrade", "--check"},
		{"hook", "pre-commit"},
		{"hook", "pre-push"},
		{"hook", "agent-guard"},
		{"skill", "print"},
		{"check", "-h"},
		{"--root"},
		{"handoff", "status", "--json"},
		{"handoff", "doctor", "--json"},
		{"handoff", "next", "--json"},
	} {
		if shouldAutoUpgrade(blocked) {
			t.Errorf("shouldAutoUpgrade(%v) 应为 false（热路径/只读管道/帮助严禁自动升级）", blocked)
		}
	}
}

func TestRulesListCLI(t *testing.T) {
	// 不带 --root 且位于仓库之外：只有规则表格，没有仓库相关提示
	chdirTemp(t)
	names := []string{
		"git-lf", "no-tracked-bin", "py-utf8", "no-tmp-hardcode", "rust-no-unwrap",
		"ts-no-lodash", "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish",
		"ts-no-nil-compare", "ts-no-undefined-assign", "ts-es-toolkit-import",
		"ts-pkg-no-publish-registry", "ts-pkg-no-npmrc-registry", "ts-pkg-no-link",
		"ts-pkg-verdaccio", "ts-pkg-verdaccio-probe",
		"go-path-stdlib", "py-path-stdlib", "rust-path-stdlib", "ts-path-stdlib",
		"no-manual-path-concat", "no-unfinished-stub", "rust-sccache-probe",
	}
	code, out, errOut := execCLI("", "rules", "list")
	if code != 0 || errOut != "" {
		t.Fatalf("rules list = (%d, %q)", code, errOut)
	}
	rows := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(rows) != len(names)+2 || rows[0] != "| name | description |" || rows[1] != "|---|---|" {
		t.Fatalf("rules list 表格不符:\n%s", out)
	}
	for i, name := range names {
		if !strings.HasPrefix(rows[i+2], "| "+name+" | ") || !strings.HasSuffix(rows[i+2], " |") || len(rows[i+2]) < len(name)+8 {
			t.Errorf("第 %d 行应为 %s 的表格行: %q", i+3, name, rows[i+2])
		}
	}
	for name, args := range map[string][]string{
		"缺子命令":   {"rules"},
		"未知子命令":  {"rules", "fly"},
		"多余位置参数": {"rules", "list", "x"},
		"未知选项":   {"rules", "list", "--all"},
	} {
		code, out, errOut := execCLI("", args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai rules list")
	}

	// 仓库内：附上本仓已勾选的规则
	repo := gitutiltest.NewRepo(t)
	run := func() (int, string) {
		code, out, _ := execCLI("", "--root", repo.Root, "rules", "list")
		return code, out
	}
	repo.Write(t, "exdevai.toml", "[guards]\nrules = [\"py-utf8\", \"git-lf\"]\n")
	if code, out := run(); code != 0 || !strings.HasSuffix(out, "[INFO] 当前仓库已勾选 2 条: py-utf8, git-lf\n") {
		t.Errorf("已勾选提示不符: (%d, %q)", code, out)
	}
	repo.Write(t, "exdevai.toml", "[guards]\nrules = []\n")
	if code, out := run(); code != 0 || !strings.Contains(out, "[INFO] 当前仓库未勾选任何内置规则") {
		t.Errorf("未勾选提示不符: (%d, %q)", code, out)
	}
	// 配置有错不阻断清单：仍能看规则，并提示去 check 看详情
	repo.Write(t, "exdevai.toml", "[guards]\nrules = [\"bogus\"]\n")
	if code, out := run(); code != 0 || !strings.Contains(out, "exdevai.toml 无法读取") || !strings.Contains(out, "| git-lf |") {
		t.Errorf("配置有错时仍应输出清单: (%d, %q)", code, out)
	}
}

func TestSkillCLI(t *testing.T) {
	home := isolateHome(t)
	// print：与内置 SKILL.md 逐字节一致
	if code, out, errOut := execCLI("", "skill", "print"); code != 0 || out != string(templates.SkillMD()) || errOut != "" {
		t.Errorf("skill print = (%d, %q, %q)", code, out, errOut)
	}
	// 默认安装到 <HOME>/.agents/skills/exdevai（这里是被 t.TempDir() 替换的假 HOME）
	target := filepath.Join(home, ".agents", "skills", "exdevai", "SKILL.md")
	if code, out, _ := execCLI("", "skill", "install"); code != 0 || out != "[OK] 已安装 Skill: "+target+"\n" {
		t.Errorf("skill install = (%d, %q)", code, out)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != string(templates.SkillMD()) {
		t.Errorf("安装内容应与内置 SKILL.md 一致: %v", err)
	}
	// 幂等：已存在时跳过且不改写；--force 才覆盖
	custom := []byte("# 我自己的版本\n")
	if err := os.WriteFile(target, custom, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := execCLI("", "skill", "install"); code != 0 || out != "[INFO] 已存在，跳过: "+target+"（覆盖请加 --force）\n" {
		t.Errorf("重复安装应跳过: (%d, %q)", code, out)
	}
	if data, _ := os.ReadFile(target); string(data) != string(custom) {
		t.Error("未传 --force 不应覆盖已有的 SKILL.md")
	}
	if code, out, _ := execCLI("", "skill", "install", "--force"); code != 0 || out != "[OK] 已覆盖: "+target+"\n" {
		t.Errorf("--force = (%d, %q)", code, out)
	}
	if data, _ := os.ReadFile(target); string(data) != string(templates.SkillMD()) {
		t.Error("--force 后应恢复为内置内容")
	}
	// 自定义目录（--dir <path> 与 --dir=<path> 两种写法）
	for _, args := range [][]string{
		{"skill", "install", "--dir", filepath.Join(t.TempDir(), "a", "exdevai")},
		{"skill", "install", "--dir=" + filepath.Join(t.TempDir(), "b", "exdevai")},
	} {
		if code, out, errOut := execCLI("", args...); code != 0 || !strings.HasPrefix(out, "[OK] 已安装 Skill: ") || errOut != "" {
			t.Errorf("%v = (%d, %q, %q)", args, code, out, errOut)
		}
	}
	// 用法错误
	for name, args := range map[string][]string{
		"缺子命令":         {"skill"},
		"未知子命令":        {"skill", "fly"},
		"print 带参数":    {"skill", "print", "x"},
		"print 带选项":    {"skill", "print", "--force"},
		"install 位置参数": {"skill", "install", "x"},
		"布尔选项带值":       {"skill", "install", "--force=yes"},
		"dir 缺值":       {"skill", "install", "--dir"},
	} {
		code, out, errOut := execCLI("", args...)
		expectUsage(t, name, code, out, errOut, "用法: exdevai skill")
	}
	// 取不到主目录时明确报错并提示 --dir，而不是写进当前目录
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	code, out, errOut := execCLI("", "skill", "install")
	expectUsage(t, "无法确定主目录", code, out, errOut, "--dir")
}

// knowledgebase / rules / skill 与 Git 仓库无关：在仓库之外的目录同样可用；需要仓库的命令照旧报 exit 2。
func TestRepoFreeCommandsRunOutsideGitRepo(t *testing.T) {
	isolateHome(t)
	cwd := chdirTemp(t)
	if code, out, errOut := execCLI("", "knowledgebase", "index"); code != 0 || !strings.Contains(out, "| rust-multi-agent-build-tuning |") || errOut != "" {
		t.Errorf("knowledgebase 在仓库外 = (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut := execCLI("", "knowledgebase", "index", "--local-only"); code != 0 || out != "[INFO] 知识库为空\n" || errOut != "" {
		t.Errorf("knowledgebase --local-only 在仓库外 = (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut := execCLI("", "rules", "list"); code != 0 || strings.Contains(out, "当前仓库") || errOut != "" {
		t.Errorf("rules list 在仓库外不应打印仓库相关提示: (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut := execCLI("", "skill", "install", "--dir", filepath.Join(cwd, ".claude", "skills", "exdevai")); code != 0 || errOut != "" {
		t.Errorf("skill install 在仓库外 = (%d, %q, %q)", code, out, errOut)
	}
	for _, cmd := range []string{"check", "scope", "verify", "handoff", "init", "sync"} {
		code, _, errOut := execCLI("", cmd)
		if code != 2 || !strings.Contains(errOut, "当前目录不在 Git 仓库内") {
			t.Errorf("%s 在仓库外应报 exit 2，实际 (%d, %q)", cmd, code, errOut)
		}
	}
}

// 勾选 guards.rules 后 check 变为 6 项：全绿返回 0，规则命中返回 1，未知规则名是配置错误返回 2。
func TestCheckWithRulesCLI(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, ".gitattributes", "* text=auto eol=lf\n")
	repo.Write(t, "exdevai.toml", "[guards]\nrules = [\"git-lf\", \"no-tracked-bin\", \"no-tmp-hardcode\"]\n")
	repo.Commit(t, "seed", ".gitignore", ".gitattributes", "exdevai.toml")
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}
	code, out, _ := run("check")
	if code != 0 || !strings.Contains(out, "[OK] [6/6] 内置局部硬约束") || !strings.Contains(out, "[OK] exdevai check 通过 (6/6)") {
		t.Errorf("勾选规则后应 6/6 通过: (%d, %q)", code, out)
	}
	// 已暂存的违规文件（对 git ls-files 而言已跟踪）让 check 失败
	repo.Write(t, "tool.sh", "#!/bin/sh\ncp a /tmp/b\n")
	repo.Add(t, "tool.sh")
	code, out, _ = run("check")
	if code != 1 || !strings.Contains(out, "[FAIL] no-tmp-hardcode: tool.sh:2:") || !strings.Contains(out, "exdevai check 未通过 (5/6 项通过)") {
		t.Errorf("规则命中应返回 1: (%d, %q)", code, out)
	}
	// 未跟踪的违规文件不参与扫描
	repo.Git(t, "reset", "-q", "HEAD")
	if code, out, _ = run("check"); code != 0 {
		t.Errorf("未跟踪文件不应被扫描: (%d, %q)", code, out)
	}
	// 未知规则名：exit 2 并列出全部合法规则名
	repo.Write(t, "exdevai.toml", "[guards]\nrules = [\"git-lf\", \"no-such-rule\"]\n")
	code, out, errOut := run("check")
	expectUsage(t, "未知规则名", code, out, errOut, "no-such-rule", "git-lf, no-tracked-bin, py-utf8, no-tmp-hardcode, rust-no-unwrap, ts-no-lodash")
}

func TestCheckRulesExcludeAndAllHitsCLI(t *testing.T) {
	// check -h 应展示 --all-hits
	if code, out, errOut := execCLI("", "check", "-h"); code != 0 || errOut != "" || !strings.Contains(out, "--all-hits") {
		t.Fatalf("check -h 应含 --all-hits: (%d, %q, %q)", code, out, errOut)
	}

	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Write(t, ".gitattributes", "* text=auto eol=lf\n")
	repo.Write(t, "dist/bundle.js", "const a = b ?? '/tmp/gen';\n")
	repo.Write(t, "probes/p.ts", "const c = d ?? 1;\n")
	repo.Write(t, "exdevai.toml", `
[guards]
rules = ["git-lf", "no-tmp-hardcode", "ts-no-nullish"]
rules_exclude = ["dist/**", "probes/**"]
`)
	repo.Commit(t, "seed", ".gitignore", ".gitattributes", "dist/bundle.js", "probes/p.ts", "exdevai.toml")
	run := func(args ...string) (int, string, string) {
		return execCLI("", append([]string{"--root", repo.Root}, args...)...)
	}

	// check 与 hook pre-commit 均尊重 rules_exclude
	if code, out, errOut := run("check"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] exdevai check 通过 (6/6)") {
		t.Fatalf("rules_exclude 下 check 应 6/6 通过: (%d, %q, %q)", code, out, errOut)
	}
	if code, _, errOut := run("hook", "pre-commit"); code != 0 || errOut != "" {
		t.Fatalf("rules_exclude 下 hook pre-commit 应放行: (%d, %q)", code, errOut)
	}

	// 超过 50 处命中：默认截断，--all-hits 输出全部（可与 --no-strict-size 组合）
	var lines []string
	for i := 0; i < 55; i++ {
		lines = append(lines, "export const v = a ?? 1;")
	}
	repo.Write(t, "src/many.ts", strings.Join(lines, "\n")+"\n")
	repo.Add(t, "src/many.ts")
	code, out, _ := run("check")
	if code != 1 || strings.Count(out, "[FAIL] ts-no-nullish: src/many.ts:") != 50 || !strings.Contains(out, "共 55 处命中，以上仅显示前 50 处") {
		t.Fatalf("默认 check 应截断在 50 处: code=%d count=%d\n%s", code, strings.Count(out, "[FAIL] ts-no-nullish: src/many.ts:"), out)
	}
	code, out, _ = run("check", "--no-strict-size", "--all-hits")
	if code != 1 || strings.Count(out, "[FAIL] ts-no-nullish: src/many.ts:") != 55 || !strings.Contains(out, "src/many.ts:55:") || !strings.Contains(out, "共 55 处命中（已全量显示）") {
		t.Fatalf("check --all-hits 应输出全部 55 处: code=%d count=%d\n%s", code, strings.Count(out, "[FAIL] ts-no-nullish: src/many.ts:"), out)
	}

	// 非法 rules_exclude glob 按配置错误返回 exit 2
	repo.Write(t, "exdevai.toml", "[guards]\nrules = [\"ts-no-nullish\"]\nrules_exclude = [\"a/**b\"]\n")
	code, out, errOut := run("check")
	expectUsage(t, "非法 rules_exclude glob", code, out, errOut, "非法 glob")
}

// 命名约束：子命令、别名、环境变量、包名与标识符一律使用全称 knowledgebase，严禁 kb 简拼。
func TestKnowledgebaseNeverAbbreviated(t *testing.T) {
	// CLI 不提供任何简拼别名
	for _, args := range [][]string{{"kb"}, {"kb", "index"}, {"KB", "index"}, {"k", "index"}} {
		code, _, errOut := execCLI("", args...)
		if code != 2 || !strings.Contains(errOut, "未知子命令") {
			t.Errorf("%v 不应成为可用命令或别名: (%d, %q)", args, code, errOut)
		}
	}
	// 源码、内置资产与 README 中不出现简拼（标识符、环境变量名、路径成分）；测试文件允许在反例里出现
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skipf("未找到仓库根，跳过源码扫描: %v", err)
	}
	abbrev := regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])kb([A-Z_][A-Za-z0-9_]*)?([^A-Za-z0-9]|$)`)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (name == ".git" || name == "dev_temp" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		slash := filepath.ToSlash(rel)
		isAsset := strings.HasPrefix(slash, "internal/templates/assets/") || strings.HasPrefix(slash, "internal/knowledgebase/builtin/")
		if strings.HasSuffix(name, "_test.go") || !(strings.HasSuffix(name, ".go") || name == "README.md" || isAsset) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if loc := abbrev.FindStringIndex(line); loc != nil {
				t.Errorf("%s:%d 出现 kb 简拼: %q", rel, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestInitPresetCLI(t *testing.T) {
	// 1) 多语言组合初始化 + 提交 + 自检 6/6 全通过闭环（验证生成的 eslint.config.js 与 rust-sccache-probe 均通过）
	// 注入隔离的假 sccache 可执行文件，使测试不依赖宿主是否安装 sccache，在三端均确定通过。
	fakeSccache := filepath.Join(t.TempDir(), "sccache")
	if runtime.GOOS == "windows" {
		fakeSccache += ".exe"
	}
	if err := os.WriteFile(fakeSccache, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("RUSTC_WRAPPER", fakeSccache)

	repo := gitutiltest.NewRepo(t)
	if code, out, errOut := execCLI("", "--root", repo.Root, "init", "--preset", "rust,ts"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已创建: eslint.config.js") {
		t.Fatalf("init --preset rust,ts = (%d, %q, %q)", code, out, errOut)
	}
	repo.Git(t, "add", "--", ".")
	repo.Git(t, "commit", "-q", "-m", "init rust,ts")
	if code, out, errOut := execCLI("", "--root", repo.Root, "check"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] exdevai check 通过 (6/6)") || !strings.Contains(out, "rust-sccache-probe") {
		t.Fatalf("init --preset rust,ts 提交后 check 应 6/6 通过: (%d, %q, %q)", code, out, errOut)
	}

	// 2) 非法 / 重复 / 缺值预设一律 exit 2
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--root", repo.Root, "init", "--preset", "java"}, "未知预设"},
		{[]string{"--root", repo.Root, "init", "--preset", "ts,ts"}, "重复指定预设"},
		{[]string{"--root", repo.Root, "init", "--preset", "rust,"}, "含空项"},
		{[]string{"--root", repo.Root, "init", "--preset", "ts,ts-pkg"}, "已包含 ts"},
		{[]string{"--root", repo.Root, "init", "--preset"}, "需要一个值"},
	} {
		code, _, errOut := execCLI("", tc.args...)
		if code != 2 || !strings.Contains(errOut, tc.want) {
			t.Errorf("init %v = (%d, %q), 期望 exit 2 且含 %q", tc.args, code, errOut, tc.want)
		}
	}

	// 3) ts-pkg 预设：专为 TypeScript npm 包启用 ts-pkg-verdaccio 与 [verify.pack]，且初始化即通过 check
	pkgRepo := gitutiltest.NewRepo(t)
	if code, out, errOut := execCLI("", "--root", pkgRepo.Root, "init", "--preset", "ts-pkg"); code != 0 || errOut != "" || !strings.Contains(out, "[OK] 已创建: eslint.config.js") {
		t.Fatalf("init --preset ts-pkg = (%d, %q, %q)", code, out, errOut)
	}
	pkgRepo.Write(t, "package.json", "{\"name\":\"@guohub8080/demo\",\"version\":\"0.1.0\"}\n")
	pkgRepo.Git(t, "add", "--", ".")
	pkgRepo.Git(t, "commit", "-q", "-m", "init ts-pkg")
	if code, out, errOut := execCLI("", "--root", pkgRepo.Root, "check"); code != 0 || errOut != "" || !strings.Contains(out, "ts-pkg-verdaccio") || !strings.Contains(out, "项目自选规范: ts-pkg, verdaccio-local") {
		t.Fatalf("init --preset ts-pkg 提交后 check 应通过并启用 ts-pkg-verdaccio 与项目自选规范: (%d, %q, %q)", code, out, errOut)
	}
	if code, out, errOut := execCLI("", "--root", pkgRepo.Root, "rules", "list"); code != 0 || errOut != "" || !strings.Contains(out, "当前仓库自选规范: ts-pkg, verdaccio-local") {
		t.Fatalf("rules list 应展示项目自选规范: (%d, %q, %q)", code, out, errOut)
	}
}

func TestVerifyStepOSCLI(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	otherOS := "windows"
	if runtime.GOOS == "windows" {
		otherOS = "linux"
	}
	repo.Write(t, "exdevai.toml", "[verify.cross]\nsteps = [\n  { cmd = \"exit 7\", os = \""+otherOS+"\" },\n]\n")
	code, out, errOut := execCLI("", "--root", repo.Root, "verify", "cross")
	if code != 0 || errOut != "" || !strings.Contains(out, "SKIPPED (os="+otherOS+", current="+runtime.GOOS+")") {
		t.Fatalf("verify 跳过不匹配平台步骤失败: (%d, %q, %q)", code, out, errOut)
	}
	// 非法 os 名按配置错误返回 exit 2
	repo.Write(t, "exdevai.toml", "[verify.cross]\nsteps = [ { cmd = \"echo hi\", os = \"Windows\" } ]\n")
	if code, _, errOut := execCLI("", "--root", repo.Root, "verify", "cross"); code != 2 || !strings.Contains(errOut, "未知操作系统") {
		t.Errorf("非法 os 应返回 exit 2: (%d, %q)", code, errOut)
	}
}

func TestVerifyResourceGuardCLI(t *testing.T) {
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, "a.txt", "a\n")
	repo.Commit(t, "init", "a.txt")
	t.Setenv("EXDEVAI_LOCKS_DIR", t.TempDir())

	// 非法 lock 路径穿越按配置错误 exit 2
	repo.Write(t, "exdevai.toml", "[verify.r]\nlock = \"../bad\"\nsteps = [ { cmd = \"echo hi\" } ]\n")
	if code, _, errOut := execCLI("", "--root", repo.Root, "verify", "r"); code != 2 || !strings.Contains(errOut, "非法锁名") {
		t.Errorf("非法 lock 应返回 exit 2: (%d, %q)", code, errOut)
	}

	if runtime.GOOS == "windows" {
		return
	}
	// 完整资源保护组合（lock + low_priority + env + timeout）正常通过
	repo.Write(t, "exdevai.toml", `
[verify.r]
lock = "rust-build"
low_priority = true
timeout = "5s"
env = { CARGO_BUILD_JOBS = "2" }
steps = [ { cmd = "test \"$CARGO_BUILD_JOBS\" = 2" } ]
`)
	if code, out, errOut := execCLI("", "--root", repo.Root, "verify", "r"); code != 0 || errOut != "" ||
		!strings.Contains(out, "[INFO] 已获取资源锁 rust-build") {
		t.Fatalf("资源保护 verify 应通过: (%d, %q, %q)", code, out, errOut)
	}

	// 超时返回退出码 124
	repo.Write(t, "exdevai.toml", "[verify.t]\ntimeout = \"150ms\"\nsteps = [ { cmd = \"sleep 20\" } ]\n")
	if code, _, errOut := execCLI("", "--root", repo.Root, "verify", "t"); code != 124 || !strings.Contains(errOut, "rc=timeout") {
		t.Errorf("超时应返回 124 且标明 rc=timeout: (%d, %q)", code, errOut)
	}

	// lock_timeout 未配 lock 属于配置错误（exit 2）
	repo.Write(t, "exdevai.toml", "[verify.bad]\nlock_timeout = \"5s\"\nsteps = [ { cmd = \"echo hi\" } ]\n")
	if code, _, errOut := execCLI("", "--root", repo.Root, "verify", "bad"); code != 2 || !strings.Contains(errOut, "lock_timeout") {
		t.Errorf("无 lock 配 lock_timeout 应返回 exit 2: (%d, %q)", code, errOut)
	}

	// 借锁执行单条临时命令：不跑 steps，不误吞子命令里的 --help / --root / --
	repo.Write(t, "sub/ok.txt", "1\n")
	repo.Write(t, "exdevai.toml", `
[verify.r]
lock = "rust-build"
lock_timeout = "3s"
low_priority = true
timeout = "5s"
env = { CARGO_BUILD_JOBS = "2" }
steps = [ { cmd = "exit 99" } ]
`)
	if code, out, errOut := execCLI("", "--root", repo.Root, "verify", "r", "--dir", "sub", "--",
		"sh", "-c", `test "$CARGO_BUILD_JOBS" = 2 && test "$1" = --help && test "$2" = --root && test -f ok.txt`, "--", "--help", "--root"); code != 0 || errOut != "" ||
		!strings.Contains(out, "[INFO] 已获取资源锁 rust-build") || !strings.Contains(out, "lock_timeout=3s") {
		t.Fatalf("借锁执行临时命令应通过且保留子命令参数: (%d, %q, %q)", code, out, errOut)
	}

	// verify -- 缺命令或单独传 --dir 属于用法错误（exit 2）
	if code, _, errOut := execCLI("", "--root", repo.Root, "verify", "r", "--"); code != 2 || !strings.Contains(errOut, "缺少要执行的命令") {
		t.Errorf("-- 后缺命令应返回 exit 2: (%d, %q)", code, errOut)
	}
	if code, _, errOut := execCLI("", "--root", repo.Root, "verify", "r", "--dir", "sub"); code != 2 || !strings.Contains(errOut, "--dir") {
		t.Errorf("未配 -- 传 --dir 应返回 exit 2: (%d, %q)", code, errOut)
	}
}
