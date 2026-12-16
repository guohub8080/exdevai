package rules

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 禁手拼宿主文件路径静态规则族：
//   - go-path-stdlib
//   - py-path-stdlib
//   - rust-path-stdlib
//   - ts-path-stdlib
//   - no-manual-path-concat（聚合规则，等价以上 4 条原子规则）
//
// 防误报原则：仅检查宿主文件系统 I/O 调用点的路径实参表达式，跳过注释、字符串内容与非路径参数，
// 统一支持行内注释 exdevai:allow-path 豁免。

const (
	pathAllowMarker = "exdevai:allow-path"

	goPathMsg   = "禁止向 Go 文件系统 I/O 直接传入手拼或多段字面量路径；请改用 filepath.Join（逻辑斜杠路径用 path.Join），确属例外请在行内标注 exdevai:allow-path"
	pyPathMsg   = "禁止向 Python 文件系统 I/O 手拼路径字符串；请改用 pathlib.Path（/ 运算符）或 os.path.join，确属例外请在行内标注 exdevai:allow-path"
	rustPathMsg = "禁止向 Rust 文件系统 I/O 手拼路径字符串；请改用 Path::new(...).join(...) 或 PathBuf，确属例外请在行内标注 exdevai:allow-path"
	tsPathMsg   = "禁止向 TS/JS 文件系统 I/O 手拼路径字符串；请改用 path.join 或 path.resolve，确属例外请在行内标注 exdevai:allow-path"
)

func checkGoPathStdlib(root string, files []string) ([]Finding, error) {
	return checkPathFamily(root, files, true, false, false, false)
}

func checkPyPathStdlib(root string, files []string) ([]Finding, error) {
	return checkPathFamily(root, files, false, true, false, false)
}

func checkRustPathStdlib(root string, files []string) ([]Finding, error) {
	return checkPathFamily(root, files, false, false, true, false)
}

func checkTSPathStdlib(root string, files []string) ([]Finding, error) {
	return checkPathFamily(root, files, false, false, false, true)
}

func checkNoManualPathConcat(root string, files []string) ([]Finding, error) {
	return checkPathFamily(root, files, true, true, true, true)
}

func checkPathFamily(root string, files []string, checkGo, checkPy, checkRust, checkTS bool) ([]Finding, error) {
	var out []Finding
	for _, rel := range files {
		ext := extOf(rel)
		var mode byte
		switch {
		case checkGo && ext == ".go":
			mode = 'g'
		case checkPy && ext == ".py":
			mode = 'p'
		case checkRust && ext == ".rs":
			mode = 'r'
		case checkTS && tsExts[ext]:
			mode = 't'
		default:
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		switch mode {
		case 'g':
			out = append(out, scanGoPathStdlib(rel, data)...)
		case 'p':
			out = append(out, scanPyPathStdlib(rel, data)...)
		case 'r':
			out = append(out, scanRustPathStdlib(rel, data)...)
		case 't':
			out = append(out, scanTSPathStdlib(rel, data)...)
		}
	}
	return out, nil
}

// linesHaveMarker 报告 1-based 行区间 [from, to] 内任一行是否包含 marker。
func linesHaveMarker(lines []string, from, to int, marker string) bool {
	if from < 1 {
		from = 1
	}
	if to > len(lines) {
		to = len(lines)
	}
	for ln := from; ln <= to; ln++ {
		if strings.Contains(lines[ln-1], marker) {
			return true
		}
	}
	return false
}

// byteSpanHasMarker 报告 src 中覆盖字节偏移 [start, end] 的全部源码行是否含 marker。
func byteSpanHasMarker(src string, start, end int, marker string) bool {
	if start < 0 {
		start = 0
	}
	if start > len(src) {
		start = len(src)
	}
	if end < start {
		end = start
	}
	if end > len(src) {
		end = len(src)
	}
	lineStart := strings.LastIndexByte(src[:start], '\n') + 1
	lineEnd := strings.IndexByte(src[end:], '\n')
	if lineEnd < 0 {
		lineEnd = len(src)
	} else {
		lineEnd += end
	}
	return strings.Contains(src[lineStart:lineEnd], marker)
}

// ---- Go: go-path-stdlib ----

var (
	goOSPathFuncs = map[string]bool{
		"Open": true, "OpenFile": true, "ReadFile": true, "WriteFile": true,
		"Create": true, "Stat": true, "Lstat": true, "ReadDir": true,
		"Mkdir": true, "MkdirAll": true, "Remove": true, "RemoveAll": true, "Chdir": true,
	}
	goFilepathWalkFuncs = map[string]bool{
		"Walk": true, "WalkDir": true,
	}
)

func scanGoPathStdlib(rel, data string) []Finding {
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, rel, data, parser.ParseComments)
	if file == nil {
		return nil
	}
	osPkgs := map[string]bool{"os": true}
	filepathPkgs := map[string]bool{"filepath": true}
	pathPkgs := map[string]bool{"path": true}
	fmtPkgs := map[string]bool{"fmt": true}

	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		alias := ""
		if imp.Name != nil {
			alias = imp.Name.Name
		} else {
			alias = importPath
			if i := strings.LastIndexByte(alias, '/'); i >= 0 {
				alias = alias[i+1:]
			}
		}
		if alias == "." || alias == "_" || alias == "" {
			continue
		}
		// 若其他非标准库包占用了默认包名，避免误报。
		if alias == "os" && importPath != "os" {
			delete(osPkgs, "os")
		}
		if alias == "filepath" && importPath != "path/filepath" {
			delete(filepathPkgs, "filepath")
		}
		if alias == "path" && importPath != "path" {
			delete(pathPkgs, "path")
		}
		if alias == "fmt" && importPath != "fmt" {
			delete(fmtPkgs, "fmt")
		}
		switch importPath {
		case "os":
			osPkgs[alias] = true
		case "path/filepath":
			filepathPkgs[alias] = true
		case "path":
			pathPkgs[alias] = true
		case "fmt":
			fmtPkgs[alias] = true
		}
	}

	rawLines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	var out []Finding
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkgIdent, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		isTarget := (osPkgs[pkgIdent.Name] && goOSPathFuncs[sel.Sel.Name]) ||
			(filepathPkgs[pkgIdent.Name] && goFilepathWalkFuncs[sel.Sel.Name])
		if !isTarget {
			return true
		}
		arg := unwrapGoParens(call.Args[0])
		if isGoJoinCall(arg, filepathPkgs, pathPkgs) {
			return true
		}
		if !goPathArgViolates(arg, fmtPkgs) {
			return true
		}
		startLine := fset.Position(call.Pos()).Line
		endLine := fset.Position(arg.End()).Line
		if callEnd := fset.Position(call.End()).Line; callEnd == startLine || callEnd == endLine {
			endLine = callEnd
		}
		if linesHaveMarker(rawLines, startLine, endLine, pathAllowMarker) {
			return true
		}
		out = append(out, Finding{File: rel, Line: startLine, Message: goPathMsg})
		return true
	})
	return out
}

func unwrapGoParens(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func isGoJoinCall(expr ast.Expr, filepathPkgs, pathPkgs map[string]bool) bool {
	call, ok := unwrapGoParens(expr).(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Join" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	return filepathPkgs[pkg.Name] || pathPkgs[pkg.Name]
}

func goPathArgViolates(expr ast.Expr, fmtPkgs map[string]bool) bool {
	switch e := unwrapGoParens(expr).(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return false
		}
		s, err := strconv.Unquote(e.Value)
		if err != nil {
			return false
		}
		// 仅拦截多段路径字面量（允许单根 "/" 或单文件名 "README.md"）
		return strings.ContainsAny(s, `/\`) && strings.Trim(s, `/\`) != ""
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return false
		}
		return goAddChainHasSlash(e, fmtPkgs)
	case *ast.CallExpr:
		return isGoSprintfWithSlash(e, fmtPkgs)
	}
	return false
}

func goAddChainHasSlash(expr ast.Expr, fmtPkgs map[string]bool) bool {
	switch e := unwrapGoParens(expr).(type) {
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return goAddChainHasSlash(e.X, fmtPkgs) || goAddChainHasSlash(e.Y, fmtPkgs)
		}
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if s, err := strconv.Unquote(e.Value); err == nil {
				return strings.ContainsAny(s, `/\`)
			}
		}
	case *ast.CallExpr:
		return isGoSprintfWithSlash(e, fmtPkgs)
	}
	return false
}

func isGoSprintfWithSlash(call *ast.CallExpr, fmtPkgs map[string]bool) bool {
	if len(call.Args) == 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Sprintf" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || !fmtPkgs[pkg.Name] {
		return false
	}
	return goStringExprHasSlash(call.Args[0])
}

func goStringExprHasSlash(expr ast.Expr) bool {
	switch e := unwrapGoParens(expr).(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if s, err := strconv.Unquote(e.Value); err == nil {
				return strings.ContainsAny(s, `/\`)
			}
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return goStringExprHasSlash(e.X) || goStringExprHasSlash(e.Y)
		}
	}
	return false
}

// ---- Python: py-path-stdlib ----

var pyOSPathFuncs = map[string]bool{
	"listdir": true, "makedirs": true, "mkdir": true,
	"remove": true, "unlink": true, "stat": true,
}

func scanPyPathStdlib(rel, src string) []Finding {
	var out []Finding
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
			isTarget := (word == "open" && isBuiltinOpen(src, start)) ||
				(pyOSPathFuncs[word] && isStandaloneOSMember(src, start))
			if !isTarget {
				continue
			}
			j := i
			for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
				j++
			}
			if j >= len(src) || src[j] != '(' {
				continue
			}
			argStart, argEnd, hasArg := pyFirstArgSpan(src, j)
			if !hasArg {
				continue
			}
			if pyPathArgViolates(src[argStart:argEnd]) && !byteSpanHasMarker(src, start, argEnd, pathAllowMarker) {
				out = append(out, Finding{File: rel, Line: startLine, Message: pyPathMsg})
			}
		default:
			i++
		}
	}
	return out
}

// isStandaloneOSMember 报告位于 start 的函数名是否紧跟在独立的 `os.` 之后（排除 myos.stat / foo.os.stat）。
func isStandaloneOSMember(src string, start int) bool {
	j := start - 1
	for j >= 0 && (src[j] == ' ' || src[j] == '\t' || src[j] == '\\') {
		j--
	}
	if j < 0 || src[j] != '.' {
		return false
	}
	endOS := j - 1
	for endOS >= 0 && (src[endOS] == ' ' || src[endOS] == '\t') {
		endOS--
	}
	k := endOS
	for k >= 0 && isIdentByte(src[k]) {
		k--
	}
	if src[k+1:endOS+1] != "os" {
		return false
	}
	p := k
	for p >= 0 && (src[p] == ' ' || src[p] == '\t') {
		p--
	}
	return p < 0 || src[p] != '.'
}

// pyFirstArgSpan 从左括号 openIdx 起提取首参字节区间 [start, end)；空参数表返回 hasArg=false。
func pyFirstArgSpan(src string, openIdx int) (start, end int, hasArg bool) {
	depth := 0
	argStart := openIdx + 1
	for i := openIdx; i < len(src); {
		c := src[i]
		switch {
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			if depth <= 0 {
				s := strings.TrimSpace(src[argStart:i])
				return argStart, i, s != ""
			}
			i++
		case c == ',' && depth == 1:
			s := strings.TrimSpace(src[argStart:i])
			return argStart, i, s != ""
		case c == '#':
			i = skipToEOL(src, i)
		case c == '"' || c == '\'':
			i = skipPyString(src, i)
		case isIdentByte(c):
			s := i
			for i < len(src) && isIdentByte(src[i]) {
				i++
			}
			if i < len(src) && (src[i] == '"' || src[i] == '\'') && isPyStringPrefix(src[s:i]) {
				i = skipPyString(src, i)
			}
		case c == '\\':
			i += 2
		default:
			i++
		}
	}
	return argStart, len(src), strings.TrimSpace(src[argStart:]) != ""
}

type exprTokKind uint8

const (
	etIdent exprTokKind = iota
	etString
	etTemplate
	etGroup
	etOp
)

type exprTok struct {
	kind   exprTokKind
	prefix string
	text   string
	raw    string
}

func pyPathArgViolates(argSrc string) bool {
	s := stripPyKwarg(strings.TrimSpace(argSrc))
	s = unwrapPyOuterParens(s)
	if s == "" {
		return false
	}
	toks := lexPyTopLevel(s)
	if len(toks) == 0 || isPyOSPathJoin(toks) {
		return false
	}
	hasPlus := false
	hasSlashStr := false
	for idx, tok := range toks {
		switch tok.kind {
		case etOp:
			if tok.text == "+" {
				hasPlus = true
			}
		case etString:
			isF := strings.ContainsAny(strings.ToLower(tok.prefix), "f")
			if isF && pyFStringHasPathSep(tok.prefix, tok.text) {
				return true
			}
			hasSep := pyStringHasPathSep(tok.prefix, tok.text)
			if hasSep {
				hasSlashStr = true
				// ".../...".format(...)
				if idx+3 < len(toks) &&
					toks[idx+1].kind == etOp && toks[idx+1].text == "." &&
					toks[idx+2].kind == etIdent && toks[idx+2].text == "format" &&
					toks[idx+3].kind == etGroup && strings.HasPrefix(toks[idx+3].raw, "(") {
					return true
				}
				// "%s/%s" % ...
				if idx+1 < len(toks) && toks[idx+1].kind == etOp && toks[idx+1].text == "%" {
					return true
				}
			}
		}
	}
	return hasPlus && hasSlashStr
}

func stripPyKwarg(s string) string {
	i := 0
	for i < len(s) && isIdentByte(s[i]) {
		i++
	}
	if i == 0 {
		return s
	}
	name := s[:i]
	if name != "file" && name != "path" {
		return s
	}
	j := i
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j < len(s) && s[j] == '=' && (j+1 >= len(s) || s[j+1] != '=') {
		return strings.TrimSpace(s[j+1:])
	}
	return s
}

func unwrapPyOuterParens(s string) string {
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth := 0
		wrapsAll := true
		for i := 0; i < len(s); {
			c := s[i]
			switch {
			case c == '#':
				i = skipToEOL(s, i)
			case c == '"' || c == '\'':
				i = skipPyString(s, i)
			case isIdentByte(c):
				st := i
				for i < len(s) && isIdentByte(s[i]) {
					i++
				}
				if i < len(s) && (s[i] == '"' || s[i] == '\'') && isPyStringPrefix(s[st:i]) {
					i = skipPyString(s, i)
				}
			case c == '(' || c == '[' || c == '{':
				depth++
				i++
			case c == ')' || c == ']' || c == '}':
				depth--
				if depth == 0 && i < len(s)-1 {
					wrapsAll = false
				}
				i++
			default:
				i++
			}
		}
		if !wrapsAll || depth != 0 {
			break
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func lexPyTopLevel(s string) []exprTok {
	var toks []exprTok
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case isPySpace(c) || c == '\\':
			i++
		case c == '#':
			i = skipToEOL(s, i)
		case c == '"' || c == '\'':
			end := skipPyString(s, i)
			toks = append(toks, exprTok{kind: etString, text: pyStringText(s, i, end), raw: s[i:end]})
			i = end
		case isIdentByte(c):
			st := i
			for i < len(s) && isIdentByte(s[i]) {
				i++
			}
			word := s[st:i]
			if i < len(s) && (s[i] == '"' || s[i] == '\'') && isPyStringPrefix(word) {
				end := skipPyString(s, i)
				toks = append(toks, exprTok{kind: etString, prefix: word, text: pyStringText(s, i, end), raw: s[st:end]})
				i = end
				continue
			}
			toks = append(toks, exprTok{kind: etIdent, text: word, raw: word})
		case c == '(' || c == '[' || c == '{':
			end := skipPyGroup(s, i)
			toks = append(toks, exprTok{kind: etGroup, raw: s[i:end]})
			i = end
		default:
			toks = append(toks, exprTok{kind: etOp, text: string(c), raw: string(c)})
			i++
		}
	}
	return toks
}

func skipPyGroup(s string, start int) int {
	depth := 0
	for i := start; i < len(s); {
		c := s[i]
		switch {
		case c == '#':
			i = skipToEOL(s, i)
		case c == '"' || c == '\'':
			i = skipPyString(s, i)
		case isIdentByte(c):
			st := i
			for i < len(s) && isIdentByte(s[i]) {
				i++
			}
			if i < len(s) && (s[i] == '"' || s[i] == '\'') && isPyStringPrefix(s[st:i]) {
				i = skipPyString(s, i)
			}
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			i++
			if depth <= 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(s)
}

func isPyOSPathJoin(toks []exprTok) bool {
	if len(toks) != 6 {
		return false
	}
	return toks[0].kind == etIdent && toks[0].text == "os" &&
		toks[1].kind == etOp && toks[1].text == "." &&
		toks[2].kind == etIdent && toks[2].text == "path" &&
		toks[3].kind == etOp && toks[3].text == "." &&
		toks[4].kind == etIdent && toks[4].text == "join" &&
		toks[5].kind == etGroup && strings.HasPrefix(toks[5].raw, "(")
}

func pyStringHasPathSep(prefix, text string) bool {
	if strings.ContainsRune(text, '/') {
		return true
	}
	if strings.ContainsAny(strings.ToLower(prefix), "r") {
		return strings.ContainsRune(text, '\\')
	}
	return escapedStringHasBackslash(text)
}

// escapedStringHasBackslash 报告非原始字符串字面量正文是否含转义反斜杠 \\（排除 \n / \t / \" 等普通转义）。
func escapedStringHasBackslash(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' {
			continue
		}
		if i+1 >= len(text) {
			return false
		}
		if text[i+1] == '\\' {
			return true
		}
		i++ // 跳过普通转义字符
	}
	return false
}

// pyFStringHasPathSep 报告 Python f-string 是否同时含 {expr} 插值与位于插值之外的 / 或 \。
func pyFStringHasPathSep(prefix, text string) bool {
	isRaw := strings.ContainsAny(strings.ToLower(prefix), "r")
	hasInterp := false
	hasSep := false
	for i := 0; i < len(text); {
		c := text[i]
		if c == '{' {
			if i+1 < len(text) && text[i+1] == '{' {
				i += 2
				continue
			}
			hasInterp = true
			depth := 1
			i++
			for i < len(text) && depth > 0 {
				switch text[i] {
				case '\'', '"':
					i = skipPyString(text, i)
				case '{':
					depth++
					i++
				case '}':
					depth--
					i++
				default:
					i++
				}
			}
			continue
		}
		if c == '}' && i+1 < len(text) && text[i+1] == '}' {
			i += 2
			continue
		}
		if c == '/' {
			hasSep = true
			i++
			continue
		}
		if c == '\\' {
			if isRaw {
				hasSep = true
				i++
				continue
			}
			if i+1 < len(text) {
				if text[i+1] == '\\' {
					hasSep = true
				}
				i += 2
				continue
			}
		}
		i++
	}
	return hasInterp && hasSep
}

// ---- Rust: rust-path-stdlib ----

var (
	rustFSPathFuncs = map[string]bool{
		"read": true, "read_to_string": true, "write": true, "read_dir": true,
		"create_dir": true, "create_dir_all": true, "remove_file": true,
		"remove_dir_all": true, "metadata": true,
	}
	rustFilePathFuncs = map[string]bool{
		"open": true, "create": true,
	}
)

func scanRustPathStdlib(rel, src string) []Finding {
	var out []Finding
	line := 1
	i := 0
	advance := func(end int) { line += strings.Count(src[i:end], "\n"); i = end }

	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			advance(skipToEOL(src, i))
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			advance(skipRustBlockComment(src, i))
		case c == '"':
			advance(skipRustString(src, i))
		case c == '\'':
			advance(skipRustCharOrLifetime(src, i))
		case isRustIdentStart(c):
			if end, ok := trySkipRustRawString(src, i); ok {
				advance(end)
				continue
			}
			start, startLine := i, line
			for i < len(src) && isRustIdentPart(src[i]) {
				i++
			}
			word := src[start:i]
			if word != "fs" && word != "File" {
				continue
			}
			// 匹配 :: <fn> (
			j := skipRustSpaceAndComments(src, i)
			if j+1 >= len(src) || src[j] != ':' || src[j+1] != ':' {
				continue
			}
			j = skipRustSpaceAndComments(src, j+2)
			fnStart := j
			for j < len(src) && isRustIdentPart(src[j]) {
				j++
			}
			fnName := src[fnStart:j]
			if (word == "fs" && !rustFSPathFuncs[fnName]) || (word == "File" && !rustFilePathFuncs[fnName]) {
				continue
			}
			j = skipRustSpaceAndComments(src, j)
			if j >= len(src) || src[j] != '(' {
				continue
			}
			argStart, argEnd, hasArg := rustFirstArgSpan(src, j)
			if !hasArg {
				continue
			}
			if rustPathArgViolates(src[argStart:argEnd]) && !byteSpanHasMarker(src, start, argEnd, pathAllowMarker) {
				out = append(out, Finding{File: rel, Line: startLine, Message: rustPathMsg})
			}
		default:
			i++
		}
	}
	return out
}

func isRustIdentStart(c byte) bool { return c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
func isRustIdentPart(c byte) bool  { return isRustIdentStart(c) || '0' <= c && c <= '9' }

func skipRustBlockComment(src string, start int) int {
	depth := 0
	for i := start; i < len(src); {
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
			depth++
			i += 2
			continue
		}
		if i+1 < len(src) && src[i] == '*' && src[i+1] == '/' {
			depth--
			i += 2
			if depth <= 0 {
				return i
			}
			continue
		}
		i++
	}
	return len(src)
}

func skipRustString(src string, start int) int {
	for i := start + 1; i < len(src); {
		if src[i] == '\\' {
			i += 2
			continue
		}
		if src[i] == '"' {
			return i + 1
		}
		i++
	}
	return len(src)
}

// trySkipRustRawString 处理 r"...", r#"..."#, br#"..."#, cr#"..."#, b"...", c"..."。
func trySkipRustRawString(src string, start int) (end int, ok bool) {
	i := start
	switch src[i] {
	case 'b', 'c':
		if i+1 < len(src) && src[i+1] == '"' {
			return skipRustString(src, i+1), true
		}
		if i+1 < len(src) && src[i+1] == 'r' {
			i++
		} else {
			return 0, false
		}
	case 'r':
	default:
		return 0, false
	}
	// 此时 src[i] == 'r'
	j := i + 1
	hashes := 0
	for j < len(src) && src[j] == '#' {
		hashes++
		j++
	}
	if j >= len(src) || src[j] != '"' {
		return 0, false
	}
	j++ // 跳过起始 '"'
	closer := `"` + strings.Repeat("#", hashes)
	if idx := strings.Index(src[j:], closer); idx >= 0 {
		return j + idx + len(closer), true
	}
	return len(src), true
}

func skipRustCharOrLifetime(src string, start int) int {
	if start+1 >= len(src) {
		return start + 1
	}
	if src[start+1] == '\\' {
		for j := start + 2; j < len(src) && src[j] != '\n'; j++ {
			if src[j] == '\'' {
				return j + 1
			}
		}
		return start + 1
	}
	_, size := utf8.DecodeRuneInString(src[start+1:])
	if closePos := start + 1 + size; closePos < len(src) && src[closePos] == '\'' {
		return closePos + 1
	}
	return start + 1 // 生命周期 'a / 'static
}

func skipRustSpaceAndComments(src string, i int) int {
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			i = skipToEOL(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipRustBlockComment(src, i)
		default:
			return i
		}
	}
	return i
}

func rustFirstArgSpan(src string, openIdx int) (start, end int, hasArg bool) {
	depth := 0
	argStart := openIdx + 1
	for i := openIdx; i < len(src); {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			i = skipToEOL(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipRustBlockComment(src, i)
		case c == '"':
			i = skipRustString(src, i)
		case c == '\'':
			i = skipRustCharOrLifetime(src, i)
		case isRustIdentStart(c):
			if endPos, ok := trySkipRustRawString(src, i); ok {
				i = endPos
				continue
			}
			for i < len(src) && isRustIdentPart(src[i]) {
				i++
			}
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			if depth <= 0 {
				return argStart, i, strings.TrimSpace(src[argStart:i]) != ""
			}
			i++
		case c == ',' && depth == 1:
			return argStart, i, strings.TrimSpace(src[argStart:i]) != ""
		default:
			i++
		}
	}
	return argStart, len(src), strings.TrimSpace(src[argStart:]) != ""
}

func rustPathArgViolates(argSrc string) bool {
	s := unwrapRustExprPrefix(argSrc)
	if s == "" {
		return false
	}
	toks := lexRustTopLevel(s)
	if len(toks) == 0 {
		return false
	}
	hasPlus := false
	hasSlashStr := false
	for idx, tok := range toks {
		switch tok.kind {
		case etOp:
			if tok.text == "+" {
				hasPlus = true
			}
		case etString:
			if rustStringHasPathSep(tok.prefix, tok.text) {
				hasSlashStr = true
			}
		case etIdent:
			// format!(...) / format![...] / format!{...}
			if tok.text == "format" && idx+2 < len(toks) &&
				toks[idx+1].kind == etOp && toks[idx+1].text == "!" &&
				toks[idx+2].kind == etGroup {
				if rustFormatMacroHasSlash(toks[idx+2].raw) {
					return true
				}
			}
		}
	}
	return hasPlus && hasSlashStr
}

func unwrapRustExprPrefix(s string) string {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "&mut") && len(s) > 4 && !isRustIdentPart(s[4]):
			s = s[4:]
		case strings.HasPrefix(s, "&"):
			s = s[1:]
		case strings.HasPrefix(s, "*"):
			s = s[1:]
		case len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' && rustGroupWrapsAll(s):
			s = s[1 : len(s)-1]
		default:
			return s
		}
	}
}

func rustGroupWrapsAll(s string) bool {
	depth := 0
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			i = skipToEOL(s, i)
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i = skipRustBlockComment(s, i)
		case c == '"':
			i = skipRustString(s, i)
		case c == '\'':
			i = skipRustCharOrLifetime(s, i)
		case isRustIdentStart(c):
			if end, ok := trySkipRustRawString(s, i); ok {
				i = end
				continue
			}
			for i < len(s) && isRustIdentPart(s[i]) {
				i++
			}
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			if depth == 0 && i < len(s)-1 {
				return false
			}
			i++
		default:
			i++
		}
	}
	return depth == 0
}

func lexRustTopLevel(s string) []exprTok {
	var toks []exprTok
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			i = skipToEOL(s, i)
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i = skipRustBlockComment(s, i)
		case c == '"':
			end := skipRustString(s, i)
			body := ""
			if end >= i+2 {
				body = s[i+1 : end-1]
			}
			toks = append(toks, exprTok{kind: etString, text: body, raw: s[i:end]})
			i = end
		case c == '\'':
			i = skipRustCharOrLifetime(s, i)
		case isRustIdentStart(c):
			if end, ok := trySkipRustRawString(s, i); ok {
				prefix, body := rustRawStringParts(s[i:end])
				toks = append(toks, exprTok{kind: etString, prefix: prefix, text: body, raw: s[i:end]})
				i = end
				continue
			}
			st := i
			for i < len(s) && isRustIdentPart(s[i]) {
				i++
			}
			toks = append(toks, exprTok{kind: etIdent, text: s[st:i], raw: s[st:i]})
		case c == '(' || c == '[' || c == '{':
			end := skipRustGroup(s, i)
			toks = append(toks, exprTok{kind: etGroup, raw: s[i:end]})
			i = end
		default:
			toks = append(toks, exprTok{kind: etOp, text: string(c), raw: string(c)})
			i++
		}
	}
	return toks
}

func skipRustGroup(s string, start int) int {
	depth := 0
	for i := start; i < len(s); {
		c := s[i]
		switch {
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			i = skipToEOL(s, i)
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i = skipRustBlockComment(s, i)
		case c == '"':
			i = skipRustString(s, i)
		case c == '\'':
			i = skipRustCharOrLifetime(s, i)
		case isRustIdentStart(c):
			if end, ok := trySkipRustRawString(s, i); ok {
				i = end
				continue
			}
			for i < len(s) && isRustIdentPart(s[i]) {
				i++
			}
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			i++
			if depth <= 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(s)
}

func rustRawStringParts(raw string) (prefix, body string) {
	q := strings.IndexByte(raw, '"')
	if q < 0 {
		return "", ""
	}
	prefix = raw[:q]
	hashes := strings.Count(prefix, "#")
	end := len(raw) - 1 - hashes
	if end <= q+1 {
		return prefix, ""
	}
	return prefix, raw[q+1 : end]
}

func rustStringHasPathSep(prefix, text string) bool {
	if strings.ContainsRune(text, '/') {
		return true
	}
	if strings.ContainsRune(prefix, 'r') {
		return strings.ContainsRune(text, '\\')
	}
	return escapedStringHasBackslash(text)
}

func rustFormatMacroHasSlash(groupRaw string) bool {
	if len(groupRaw) < 2 {
		return false
	}
	inner := groupRaw[1 : len(groupRaw)-1]
	// 取 format! 的首个参数（格式串字面量）
	i := skipRustSpaceAndComments(inner, 0)
	if i >= len(inner) {
		return false
	}
	if inner[i] == '"' {
		end := skipRustString(inner, i)
		if end >= i+2 {
			return rustStringHasPathSep("", inner[i+1:end-1])
		}
		return false
	}
	if isRustIdentStart(inner[i]) {
		if end, ok := trySkipRustRawString(inner, i); ok {
			prefix, body := rustRawStringParts(inner[i:end])
			return rustStringHasPathSep(prefix, body)
		}
	}
	return false
}

// ---- TypeScript / JavaScript: ts-path-stdlib ----

func isTSFSPathMethod(method string) bool {
	switch method {
	case "existsSync", "createReadStream", "createWriteStream":
		return true
	}
	for _, prefix := range []string{"readFile", "writeFile", "appendFile", "readdir", "mkdir", "rm", "unlink", "stat"} {
		if strings.HasPrefix(method, prefix) {
			return true
		}
	}
	return false
}

func scanTSPathStdlib(rel, src string) []Finding {
	var out []Finding
	line := 1
	i := 0
	expectRegex, prevDot := true, false
	advance := func(end int) { line += strings.Count(src[i:end], "\n"); i = end }

	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			advance(skipToEOL(src, i))
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			advance(skipTSBlockComment(src, i))
		case c == '/':
			if expectRegex {
				lineEnd := skipToEOL(src, i)
				if _, endOff, ok := scanTSRegex(src[i:lineEnd], 0); ok {
					expectRegex, prevDot = false, false
					i += endOff
					continue
				}
			}
			expectRegex, prevDot = true, false
			i++
		case c == '\'' || c == '"':
			advance(skipTSQuotedString(src, i))
			expectRegex, prevDot = false, false
		case c == '`':
			advance(skipTSTemplate(src, i))
			expectRegex, prevDot = false, false
		case (c == '+' || c == '-') && i+1 < len(src) && src[i+1] == c:
			expectRegex, prevDot = false, false
			i += 2
		case isTSIdentStart(c):
			start, startLine := i, line
			for i < len(src) && isTSIdentPart(src[i]) {
				i++
			}
			word := src[start:i]
			wasDot := prevDot
			expectRegex = !wasDot && regexKeywords[word]
			prevDot = false
			if wasDot || (word != "fs" && word != "fsPromises") {
				continue
			}
			// 匹配 fs.<method>( / fs.promises.<method>( / fsPromises.<method>(
			j := skipTSSpaceAndComments(src, i)
			if j >= len(src) || src[j] != '.' {
				continue
			}
			j = skipTSSpaceAndComments(src, j+1)
			mStart := j
			for j < len(src) && isTSIdentPart(src[j]) {
				j++
			}
			method := src[mStart:j]
			if word == "fs" && method == "promises" {
				j = skipTSSpaceAndComments(src, j)
				if j >= len(src) || src[j] != '.' {
					continue
				}
				j = skipTSSpaceAndComments(src, j+1)
				mStart = j
				for j < len(src) && isTSIdentPart(src[j]) {
					j++
				}
				method = src[mStart:j]
			}
			if !isTSFSPathMethod(method) {
				continue
			}
			j = skipTSSpaceAndComments(src, j)
			if j >= len(src) || src[j] != '(' {
				continue
			}
			argStart, argEnd, hasArg := tsFirstArgSpan(src, j)
			if !hasArg {
				continue
			}
			if tsPathArgViolates(src[argStart:argEnd]) && !byteSpanHasMarker(src, start, argEnd, pathAllowMarker) {
				out = append(out, Finding{File: rel, Line: startLine, Message: tsPathMsg})
			}
		case '0' <= c && c <= '9':
			for i < len(src) && (isTSIdentPart(src[i]) || src[i] == '.') {
				i++
			}
			expectRegex, prevDot = false, false
		case c == '.':
			expectRegex, prevDot = false, true
			i++
		case c == ')' || c == ']':
			expectRegex, prevDot = false, false
			i++
		case isTSRegexPrefixPunct(c):
			expectRegex, prevDot = true, false
			i++
		default:
			prevDot = false
			i++
		}
	}
	return out
}

func skipTSBlockComment(src string, start int) int {
	if idx := strings.Index(src[start+2:], "*/"); idx >= 0 {
		return start + 2 + idx + 2
	}
	return len(src)
}

func skipTSQuotedString(src string, start int) int {
	q := src[start]
	for i := start + 1; i < len(src); {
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

// skipTSTemplate 跳过完整模板字符串（含嵌套 ${...} 表达式）。
func skipTSTemplate(src string, start int) int {
	for i := start + 1; i < len(src); {
		switch src[i] {
		case '\\':
			i += 2
		case '`':
			return i + 1
		case '$':
			if i+1 < len(src) && src[i+1] == '{' {
				i = skipTSBraceExpr(src, i+1)
				continue
			}
			i++
		default:
			i++
		}
	}
	return len(src)
}

func skipTSBraceExpr(src string, openBrace int) int {
	depth := 0
	for i := openBrace; i < len(src); {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			i = skipToEOL(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipTSBlockComment(src, i)
		case c == '\'' || c == '"':
			i = skipTSQuotedString(src, i)
		case c == '`':
			i = skipTSTemplate(src, i)
		case c == '{':
			depth++
			i++
		case c == '}':
			depth--
			i++
			if depth <= 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(src)
}

func skipTSSpaceAndComments(src string, i int) int {
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			i = skipToEOL(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipTSBlockComment(src, i)
		default:
			return i
		}
	}
	return i
}

func tsFirstArgSpan(src string, openIdx int) (start, end int, hasArg bool) {
	depth := 0
	argStart := openIdx + 1
	for i := openIdx; i < len(src); {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			i = skipToEOL(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipTSBlockComment(src, i)
		case c == '\'' || c == '"':
			i = skipTSQuotedString(src, i)
		case c == '`':
			i = skipTSTemplate(src, i)
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			if depth <= 0 {
				return argStart, i, strings.TrimSpace(src[argStart:i]) != ""
			}
			i++
		case c == ',' && depth == 1:
			return argStart, i, strings.TrimSpace(src[argStart:i]) != ""
		default:
			i++
		}
	}
	return argStart, len(src), strings.TrimSpace(src[argStart:]) != ""
}

func tsPathArgViolates(argSrc string) bool {
	s := unwrapTSOuterParens(strings.TrimSpace(argSrc))
	if s == "" {
		return false
	}
	toks := lexTSTopLevel(s)
	if len(toks) == 0 || isTSPathHelperCall(toks) {
		return false
	}
	hasPlus := false
	hasSlashStr := false
	for _, tok := range toks {
		switch tok.kind {
		case etOp:
			if tok.text == "+" {
				hasPlus = true
			}
		case etString:
			if strings.ContainsRune(tok.text, '/') || escapedStringHasBackslash(tok.text) {
				hasSlashStr = true
			}
		case etTemplate:
			hasInterp, hasSep := inspectTSTemplate(tok.raw)
			if hasInterp && hasSep {
				return true
			}
			if hasSep {
				hasSlashStr = true
			}
		}
	}
	return hasPlus && hasSlashStr
}

func unwrapTSOuterParens(s string) string {
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth := 0
		wrapsAll := true
		for i := 0; i < len(s); {
			c := s[i]
			switch {
			case c == '/' && i+1 < len(s) && s[i+1] == '/':
				i = skipToEOL(s, i)
			case c == '/' && i+1 < len(s) && s[i+1] == '*':
				i = skipTSBlockComment(s, i)
			case c == '\'' || c == '"':
				i = skipTSQuotedString(s, i)
			case c == '`':
				i = skipTSTemplate(s, i)
			case c == '(' || c == '[' || c == '{':
				depth++
				i++
			case c == ')' || c == ']' || c == '}':
				depth--
				if depth == 0 && i < len(s)-1 {
					wrapsAll = false
				}
				i++
			default:
				i++
			}
		}
		if !wrapsAll || depth != 0 {
			break
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func lexTSTopLevel(s string) []exprTok {
	var toks []exprTok
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			i = skipToEOL(s, i)
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i = skipTSBlockComment(s, i)
		case c == '\'' || c == '"':
			end := skipTSQuotedString(s, i)
			body := ""
			if end >= i+2 {
				body = s[i+1 : end-1]
			}
			toks = append(toks, exprTok{kind: etString, text: body, raw: s[i:end]})
			i = end
		case c == '`':
			end := skipTSTemplate(s, i)
			toks = append(toks, exprTok{kind: etTemplate, raw: s[i:end]})
			i = end
		case isTSIdentStart(c):
			st := i
			for i < len(s) && isTSIdentPart(s[i]) {
				i++
			}
			toks = append(toks, exprTok{kind: etIdent, text: s[st:i], raw: s[st:i]})
		case c == '(' || c == '[' || c == '{':
			end := skipTSGroup(s, i)
			toks = append(toks, exprTok{kind: etGroup, raw: s[i:end]})
			i = end
		default:
			toks = append(toks, exprTok{kind: etOp, text: string(c), raw: string(c)})
			i++
		}
	}
	return toks
}

func skipTSGroup(s string, start int) int {
	depth := 0
	for i := start; i < len(s); {
		c := s[i]
		switch {
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			i = skipToEOL(s, i)
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i = skipTSBlockComment(s, i)
		case c == '\'' || c == '"':
			i = skipTSQuotedString(s, i)
		case c == '`':
			i = skipTSTemplate(s, i)
		case c == '(' || c == '[' || c == '{':
			depth++
			i++
		case c == ')' || c == ']' || c == '}':
			depth--
			i++
			if depth <= 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(s)
}

func isTSPathHelperCall(toks []exprTok) bool {
	if len(toks) != 4 {
		return false
	}
	return toks[0].kind == etIdent && toks[0].text == "path" &&
		toks[1].kind == etOp && toks[1].text == "." &&
		toks[2].kind == etIdent && (toks[2].text == "join" || toks[2].text == "resolve") &&
		toks[3].kind == etGroup && strings.HasPrefix(toks[3].raw, "(")
}

// inspectTSTemplate 分析模板字符串，报告是否含 ${...} 插值，以及插值之外的静态文本是否含 / 或转义反斜杠 \\。
func inspectTSTemplate(raw string) (hasInterp, hasSep bool) {
	if len(raw) < 2 || raw[0] != '`' {
		return false, false
	}
	end := len(raw)
	if raw[end-1] == '`' {
		end--
	}
	for i := 1; i < end; {
		c := raw[i]
		switch {
		case c == '\\':
			if i+1 < end {
				if raw[i+1] == '\\' {
					hasSep = true
				}
				i += 2
				continue
			}
			i++
		case c == '$' && i+1 < end && raw[i+1] == '{':
			hasInterp = true
			i = skipTSBraceExpr(raw, i+1)
		case c == '/':
			hasSep = true
			i++
		default:
			i++
		}
	}
	return hasInterp, hasSep
}
