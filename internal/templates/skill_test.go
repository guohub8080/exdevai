package templates

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/frontmatter"
)

// 内置 Skill 必须精简（≤ 60 行）、带合法 frontmatter，并覆盖规格要求的全部调用指引。
func TestSkillAsset(t *testing.T) {
	data := SkillMD()
	if len(data) == 0 {
		t.Fatal("内置 SKILL.md 为空")
	}
	text := string(data)
	// 行数按 wc -l 与"按换行拆分"两种口径都不得超限，且末尾必须有换行
	if n := bytes.Count(data, []byte("\n")); n > 60 || n != len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) {
		t.Errorf("SKILL.md 行数超限或末尾缺少换行: wc -l = %d\n%s", n, text)
	}
	if bytes.Contains(data, []byte("\r")) {
		t.Error("SKILL.md 应统一 LF 行尾")
	}
	m, err := frontmatter.Parse(data)
	if err != nil {
		t.Fatalf("SKILL.md frontmatter 无法解析: %v", err)
	}
	if name, _ := m.Get("name"); name != "exdevai" {
		t.Errorf("frontmatter name = %q, 期望 exdevai", name)
	}
	if description, ok := m.Get("description"); !ok || strings.TrimSpace(description) == "" {
		t.Fatal("frontmatter 缺少 description")
	}
	for _, want := range []string{
		"exdevai handoff status", "exdevai handoff claim", "exdevai handoff doctor", "handoff abort", "handoff next",
		"exdevai scope", "exdevai check", "exdevai verify", "exdevai skill install",
		"exdevai knowledgebase index", "exdevai knowledgebase search", "exdevai knowledgebase show", "exdevai knowledgebase add",
		"rust-best-practices", "golang-*", "inbox", "AGENTS.md", "exdevai rules list",
		"no-manual-path-concat", "exdevai:allow-path", "no-unfinished-stub", "exdevai:allow-stub",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("SKILL.md 应说明 %q:\n%s", want, text)
		}
	}
	// 不污染上下文：要求按需查阅、不全量读；提案默认进收件箱待审
	for _, want := range []string{"不要全量读", "不要用 `--direct`"} {
		if !strings.Contains(text, want) {
			t.Errorf("SKILL.md 应包含 %q", want)
		}
	}
	var heads []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			heads = append(heads, line)
		}
	}
	if want := []string{"## 何时调用", "## 个人踩坑库（按需查阅，不要全量读）", "## 铁律"}; !reflect.DeepEqual(heads, want) {
		t.Errorf("SKILL.md 结构不符: %v", heads)
	}
}

func TestDefaultSkillDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	got, err := DefaultSkillDir(func() (string, error) { return home, nil })
	if want := filepath.Join(home, ".agents", "skills", "exdevai"); err != nil || got != want {
		t.Errorf("DefaultSkillDir = (%q, %v), 期望 %q", got, err, want)
	}
	_, err = DefaultSkillDir(func() (string, error) { return "", errors.New("no home") })
	if err == nil || !strings.Contains(err.Error(), "--dir") {
		t.Errorf("取不到主目录应报错并提示 --dir，实际: %v", err)
	}
	if _, err := DefaultSkillDir(func() (string, error) { return "  ", nil }); err == nil {
		t.Error("主目录为空白应报错")
	}
}

// 安装一律落在 t.TempDir() 内；默认目录只通过注入假 HOME 验证，绝不触碰宿主 ~/.agents。
func TestSkillInstall(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nested", "skills", "exdevai") // 目录尚不存在
	target := filepath.Join(dir, SkillFileName)
	var out bytes.Buffer

	skipped, err := SkillInstall(dir, false, &out)
	if err != nil || skipped {
		t.Fatalf("首次安装: (%v, %v)", skipped, err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("应创建 %s: %v", SkillFileName, err)
	}
	if !bytes.Equal(data, SkillMD()) {
		t.Error("安装的 SKILL.md 应与内置内容逐字节一致")
	}
	if want := "[OK] 已安装 Skill: " + target + "\n"; out.String() != want {
		t.Errorf("输出不符: %q", out.String())
	}
	// 权限位仅在类 Unix 平台有意义（Windows 上可写文件恒报 0666）
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("SKILL.md 权限应为 0644: (%v, %v)", info, err)
		}
	}

	// 幂等：已存在且未传 force 时跳过，不改写用户可能已经改过的文件
	custom := []byte("# 用户自己的版本\n")
	if err := os.WriteFile(target, custom, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	skipped, err = SkillInstall(dir, false, &out)
	if err != nil || !skipped {
		t.Fatalf("重复安装应跳过: (%v, %v)", skipped, err)
	}
	if want := "[INFO] 已存在，跳过: " + target + "（覆盖请加 --force）\n"; out.String() != want {
		t.Errorf("跳过输出不符: %q", out.String())
	}
	if data, _ := os.ReadFile(target); !bytes.Equal(data, custom) {
		t.Error("未传 force 时不应覆盖已有的 SKILL.md")
	}

	// --force 恢复为内置版本
	out.Reset()
	skipped, err = SkillInstall(dir, true, &out)
	if err != nil || skipped {
		t.Fatalf("--force 覆盖: (%v, %v)", skipped, err)
	}
	if data, _ := os.ReadFile(target); !bytes.Equal(data, SkillMD()) {
		t.Error("--force 后应与内置内容一致")
	}
	if want := "[OK] 已覆盖: " + target + "\n"; out.String() != want {
		t.Errorf("覆盖输出不符: %q", out.String())
	}

	// 自定义目录（如项目内 .claude/skills/exdevai）与目标被目录占用的情况
	custom2 := filepath.Join(root, ".claude", "skills", "exdevai")
	if _, err := SkillInstall(custom2, false, io.Discard); err != nil {
		t.Fatalf("安装到自定义目录: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(custom2, SkillFileName)); err != nil || !bytes.Equal(data, SkillMD()) {
		t.Errorf("自定义目录安装不符: %v", err)
	}
	blocked := filepath.Join(root, "blocked")
	if err := os.MkdirAll(filepath.Join(blocked, SkillFileName), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SkillInstall(blocked, true, io.Discard); err == nil {
		t.Error("目标被目录占用时应报错")
	}
	// 目录之外不产生任何文件：恰好两份已安装的 SKILL.md
	var files []string
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("应恰好安装两个文件，实际: %v", files)
	}
}

// 对外发布的 skills/exdevai/SKILL.md 供 `npx skills add` 等外部安装器直接发现，
// 必须与内置 SKILL.md 逐字节一致，防止两份说明各自漂移；该目录只放纯 Markdown，
// 因为安装器会把整个目录复制进用户的 ~/.agents/skills/。
func TestEmbeddedSkillMatchesPublishedSkill(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "..", "go.mod")); err != nil {
		t.Skipf("不在仓库检出内运行，跳过: %v", err)
	}
	dir := filepath.Join("..", "..", "skills", "exdevai")
	published, err := os.ReadFile(filepath.Join(dir, SkillFileName))
	if err != nil {
		t.Fatalf("读取对外发布的 skills/exdevai/%s 失败: %v", SkillFileName, err)
	}
	embedded := SkillMD()
	if !bytes.Equal(published, embedded) {
		t.Errorf("skills/exdevai/SKILL.md 与内置 SKILL.md 不一致（对外 %d 字节 / %d 行，内置 %d 字节 / %d 行）；"+
			"请执行 cp internal/templates/assets/skill/SKILL.md skills/exdevai/SKILL.md 同步",
			len(published), bytes.Count(published, []byte("\n")), len(embedded), bytes.Count(embedded, []byte("\n")))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatalf("skills/exdevai/ 不应为空")
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.ToLower(filepath.Ext(e.Name())) != ".md" {
			t.Errorf("skills/exdevai/ 内只能放纯 Markdown 文件（安装器会整目录复制），发现: %s", e.Name())
		}
	}
}
