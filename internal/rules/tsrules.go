package rules

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// TypeScript / JavaScript 约束规则（ts-*）。
//
// 不做语法分析，但先用一个极小的扫描器抹掉注释，并把字符串字面量内容抹成空格，
// 让 `//` 注释与字符串里的 `??`、`typeof` 之类不再误报；模板字符串 `${}` 内的代码视为字符串内容，不扫描。

// tsExts 是 ts-* 规则扫描的源码扩展名。
var tsExts = map[string]bool{
	".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
}

// tsLineRule 是只需看「已剔除注释与字符串内容」的单行代码视图的规则。
type tsLineRule struct {
	name    string
	re      []*regexp.Regexp
	message string
}

var tsLineRules = []tsLineRule{
	{
		name: "ts-no-typeof",
		re: []*regexp.Regexp{
			regexp.MustCompile(`\btypeof\s+[\w$.\[\]()\s]+?\s*[!=]==?`),
			regexp.MustCompile(`[!=]==?\s*typeof\b`),
		},
		message: "禁止用 typeof 做类型判断；请用 es-toolkit/predicate 的 isString / isNumber / isFunction 等（类型位置的 typeof 不受限）",
	},
	{
		name:    "ts-no-not-isnil",
		re:      []*regexp.Regexp{regexp.MustCompile(`!\s*isNil\s*\(`)},
		message: "禁止 !isNil(x)；请用 es-toolkit/predicate 的 isNotNil（类型守卫，可直接 filter(isNotNil)）",
	},
	{
		name:    "ts-no-nullish",
		re:      []*regexp.Regexp{regexp.MustCompile(`\?\?`)},
		message: "禁止 ?? 与 ??=；请用 es-toolkit/compat 的 defaultTo(value, fallback)",
	},
	{
		name: "ts-no-nil-compare",
		re: []*regexp.Regexp{
			regexp.MustCompile(`[!=]==?\s*(?:undefined|null)\b`),
			regexp.MustCompile(`\b(?:undefined|null)\s*[!=]==?`),
		},
		message: "禁止与 undefined / null 直接比较；请用 es-toolkit/predicate 的 isNil / isNotNil",
	},
	{
		name:    "ts-no-undefined-assign",
		re:      []*regexp.Regexp{regexp.MustCompile(`(?:^|[^=!<>])=\s*undefined\b`)},
		message: "主动赋空值请写 void 0，不要直接写 undefined（类型标注里的 | undefined 不受限）",
	},
}

var (
	lodashImportRe = regexp.MustCompile(
		`(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)['"](?:lodash|lodash-es|underscore)(?:/[^'"]*)?['"]`)
	toolkitRootRe  = regexp.MustCompile(`(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)['"]es-toolkit['"]`)
	compatImportRe = regexp.MustCompile(`\bimport\s+(?:type\s+)?\{([^}]*)\}\s*from\s*['"]es-toolkit/compat['"]`)
)

const lodashMessage = "禁止使用 lodash / lodash-es / underscore；请改用 es-toolkit"

// predicateNames 是 es-toolkit/predicate 已有的谓词：它们必须从 predicate 子模块导入，不得经 compat 或根入口。
var predicateNames = map[string]bool{
	"isBoolean": true, "isFunction": true, "isNil": true, "isNotNil": true, "isNull": true, "isNumber": true,
	"isString": true, "isSymbol": true, "isUndefined": true, "isDate": true, "isRegExp": true, "isPromise": true,
	"isError": true, "isMap": true, "isSet": true, "isWeakMap": true, "isWeakSet": true, "isArrayBuffer": true,
	"isTypedArray": true, "isBuffer": true, "isBlob": true, "isFile": true, "isBrowser": true, "isNode": true,
	"isIterable": true, "isLength": true, "isPrimitive": true, "isPlainObject": true, "isEmptyObject": true,
	"isEqual": true, "isEqualWith": true, "isJSON": true, "isJSONArray": true, "isJSONObject": true, "isJSONValue": true,
}

// isTSRule 报告 name 是否由 checkTS 处理。
func isTSRule(name string) bool {
	switch name {
	case "ts-no-lodash", "ts-es-toolkit-import":
		return true
	}
	for _, r := range tsLineRules {
		if r.name == name {
			return true
		}
	}
	return false
}

// checkTS 扫描已跟踪的 TS/JS 源码，执行名为 name 的 ts-* 规则；行内含 exdevai:allow-<name> 的行豁免。
func checkTS(name, root string, files []string) ([]Finding, error) {
	marker := "exdevai:allow-" + name
	var out []Finding
	for _, rel := range files {
		if !tsExts[extOf(rel)] {
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		out = append(out, scanTS(name, rel, data, marker)...)
	}
	return out, nil
}

// scanTS 对单个文件内容执行规则 name。
func scanTS(name, rel, data, marker string) []Finding {
	raw := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	noComment, code := stripTS(raw)
	allowed := func(from, to int) bool {
		for i := from; i <= to && i < len(raw); i++ {
			if strings.Contains(raw[i], marker) {
				return true
			}
		}
		return false
	}
	var out []Finding
	switch name {
	case "ts-no-lodash":
		text := strings.Join(noComment, "\n")
		for _, m := range lodashImportRe.FindAllStringIndex(text, -1) {
			ln := strings.Count(text[:m[0]], "\n")
			end := strings.Count(text[:m[1]], "\n")
			if !allowed(ln, end) {
				out = append(out, Finding{File: rel, Line: ln + 1, Message: lodashMessage})
			}
		}
	case "ts-es-toolkit-import":
		text := strings.Join(noComment, "\n")
		for _, m := range toolkitRootRe.FindAllStringIndex(text, -1) {
			ln := strings.Count(text[:m[0]], "\n")
			end := strings.Count(text[:m[1]], "\n")
			if !allowed(ln, end) {
				out = append(out, Finding{File: rel, Line: ln + 1,
					Message: "禁止从根入口 'es-toolkit' 导入；isXxx 谓词请从 es-toolkit/predicate，其余（defaultTo、has 等）从 es-toolkit/compat"})
			}
		}
		for _, m := range compatImportRe.FindAllStringSubmatchIndex(text, -1) {
			ln := strings.Count(text[:m[0]], "\n")
			end := strings.Count(text[:m[1]], "\n")
			if allowed(ln, end) {
				continue
			}
			var bad []string
			for _, item := range strings.Split(text[m[2]:m[3]], ",") {
				f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(item), "type "))
				if len(f) > 0 && predicateNames[f[0]] {
					bad = append(bad, f[0])
				}
			}
			if len(bad) > 0 {
				out = append(out, Finding{File: rel, Line: ln + 1,
					Message: "es-toolkit/compat 不应导入 predicate 已有的谓词（" + strings.Join(bad, ", ") + "）；请改从 es-toolkit/predicate 导入"})
			}
		}
	default:
		for _, r := range tsLineRules {
			if r.name != name {
				continue
			}
			for i, line := range code {
				if allowed(i, i) {
					continue
				}
				for _, re := range r.re {
					if re.MatchString(line) {
						out = append(out, Finding{File: rel, Line: i + 1, Message: r.message})
						break
					}
				}
			}
		}
	}
	return out
}

// stripTS 逐行生成两个等长视图：noComment 仅抹掉注释；code 同时把字符串字面量内容抹成空格（保留引号）。
// 块注释与模板字符串可跨行；单/双引号字符串在行尾强制结束。
func stripTS(lines []string) (noComment, code []string) {
	noComment = make([]string, len(lines))
	code = make([]string, len(lines))
	inBlock, inTemplate := false, false
	for li, line := range lines {
		nc := []byte(line)
		cd := []byte(line)
		blank := func(b []byte, from, to int) {
			for k := from; k < to && k < len(b); k++ {
				b[k] = ' '
			}
		}
		i := 0
		for i < len(line) {
			c := line[i]
			switch {
			case inBlock:
				if c == '*' && i+1 < len(line) && line[i+1] == '/' {
					blank(nc, i, i+2)
					blank(cd, i, i+2)
					inBlock = false
					i += 2
					continue
				}
				nc[i], cd[i] = ' ', ' '
				i++
			case inTemplate:
				switch c {
				case '\\':
					blank(cd, i, i+2)
					i += 2
				case '`':
					inTemplate = false
					i++
				default:
					cd[i] = ' '
					i++
				}
			case c == '/' && i+1 < len(line) && line[i+1] == '/':
				blank(nc, i, len(line))
				blank(cd, i, len(line))
				i = len(line)
			case c == '/' && i+1 < len(line) && line[i+1] == '*':
				inBlock = true
				blank(nc, i, i+2)
				blank(cd, i, i+2)
				i += 2
			case c == '`':
				inTemplate = true
				i++
			case c == '\'' || c == '"':
				j := i + 1
				for j < len(line) && line[j] != c {
					if line[j] == '\\' {
						j++
					}
					j++
				}
				blank(cd, i+1, j)
				i = j + 1
			default:
				i++
			}
		}
		noComment[li], code[li] = string(nc), string(cd)
	}
	return noComment, code
}
