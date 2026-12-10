package rules

import "strings"

// pyOpenLines 返回 Python 源码中缺少 encoding= 的非二进制文本模式 open(...) 调用所在行号（升序，同一行只报一次）。
//
// 采用逐字符的轻量词法分析，不构建语法树：
//   - 注释与字符串字面量（含三引号与 r/b/f/u 前缀）里的 open( 一律跳过；
//   - 只认内建 open(...) 与其别名 io.open(...)；对象方法调用（f.open、zipfile.open、webbrowser.open 等）不检查；
//   - 实参解析跨行；模式只认第二个位置实参与 mode= 关键字实参里的字符串字面量，含字母 b 即视为二进制模式；
//   - encoding 必须是 open 自身的关键字实参（嵌套调用里的 encoding= 不算）。
func pyOpenLines(src string) []int {
	var lines []int
	line := 1
	i := 0
	advance := func(end int) { line += strings.Count(src[i:end], "\n"); i = end }
	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == '#':
			advance(skipToEOL(src, i))
		case c == '"' || c == '\'':
			advance(skipPyString(src, i))
		case isIdentByte(c):
			start, startLine := i, line
			for i < len(src) && isIdentByte(src[i]) {
				i++
			}
			word := src[start:i]
			if i < len(src) && (src[i] == '"' || src[i] == '\'') && isPyStringPrefix(word) {
				advance(skipPyString(src, i))
				continue
			}
			if word != "open" || !isBuiltinOpen(src, start) {
				continue
			}
			j := i
			for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
				j++
			}
			if j >= len(src) || src[j] != '(' {
				continue
			}
			call, end := scanPyCall(src, j)
			if call.needsEncoding() && !lineHasMarker(src, start, pyAllowMarker) {
				lines = append(lines, startLine)
			}
			advance(end)
		default:
			i++
		}
	}
	return lines
}

func isIdentByte(c byte) bool {
	return c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// skipToEOL 返回从 i（指向 #）开始的行注释之后的换行符下标；没有换行时返回 len(src)。
func skipToEOL(src string, i int) int {
	if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
		return i + j
	}
	return len(src)
}

// skipPyString 跳过从 i（指向引号）开始的字符串字面量，返回其结束后的下标。
// 三引号字符串可跨行；未闭合的单行字符串在行尾结束，把换行留给调用方计行。
func skipPyString(src string, i int) int {
	q := src[i]
	if i+2 < len(src) && src[i+1] == q && src[i+2] == q {
		if j := strings.Index(src[i+3:], src[i:i+3]); j >= 0 {
			return i + 3 + j + 3
		}
		return len(src)
	}
	i++
	for i < len(src) {
		switch src[i] {
		case '\\':
			i += 2
			continue
		case q:
			return i + 1
		case '\n':
			return i
		}
		i++
	}
	return len(src)
}

// isPyStringPrefix 报告标识符是否是 Python 字符串前缀（r / b / f / u 的不重复组合，不区分大小写）。
func isPyStringPrefix(word string) bool {
	if word == "" || len(word) > 3 {
		return false
	}
	seen := map[rune]bool{}
	for _, r := range strings.ToLower(word) {
		if !strings.ContainsRune("rbfu", r) || seen[r] {
			return false
		}
		seen[r] = true
	}
	return true
}

// isBuiltinOpen 报告位于 start 的 open 标识符是否是内建函数调用：
// 排除对象方法调用（仅 io.open 视为内建别名）与函数定义（def open(...)）。
func isBuiltinOpen(src string, start int) bool {
	j := start - 1
	for j >= 0 && (src[j] == ' ' || src[j] == '\t' || src[j] == '\\') {
		j--
	}
	if j >= 0 && src[j] == '.' {
		k := j - 1
		for k >= 0 && isIdentByte(src[k]) {
			k--
		}
		return src[k+1:j] == "io"
	}
	k := j
	for k >= 0 && isIdentByte(src[k]) {
		k--
	}
	return src[k+1:j+1] != "def"
}

// pyCall 是一次 open(...) 实参的解析结果。
type pyCall struct {
	sawArg      bool // 括号内出现过任何实参记号
	hasEncoding bool // open 自身的 encoding= 关键字实参
	binaryMode  bool // 第二个位置实参或 mode= 实参是含字母 b 的模式字符串
}

// needsEncoding 报告这次调用是否应报缺少 encoding=（空参数表 open() 不是有效的文件打开，不报）。
func (c pyCall) needsEncoding() bool { return c.sawArg && !c.hasEncoding && !c.binaryMode }

// scanPyCall 从左括号 i 开始解析实参直到配对的右括号，返回解析结果与右括号之后的下标。
func scanPyCall(src string, i int) (pyCall, int) {
	var call pyCall
	depth := 0
	argIndex := 0                 // 顶层位置实参的序号（从 0 起）
	wantMode := false             // 顶层刚出现 mode=，其后的字符串字面量是模式实参
	noteString := func(end int) { // 处理位于 i 的字符串字面量
		if depth != 1 {
			return
		}
		if (wantMode || argIndex == 1) && strings.ContainsRune(pyStringText(src, i, end), 'b') {
			call.binaryMode = true
		}
		wantMode = false
	}
	for i < len(src) {
		c := src[i]
		switch {
		case c == '(' || c == '[' || c == '{':
			depth++
			call.sawArg = call.sawArg || depth > 1
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			i++
			if depth <= 0 {
				return call, i
			}
		case c == ',' && depth == 1:
			argIndex++
			wantMode = false
			i++
		case c == '#':
			i = skipToEOL(src, i)
		case c == '"' || c == '\'':
			end := skipPyString(src, i)
			call.sawArg = call.sawArg || depth == 1
			noteString(end)
			i = end
		case isIdentByte(c):
			start := i
			for i < len(src) && isIdentByte(src[i]) {
				i++
			}
			word := src[start:i]
			if i < len(src) && (src[i] == '"' || src[i] == '\'') && isPyStringPrefix(word) {
				end := skipPyString(src, i)
				call.sawArg = call.sawArg || depth == 1
				noteString(end)
				i = end
				continue
			}
			if depth != 1 {
				continue
			}
			call.sawArg = true
			if word != "encoding" && word != "mode" {
				continue
			}
			j := i
			for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
				j++
			}
			if j < len(src) && src[j] == '=' && !(j+1 < len(src) && src[j+1] == '=') {
				if word == "encoding" {
					call.hasEncoding = true
				} else {
					wantMode = true
				}
			}
		case c == '\\':
			i += 2
		default:
			if depth == 1 && !isPySpace(c) {
				call.sawArg = true
			}
			i++
		}
	}
	return call, len(src)
}

func isPySpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// pyStringText 返回从引号 i 开始、end 结束的字符串字面量的原文内容（不含引号）。
func pyStringText(src string, i, end int) string {
	if i+2 < len(src) && src[i+1] == src[i] && src[i+2] == src[i] { // 三引号
		if end >= i+6 {
			return src[i+3 : end-3]
		}
		return ""
	}
	if end >= i+2 {
		return src[i+1 : end-1]
	}
	return ""
}

// lineHasMarker 报告 src 中位于 pos 的那一行是否含 marker。
func lineHasMarker(src string, pos int, marker string) bool {
	start := strings.LastIndexByte(src[:pos], '\n') + 1
	end := strings.IndexByte(src[pos:], '\n')
	if end < 0 {
		end = len(src)
	} else {
		end += pos
	}
	return strings.Contains(src[start:end], marker)
}
