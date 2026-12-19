package rules

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// maxTextBytes 是文本类规则的单文件读取上限：超大的生成文件直接跳过，保证 check 毫秒级。
const maxTextBytes = 16 << 20

// check 按规则名扫描已跟踪文件；未知规则名属于配置错误（配置加载阶段已校验）。
func check(name, root string, files []string, rc RuleConfig, out io.Writer) ([]Finding, error) {
	switch name {
	case "git-lf":
		return checkGitLF(root)
	case "no-tracked-bin":
		return checkTrackedBin(root, files)
	case "py-utf8":
		return checkPyUTF8(root, files)
	case "no-tmp-hardcode":
		return checkTmpHardcode(root, files)
	case "rust-no-unwrap":
		return checkRustUnwrap(root, files)
	case "ts-pkg-no-publish-registry":
		return checkTSPkgPublishRegistry(root, files)
	case "ts-pkg-no-npmrc-registry":
		return checkTSPkgNpmrcRegistry(root, files)
	case "ts-pkg-no-link":
		return checkTSPkgLink(root, files)
	case "ts-pkg-verdaccio":
		return checkTSPkgVerdaccio(root, files)
	case "ts-pkg-verdaccio-probe":
		return checkTSPkgVerdaccioProbe(rc, out)
	case "go-path-stdlib":
		return checkGoPathStdlib(root, files)
	case "py-path-stdlib":
		return checkPyPathStdlib(root, files)
	case "rust-path-stdlib":
		return checkRustPathStdlib(root, files)
	case "ts-path-stdlib":
		return checkTSPathStdlib(root, files)
	case "no-manual-path-concat":
		return checkNoManualPathConcat(root, files)
	case "no-unfinished-stub":
		return checkNoUnfinishedStub(root, files)
	case "rust-sccache-probe":
		return checkRustSccacheProbe(root, out)
	}
	if isTSRule(name) {
		return checkTS(name, root, files)
	}
	return nil, fmt.Errorf("未知规则名 %q（合法规则见 exdevai rules list）", name)
}

// hasDirSegment 报告 POSIX 相对路径是否含名为 dir 的目录段（任意层级）。
func hasDirSegment(rel, dir string) bool {
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		if seg == dir {
			return true
		}
	}
	return false
}

// extOf 返回小写扩展名：规则的扩展名匹配不区分大小写。
func extOf(rel string) string { return strings.ToLower(path.Ext(rel)) }

// readTrackedText 读取已跟踪文件的文本内容；文件在工作区缺失、不是普通文件或超过大小上限时返回 ok=false。
func readTrackedText(abs string) (data string, ok bool, err error) {
	f, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxTextBytes {
		return "", false, nil
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}

// lineFindings 逐行查找 needles 中任一字面量，跳过含 marker 的行；每行至多报一次。
func lineFindings(rel, data string, needles []string, marker, message string) []Finding {
	var out []Finding
	for i, line := range strings.Split(data, "\n") {
		if strings.Contains(line, marker) {
			continue
		}
		for _, n := range needles {
			if strings.Contains(line, n) {
				out = append(out, Finding{File: rel, Line: i + 1, Message: message})
				break
			}
		}
	}
	return out
}

// ---- git-lf ----

var eolLFRe = regexp.MustCompile(`(?:^|\s)eol\s*=\s*lf(?:\s|$)`)

// checkGitLF 要求仓库根存在 .gitattributes 且含非注释的 eol=lf 声明。
// 取工作区文件而非已跟踪清单：首次提交前 .gitattributes 尚未入库，不应把用户堵在第一个提交上。
func checkGitLF(root string) ([]Finding, error) {
	data, err := os.ReadFile(filepath.Join(root, ".gitattributes"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return []Finding{{File: ".gitattributes", Message: "仓库根缺少 .gitattributes（请加入 `* text=auto eol=lf`，或执行 exdevai init）"}}, nil
	case err != nil:
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if eolLFRe.MatchString(line) {
			return nil, nil
		}
	}
	return []Finding{{File: ".gitattributes", Message: "缺少非注释的 eol=lf 声明（请加入 `* text=auto eol=lf`）"}}, nil
}

// ---- no-tracked-bin ----

const (
	peHeaderLen = 0x40    // DOS 头长度，覆盖 e_lfanew 字段（0x3C..0x3F）
	maxPEOffset = 1 << 20 // PE 签名偏移的查找上限，避免对任意大文件做远距离读取
)

// machOKinds 是 Mach-O 魔数；Universal 的 CAFEBABE 与 Java class 文件魔数相同，二者都不该入库。
var machOKinds = []struct {
	magic string
	kind  string
}{
	{"\xfe\xed\xfa\xce", "Mach-O 32-bit"},
	{"\xce\xfa\xed\xfe", "Mach-O 32-bit"},
	{"\xfe\xed\xfa\xcf", "Mach-O 64-bit"},
	{"\xcf\xfa\xed\xfe", "Mach-O 64-bit"},
	{"\xca\xfe\xba\xbe", "Mach-O Universal / Java class"},
}

// checkTrackedBin 检查已跟踪文件的头部魔数：Mach-O、ELF，或 MZ 头且扩展名为 .exe/.dll / 含有效 PE 签名。
func checkTrackedBin(root string, files []string) ([]Finding, error) {
	var out []Finding
	for _, rel := range files {
		kind, err := binaryKind(filepath.Join(root, filepath.FromSlash(rel)), extOf(rel))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if kind != "" {
			out = append(out, Finding{File: rel, Message: "已跟踪的编译二进制（" + kind + "）；请加入 .gitignore 并执行 git rm --cached"})
		}
	}
	return out, nil
}

// binaryKind 返回文件头部命中的二进制类型；不是可识别的二进制时返回空串。
func binaryKind(abs, ext string) (string, error) {
	f, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	head := make([]byte, peHeaderLen)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	for _, m := range machOKinds {
		if bytes.HasPrefix(head, []byte(m.magic)) {
			return m.kind, nil
		}
	}
	if bytes.HasPrefix(head, []byte("\x7fELF")) {
		return "ELF", nil
	}
	if !bytes.HasPrefix(head, []byte("MZ")) {
		return "", nil
	}
	if ext == ".exe" || ext == ".dll" {
		return "Windows PE（MZ 头）", nil
	}
	if len(head) < peHeaderLen {
		return "", nil
	}
	offset := int64(binary.LittleEndian.Uint32(head[0x3c:peHeaderLen]))
	if offset <= 0 || offset >= maxPEOffset || offset+4 > info.Size() {
		return "", nil
	}
	sig := make([]byte, 4)
	if _, err := f.ReadAt(sig, offset); err != nil {
		return "", nil
	}
	if string(sig) == "PE\x00\x00" {
		return "Windows PE", nil
	}
	return "", nil
}

// ---- py-utf8 ----

const pyAllowMarker = "exdevai:allow-utf8"

// checkPyUTF8 要求 .py 中的内建 open(...)（含 io.open）显式传 encoding=；
// 二进制模式实参与行内含 exdevai:allow-utf8 的行豁免。
func checkPyUTF8(root string, files []string) ([]Finding, error) {
	const message = `open(...) 未显式指定 encoding=（Windows 默认 GBK，跨平台读写文本必崩）；` +
		`文本模式请加 encoding="utf-8"，二进制请写明 "rb"/"wb"，确属例外请在行内标注 exdevai:allow-utf8`
	var out []Finding
	for _, rel := range files {
		if extOf(rel) != ".py" {
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		for _, line := range pyOpenLines(data) {
			out = append(out, Finding{File: rel, Line: line, Message: message})
		}
	}
	return out, nil
}

// ---- no-tmp-hardcode ----

// tmpHardcodeExts 是 no-tmp-hardcode 扫描的代码与脚本扩展名。
var tmpHardcodeExts = map[string]bool{
	".go": true, ".py": true, ".ts": true, ".mts": true, ".js": true, ".mjs": true, ".rs": true, ".sh": true, ".swift": true,
}

// tmpNeedles 是被禁止硬编码的系统临时目录前缀（检测器自身的模式串，以行内标记豁免）。
var tmpNeedles = []string{"/tmp/", "/private/tmp/"} // exdevai:allow-tmp

// checkTmpHardcode 禁止在非测试的代码与脚本里硬编码系统临时目录路径：排除 *_test.go、*.test.ts
// 与任意层级的 tests/ 目录，行内含 exdevai:allow-tmp 的行豁免。注释与字符串同样计入：规则不做语法分析，边界简单可预期。
func checkTmpHardcode(root string, files []string) ([]Finding, error) {
	const message = "硬编码了系统临时目录；临时文件请放仓库内已忽略的 dev_temp/，确属必要请在行内标注 exdevai:allow-tmp"
	var out []Finding
	for _, rel := range files {
		if name := path.Base(rel); !tmpHardcodeExts[extOf(rel)] ||
			strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".test.ts") || hasDirSegment(rel, "tests") {
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		out = append(out, lineFindings(rel, data, tmpNeedles, "exdevai:allow-tmp", message)...)
	}
	return out, nil
}

// ---- rust-no-unwrap ----

var cfgTestRe = regexp.MustCompile(`#\[\s*cfg\s*\(\s*test\s*\)\s*\]`)

// checkRustUnwrap 禁止在非测试 Rust 源码里调用 .unwrap()：排除 tests/、benches/、examples/、*_test.rs，
// 以及文件内 #[cfg(test)] 所在行之后的部分；行内含 exdevai:allow-unwrap 的行豁免。
func checkRustUnwrap(root string, files []string) ([]Finding, error) {
	const message = ".unwrap() 失败即 panic；请改用 ?、unwrap_or(_else) / expect 并处理错误，确属必要请在行内标注 exdevai:allow-unwrap"
	var out []Finding
	for _, rel := range files {
		if extOf(rel) != ".rs" || strings.HasSuffix(path.Base(rel), "_test.rs") ||
			hasDirSegment(rel, "tests") || hasDirSegment(rel, "benches") || hasDirSegment(rel, "examples") {
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		for i, line := range strings.Split(data, "\n") {
			if cfgTestRe.MatchString(line) {
				break // 测试模块及其后的内容不再扫描
			}
			if strings.Contains(line, "exdevai:allow-unwrap") {
				continue
			}
			if strings.Contains(line, ".unwrap()") {
				out = append(out, Finding{File: rel, Line: i + 1, Message: message})
			}
		}
	}
	return out, nil
}
