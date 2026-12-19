package hooks

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/guohub8080/exdevai/internal/glob"
)

const tmpPathBlockedMsg = "[BLOCKED] 禁止向系统临时目录写入（持久文件、缓存与工作树请放仓库内已忽略的 dev_temp/）"

// tmpPathViolations 返回 paths 中指向系统临时目录（/tmp、/private/tmp 或 $TMPDIR 等）的路径；exdevai:allow-tmp
// 落在当前仓库 dev_temp/ 内的路径放行；若仓库根本身位于临时目录子路径（如测试沙箱），仓库内部路径同样放行。
func tmpPathViolations(o Options, paths []string, cwd string) ([]string, error) {
	if !o.Cfg.Guards.BlockTmpPaths || len(paths) == 0 {
		return nil, nil
	}
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	tmpRoots := systemTmpRoots()
	if len(tmpRoots) == 0 {
		return nil, nil
	}
	rootIsExactTmpRoot := pathEqualsAny(o.Root, tmpRoots)
	rootUnderTmp := !rootIsExactTmpRoot && pathUnderAny(o.Root, tmpRoots)

	var bad []string
	for _, raw := range paths {
		if isBlockedTmpPath(o.Root, cwd, raw, tmpRoots, rootIsExactTmpRoot, rootUnderTmp) {
			bad = append(bad, raw)
		}
	}
	return bad, nil
}

func isBlockedTmpPath(root, cwd, raw string, tmpRoots []string, rootIsExactTmpRoot, rootUnderTmp bool) bool {
	p := strings.TrimSpace(raw)
	if p == "" {
		return false
	}
	expanded, forceTmp := expandLeadingTmpEnv(p)
	p = expanded

	// 先检查是否落在当前仓库内：dev_temp/ 始终放行；当仓库根本身建在临时目录子目录下时，仓库内路径也放行。
	if rel, inside := glob.Rel(root, cwd, p); inside {
		if rel == "dev_temp" || strings.HasPrefix(rel, "dev_temp/") {
			return false
		}
		if rootUnderTmp && !rootIsExactTmpRoot {
			return false
		}
	}
	if forceTmp {
		return true
	}

	// 将目标路径解析为绝对 POSIX 路径（相对路径基于 cwd，缺失 cwd 时回退 root）。
	abs := resolveTargetPOSIX(root, cwd, p)
	if abs == "" {
		return false
	}
	return pathUnderAny(abs, tmpRoots)
}

// expandLeadingTmpEnv 展开路径前导的 $TMPDIR / ${TMPDIR}（及 Windows 常见 $TEMP / $TMP / %TEMP% / %TMP%）。
// 若引用了系统临时环境变量但该环境变量未设置，则 forceTmp=true 直接按系统临时目录拦截。
func expandLeadingTmpEnv(p string) (expanded string, forceTmp bool) {
	norm := glob.ToPOSIX(p)
	prefixes := []struct {
		prefix string
		envKey string
	}{
		{"${TMPDIR}", "TMPDIR"},
		{"$TMPDIR", "TMPDIR"},
		{"${TEMP}", "TEMP"},
		{"$TEMP", "TEMP"},
		{"${TMP}", "TMP"},
		{"$TMP", "TMP"},
		{"%TEMP%", "TEMP"},
		{"%TMP%", "TMP"},
	}
	for _, item := range prefixes {
		if !strings.HasPrefix(norm, item.prefix) {
			continue
		}
		rest := norm[len(item.prefix):]
		if rest != "" && rest[0] != '/' {
			continue
		}
		val := strings.TrimSpace(os.Getenv(item.envKey))
		if val == "" {
			return "/tmp" + rest, true // exdevai:allow-tmp
		}
		return strings.TrimRight(glob.ToPOSIX(val), "/") + rest, false
	}
	return p, false
}

// systemTmpRoots 收集全部需拦截的系统临时目录根（去重、统一 POSIX 规范化，含软链展开版本）。
func systemTmpRoots() []string {
	var raw []string
	raw = append(raw, "/tmp", "/private/tmp") // exdevai:allow-tmp
	if v := strings.TrimSpace(os.Getenv("TMPDIR")); v != "" {
		raw = append(raw, v)
	}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"TEMP", "TMP"} {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				raw = append(raw, v)
			}
		}
		if v := strings.TrimSpace(os.TempDir()); v != "" {
			raw = append(raw, v)
		}
	}

	seen := map[string]bool{}
	var roots []string
	add := func(cand string) {
		norm := cleanAbsPOSIX(cand)
		if norm == "" || norm == "/" || isDriveRoot(norm) {
			return
		}
		key := strings.ToLower(norm)
		if !seen[key] {
			seen[key] = true
			roots = append(roots, norm)
		}
	}
	for _, r := range raw {
		add(r)
		if resolved := resolveSymlinkPOSIX(r); resolved != "" {
			add(resolved)
		}
	}
	return roots
}

func resolveTargetPOSIX(root, cwd, target string) string {
	t := glob.ToPOSIX(target)
	if !isPOSIXOrWinAbs(t) {
		anchor := glob.ToPOSIX(cwd)
		if anchor == "" {
			anchor = glob.ToPOSIX(root)
		}
		if anchor == "" {
			return ""
		}
		t = strings.TrimRight(anchor, "/") + "/" + t
	}
	return cleanAbsPOSIX(t)
}

func pathUnderAny(target string, roots []string) bool {
	cands := pathVariants(target)
	for _, c := range cands {
		lc := strings.ToLower(c)
		for _, r := range roots {
			lr := strings.ToLower(r)
			if lc == lr || strings.HasPrefix(lc, lr+"/") {
				return true
			}
		}
	}
	return false
}

func pathEqualsAny(target string, roots []string) bool {
	cands := pathVariants(target)
	for _, c := range cands {
		lc := strings.ToLower(c)
		for _, r := range roots {
			if lc == strings.ToLower(r) {
				return true
			}
		}
	}
	return false
}

// pathVariants 返回路径的词法清理版、软链展开版以及 /tmp <-> /private/tmp 等价前缀版。exdevai:allow-tmp
func pathVariants(p string) []string {
	clean := cleanAbsPOSIX(p)
	if clean == "" {
		return nil
	}
	out := []string{clean}
	add := func(s string) {
		if s == "" {
			return
		}
		for _, e := range out {
			if e == s {
				return
			}
		}
		out = append(out, s)
	}
	if resolved := resolveSymlinkPOSIX(clean); resolved != "" {
		add(cleanAbsPOSIX(resolved))
	}
	// 跨平台词法等价：即使在 Linux/Windows 上也能把 /private/tmp、C:/tmp 映射为 /tmp exdevai:allow-tmp
	for _, cur := range append([]string(nil), out...) {
		if isWinDriveAbs(cur) {
			driveRel := cur[2:]
			if driveRel == "/tmp" || strings.HasPrefix(driveRel, "/tmp/") || // exdevai:allow-tmp
				driveRel == "/private/tmp" || strings.HasPrefix(driveRel, "/private/tmp/") { // exdevai:allow-tmp
				add(driveRel)
				cur = driveRel
			}
		}
		switch {
		case cur == "/private/tmp": // exdevai:allow-tmp
			add("/tmp") // exdevai:allow-tmp
		case strings.HasPrefix(cur, "/private/tmp/"): // exdevai:allow-tmp
			add("/tmp/" + strings.TrimPrefix(cur, "/private/tmp/")) // exdevai:allow-tmp
		case cur == "/tmp": // exdevai:allow-tmp
			add("/private/tmp") // exdevai:allow-tmp
		case strings.HasPrefix(cur, "/tmp/"): // exdevai:allow-tmp
			add("/private/tmp/" + strings.TrimPrefix(cur, "/tmp/")) // exdevai:allow-tmp
		}
	}
	return out
}

// resolveSymlinkPOSIX 向上回溯至最长已存在祖先目录展开符号链接，再拼回尚未创建的尾部路径。
func resolveSymlinkPOSIX(p string) string {
	native := filepath.FromSlash(glob.ToPOSIX(p))
	if native == "" {
		return ""
	}
	cur := native
	var tail []string
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			res := glob.ToPOSIX(r)
			for i := len(tail) - 1; i >= 0; i-- {
				res = strings.TrimRight(res, "/") + "/" + tail[i]
			}
			return res
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func cleanAbsPOSIX(p string) string {
	p = glob.ToPOSIX(strings.TrimSpace(p))
	if !isPOSIXOrWinAbs(p) {
		return ""
	}
	if isWinDriveAbs(p) {
		drive := p[:2]
		rest := path.Clean("/" + p[2:])
		if rest == "/" {
			return drive + "/"
		}
		return drive + rest
	}
	return path.Clean(p)
}

func isPOSIXOrWinAbs(p string) bool {
	return strings.HasPrefix(p, "/") || isWinDriveAbs(p)
}

func isWinDriveAbs(p string) bool {
	if len(p) < 3 || p[1] != ':' || p[2] != '/' {
		return false
	}
	c := p[0]
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

func isDriveRoot(p string) bool {
	return len(p) == 3 && isWinDriveAbs(p)
}
