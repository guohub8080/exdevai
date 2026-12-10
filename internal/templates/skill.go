package templates

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SkillFileName 是内置 Skill 在安装目录内的固定文件名。
const SkillFileName = "SKILL.md"

// SkillMD 返回内置的官方 SKILL.md（assets/skill/SKILL.md）；仓库对外的 skills/exdevai/SKILL.md 必须与它逐字节一致。
func SkillMD() []byte { return asset("skill/SKILL.md") }

// DefaultSkillDir 返回默认安装目录 <home>/.agents/skills/exdevai。
// 取用户主目录的方式由调用方注入，测试用假实现替代，绝不触碰宿主 HOME。
func DefaultSkillDir(userHomeDir func() (string, error)) (string, error) {
	home, err := userHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("无法确定用户主目录；请用 --dir 指定 Skill 安装目录")
	}
	return filepath.Join(home, ".agents", "skills", "exdevai"), nil
}

// SkillInstall 把内置 SKILL.md 写入 dir/SKILL.md（目录不存在则一并创建）。
// 目标已存在且未传 force 时不覆盖并返回 skipped=true，保证重复执行安全幂等。
func SkillInstall(dir string, force bool, out io.Writer) (skipped bool, err error) {
	target := filepath.Join(dir, SkillFileName)
	existed := false
	if info, statErr := os.Lstat(target); statErr == nil {
		existed = true
		if info.IsDir() {
			return false, fmt.Errorf("目标路径被目录占用: %s", target)
		}
		if !force {
			fmt.Fprintf(out, "[INFO] 已存在，跳过: %s（覆盖请加 --force）\n", target)
			return true, nil
		}
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return false, statErr
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("创建目录: %w", err)
	}
	if err := os.WriteFile(target, SkillMD(), 0o644); err != nil {
		return false, fmt.Errorf("写入 %s: %w", target, err)
	}
	if existed {
		fmt.Fprintf(out, "[OK] 已覆盖: %s\n", target)
	} else {
		fmt.Fprintf(out, "[OK] 已安装 Skill: %s\n", target)
	}
	return false, nil
}
