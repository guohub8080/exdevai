package rules

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// StubAllowMarker 是未实现代码占位（no-unfinished-stub / handoff doctor STUB_IN_DIFF）的行内豁免标记。
const StubAllowMarker = "exdevai:allow-stub"

var (
	rustStubRe  = regexp.MustCompile(`\b(todo|unimplemented)\s*!\s*\(`)
	pyStubRe    = regexp.MustCompile(`\braise\s+NotImplementedError\b`)
	goPanicRe   = regexp.MustCompile(`\bpanic\s*\(\s*$`)
	tsThrowRe   = regexp.MustCompile(`\bthrow\s+(?:new\s+)?(?:Error|TypeError|RangeError|SyntaxError)\s*\(\s*$`)
	stubMsgRe   = regexp.MustCompile(`(?i)^\s*(?:todo\b|fixme\b|wip\b|stub\b|not\s+(?:yet\s+)?implemented\b|unimplemented\b|未实现|待实现|待完成)`)
	stubSkipDir = map[string]bool{
		"tests": true, "test": true, "__tests__": true,
		"benches": true, "examples": true, "testdata": true,
	}
)

// IsStubTestFile 报告 POSIX 相对路径是否属于测试/基准/示例文件（不参与未实现占位拦截，避免测试夹具误报）。
func IsStubTestFile(rel string) bool {
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		if stubSkipDir[seg] {
			return true
		}
	}
	base := strings.ToLower(path.Base(rel))
	if strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "_test.rs") ||
		strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") ||
		strings.HasSuffix(base, "_test.py") {
		return true
	}
	for _, suffix := range []string{
		".test.ts", ".test.tsx", ".spec.ts", ".spec.tsx",
		".test.js", ".test.jsx", ".spec.js", ".spec.jsx",
		".test.mts", ".spec.mts", ".test.mjs", ".spec.mjs",
		".test.cts", ".spec.cts", ".test.cjs", ".spec.cjs",
	} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

// isStubTargetExt 报告扩展名是否支持未实现占位扫描。
func isStubTargetExt(ext string) bool {
	switch ext {
	case ".rs", ".go", ".py", ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return true
	}
	return false
}

// MatchStubLine 检查单行代码是否命中未实现占位模式（跳过注释、字符串内的伪代码与含 exdevai:allow-stub 的行）。
// 供 handoff doctor 扫描 diff 新增行与 no-unfinished-stub 内置规则共用。
func MatchStubLine(ext, line string) (reason string, ok bool) {
	ext = strings.ToLower(ext)
	if !isStubTargetExt(ext) || strings.Contains(line, StubAllowMarker) {
		return "", false
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", false
	}
	if ext == ".py" {
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, `"""`) || strings.HasPrefix(trimmed, `'''`) {
			return "", false
		}
		code, _ := stripPyLine(line, 0)
		if pyStubRe.MatchString(code) {
			return "raise NotImplementedError", true
		}
		return "", false
	}
	// C 系语言单行（用于 diff 扫描时跳过明显的块注释续行）
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
		return "", false
	}
	reason, matched, _ := scanCLikeStubLine(ext, line, false)
	return reason, matched
}

// checkNoUnfinishedStub 是内置规则 no-unfinished-stub 的入口：扫描已跟踪的非测试源码文件。
func checkNoUnfinishedStub(root string, files []string) ([]Finding, error) {
	var out []Finding
	for _, rel := range files {
		ext := extOf(rel)
		if !isStubTargetExt(ext) || IsStubTestFile(rel) {
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		out = append(out, scanStubFile(rel, ext, data)...)
	}
	return out, nil
}

// scanStubFile 带跨行块注释 / Python 三引号状态扫描单个源码文件。
func scanStubFile(rel, ext, data string) []Finding {
	var out []Finding
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	if ext == ".py" {
		tripleQuote := byte(0) // 0: 不在多行三引号中；'"' 或 '\'' 表示正在该三引号内
		for i, line := range lines {
			code, nextQuote := stripPyLine(line, tripleQuote)
			tripleQuote = nextQuote
			if strings.Contains(line, StubAllowMarker) {
				continue
			}
			if pyStubRe.MatchString(code) {
				out = append(out, Finding{
					File:    rel,
					Line:    i + 1,
					Message: stubMessage("raise NotImplementedError"),
				})
			}
		}
		return out
	}

	inBlock := false
	for i, line := range lines {
		if ext == ".rs" && !inBlock && cfgTestRe.MatchString(line) {
			break // 与 rust-no-unwrap 对齐：#[cfg(test)] 之后的单测模块不扫描
		}
		reason, matched, nextBlock := scanCLikeStubLine(ext, line, inBlock)
		inBlock = nextBlock
		if matched && !strings.Contains(line, StubAllowMarker) {
			out = append(out, Finding{
				File:    rel,
				Line:    i + 1,
				Message: stubMessage(reason),
			})
		}
	}
	return out
}

func stubMessage(reason string) string {
	return fmt.Sprintf("检测到未实现代码占位（%s）；请补齐实现后再提交，确属有意占位请在行内标注 %s", reason, StubAllowMarker)
}

// scanCLikeStubLine 扫描一行 Go / Rust / TS / JS 代码：追踪 /* ... */ 块注释与字符串字面量，
// 防止注释或普通字符串内出现 todo!() / panic("TODO") / throw new Error("TODO") 时误报。
func scanCLikeStubLine(ext, line string, inBlock bool) (reason string, matched bool, nextBlock bool) {
	var codeOnly strings.Builder
	codeOnly.Grow(len(line))

	for i := 0; i < len(line); {
		if inBlock {
			if i+1 < len(line) && line[i] == '*' && line[i+1] == '/' {
				inBlock = false
				i += 2
				codeOnly.WriteByte(' ')
				continue
			}
			i++
			continue
		}
		// 行注释
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '/' {
			break
		}
		// 块注释开始
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '*' {
			inBlock = true
			i += 2
			continue
		}
		// 字符串字面量
		ch := line[i]
		isStrStart := ch == '"' || (ch == '`' && ext != ".rs") || (ch == '\'' && ext != ".rs" && ext != ".go")
		// Rust 原始字符串 r#"..."# / r"..."
		if ext == ".rs" && ch == 'r' && (i == 0 || !isIdentByte(line[i-1])) {
			if end, ok := skipRustRawString(line, i); ok {
				codeOnly.WriteString(`""`)
				i = end
				continue
			}
		}
		if isStrStart {
			lit, end := consumeStringLiteral(line, i, ch)
			if !matched {
				prefix := codeOnly.String()
				if ext == ".go" && goPanicRe.MatchString(prefix) && stubMsgRe.MatchString(lit) {
					reason = fmt.Sprintf("panic(%q)", trimPreview(lit, 32))
					matched = true
				} else if ext != ".go" && ext != ".rs" && tsThrowRe.MatchString(prefix) && stubMsgRe.MatchString(lit) {
					reason = fmt.Sprintf("throw Error(%q)", trimPreview(lit, 32))
					matched = true
				}
			}
			codeOnly.WriteString(`""`)
			i = end
			continue
		}
		// Go/Rust 字符字面量 'a' / '\''：仅跳过单字符，避免 Rust 生命周期 'a 被误当字符串
		if (ext == ".go" || ext == ".rs") && ch == '\'' {
			if end, ok := skipCharLiteral(line, i); ok {
				codeOnly.WriteString(`''`)
				i = end
				continue
			}
		}
		codeOnly.WriteByte(ch)
		i++
	}

	if !matched && ext == ".rs" {
		if m := rustStubRe.FindStringSubmatch(codeOnly.String()); m != nil {
			reason = m[1] + "!()"
			matched = true
		}
	}
	return reason, matched, inBlock
}

// consumeStringLiteral 从 line[start] 处的起始引号消费到闭合引号（或行尾），返回字面量内部文本与下一索引。
func consumeStringLiteral(line string, start int, quote byte) (string, int) {
	i := start + 1
	var b strings.Builder
	for i < len(line) {
		c := line[i]
		if c == '\\' && quote != '`' && i+1 < len(line) {
			b.WriteByte(line[i+1])
			i += 2
			continue
		}
		if c == quote {
			return b.String(), i + 1
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), i
}

// skipRustRawString 识别单行内的 Rust 原始字符串 r"..." / r#"..."#，返回结束下标。
func skipRustRawString(line string, start int) (int, bool) {
	j := start + 1
	hashes := 0
	for j < len(line) && line[j] == '#' {
		hashes++
		j++
	}
	if j >= len(line) || line[j] != '"' {
		return start, false
	}
	j++
	for j < len(line) {
		if line[j] == '"' {
			k := j + 1
			matched := 0
			for matched < hashes && k < len(line) && line[k] == '#' {
				matched++
				k++
			}
			if matched == hashes {
				return k, true
			}
		}
		j++
	}
	return len(line), true
}

func skipCharLiteral(line string, start int) (int, bool) {
	if start+2 < len(line) && line[start+1] == '\\' {
		for j := start + 3; j < len(line) && j <= start+8; j++ {
			if line[j] == '\'' {
				return j + 1, true
			}
		}
		return start, false
	}
	if start+2 < len(line) && line[start+2] == '\'' && line[start+1] != '\'' {
		return start + 3, true
	}
	return start, false
}

// stripPyLine 剥离 Python 行中的注释与字符串字面量，并追踪跨行三引号状态。
func stripPyLine(line string, triple byte) (code string, nextTriple byte) {
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		if triple != 0 {
			if line[i] == '\\' && i+1 < len(line) {
				i += 2
				continue
			}
			if i+2 < len(line) && line[i] == triple && line[i+1] == triple && line[i+2] == triple {
				triple = 0
				i += 3
				b.WriteString(`""`)
				continue
			}
			i++
			continue
		}
		c := line[i]
		if c == '#' {
			break
		}
		if (c == '"' || c == '\'') && i+2 < len(line) && line[i+1] == c && line[i+2] == c {
			triple = c
			i += 3
			continue
		}
		if c == '"' || c == '\'' {
			_, end := consumeStringLiteral(line, i, c)
			b.WriteString(`""`)
			i = end
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), triple
}

func trimPreview(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}
