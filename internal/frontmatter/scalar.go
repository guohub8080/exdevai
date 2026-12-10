package frontmatter

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	// flowSafeRe 匹配行内列表元素可以裸写的字符集；其余（含空格、逗号、井号等）一律加双引号。
	flowSafeRe = regexp.MustCompile(`^[A-Za-z0-9_./@*?+-]+$`)
	// yamlAmbiguousRe 匹配裸写后会被 YAML 解析成布尔 / null / 数字的取值。
	yamlAmbiguousRe = regexp.MustCompile(`(?i)^(?:true|false|yes|no|on|off|null|~|[-+]?[0-9][0-9_]*(?:\.[0-9_]*)?(?:e[-+]?[0-9]+)?)$`)
)

// Scalar 返回标量在 `key: value` 中的写法：能裸写时保持可读，否则加双引号；
// 写出的值可被本包解析器（及通用 YAML 解析器）原样回读。
func Scalar(s string) string {
	if plainScalarSafe(s) {
		return s
	}
	return quoteScalar(s)
}

// FlowScalar 返回行内列表元素（`[a, b]`）的写法：空白、逗号、方括号与引号会破坏列表结构，
// 安全字符集之外一律加双引号；形似数字 / 布尔的取值也加引号，避免被 YAML 读成非字符串。
func FlowScalar(s string) string {
	if flowSafeRe.MatchString(s) && !yamlAmbiguousRe.MatchString(s) {
		return s
	}
	return quoteScalar(s)
}

// plainScalarSafe 报告取值能否裸写：不含控制字符，不以空白或 YAML 指示符开头，
// 不含会截断裸值的 ": " 与空白加井号，不以冒号或空白结尾，且不是会被解析成布尔 / null / 数字的写法。
func plainScalarSafe(s string) bool {
	if s == "" {
		return false
	}
	if strings.ContainsRune("-?:,[]{}#&*!|>'\"%@`", rune(s[0])) || s[0] == ' ' || s[0] == '\t' {
		return false
	}
	if strings.Contains(s, ": ") || strings.Contains(s, " #") || strings.Contains(s, "\t#") {
		return false
	}
	if strings.HasSuffix(s, ":") || strings.HasSuffix(s, " ") || strings.HasSuffix(s, "\t") {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return !yamlAmbiguousRe.MatchString(s)
}

func quoteScalar(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
