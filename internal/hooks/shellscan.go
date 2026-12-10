package hooks

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// 本文件是 agent-guard 使用的最小 shell 命令扫描器：不执行、不展开变量，
// 只按 shell 词法切出一个个简单命令，用于识别 git push 与向 /tmp 写入两类高危动作。

// word 是去除引号后的一个 shell 词。
type word struct {
	text   string
	quoted bool // 含引号部分：是字面量而非代码
}

// segment 是两个控制运算符之间的一个简单命令；重定向目标自成一段（其首词即写入目标）。
type segment struct {
	words []word
}

// tokenize 处理单/双引号与反斜杠转义、词边界 # 注释，并把换行、; && || | & ( ) ` 与重定向符视作分段符
// （引号内的这些字符一律按字面量保留）。
func tokenize(s string) []segment {
	var segs []segment
	var cur []word
	var b strings.Builder
	inWord, quoted := false, false
	flushWord := func() {
		if inWord {
			cur = append(cur, word{text: b.String(), quoted: quoted})
			b.Reset()
			inWord, quoted = false, false
		}
	}
	flushSeg := func() {
		flushWord()
		if len(cur) > 0 {
			segs = append(segs, segment{words: cur})
			cur = nil
		}
	}
	for i, n := 0, len(s); i < n; {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
			i++
		case c == '\n' || c == ';' || c == '`' || c == '(' || c == ')':
			flushSeg()
			i++
		case c == '{' || c == '}':
			if inWord {
				b.WriteByte(c)
			} else {
				flushSeg()
			}
			i++
		case c == '#':
			if inWord { // 词内的 # 是普通字符
				b.WriteByte(c)
				i++
			} else {
				for i < n && s[i] != '\n' {
					i++
				}
			}
		case c == '|':
			flushSeg()
			i++
			if i < n && (s[i] == '|' || s[i] == '&') { // || 与 |&
				i++
			}
		case c == '&':
			flushSeg()
			i++
			if i < n && s[i] == '&' { // &&（&> 与 &>> 交给重定向分支处理）
				i++
			}
		case c == '>' || c == '<':
			if inWord && isDigits(b.String()) { // 紧邻的文件描述符属于重定向符：cmd 2> x
				b.Reset()
				inWord, quoted = false, false
			}
			flushWord()
			for i < n && strings.ContainsRune("><&|", rune(s[i])) {
				i++
			}
			flushSeg() // 重定向目标另起一段，使其首词成为该段的"命令词"
		case c == '\'' || c == '"':
			inWord, quoted = true, true
			i = readQuoted(s, i, &b)
		case c == '\\':
			inWord = true
			i++
			if i < n {
				_, size := utf8.DecodeRuneInString(s[i:])
				b.WriteString(s[i : i+size])
				i += size
			}
		default:
			b.WriteByte(c)
			inWord = true
			i++
		}
	}
	flushSeg()
	return segs
}

// readQuoted 从 s[i] 处的引号读到配对引号，把字面内容写入 b，返回配对引号之后的下标。
func readQuoted(s string, i int, b *strings.Builder) int {
	q := s[i]
	for i++; i < len(s); {
		c := s[i]
		if c == q {
			return i + 1
		}
		if q == '"' && c == '\\' && i+1 < len(s) && strings.ContainsRune("$`\"\\\n", rune(s[i+1])) {
			if s[i+1] != '\n' { // 行尾反斜杠续行不产生字符
				b.WriteByte(s[i+1])
			}
			i += 2
			continue
		}
		b.WriteByte(c)
		i++
	}
	return i // 未闭合：读到结尾
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

var (
	wrappers = map[string]bool{ // 转发或包装其后命令的词
		"sudo": true, "doas": true, "command": true, "nohup": true, "time": true,
		"exec": true, "env": true, "builtin": true, "nice": true,
	}
	shellInterpreters  = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true}
	scriptInterpreters = map[string]bool{ // 以 -e / -c 携带脚本体
		"python": true, "python3": true, "python2": true, "node": true, "perl": true,
		"ruby": true, "php": true, "osascript": true, "deno": true, "bun": true,
	}
	gitValueOptions = map[string]bool{ // 之后单独跟一个取值的 git 全局选项
		"--git-dir": true, "--work-tree": true, "--namespace": true, "--exec-path": true,
		"--super-prefix": true, "--config-env": true, "--list-cmds": true,
	}
	// 只读命令：其参数里出现 /tmp 路径不算写入（find / sed 另有可写选项需单独判断）
	readOnlyCommands = map[string]bool{
		"cat": true, "tac": true, "ls": true, "ll": true, "la": true, "head": true, "tail": true,
		"less": true, "more": true, "wc": true, "stat": true, "file": true, "du": true, "df": true,
		"grep": true, "egrep": true, "fgrep": true, "rg": true, "ag": true, "ack": true,
		"diff": true, "cmp": true, "md5sum": true, "sha1sum": true, "sha256sum": true, "shasum": true,
		"cksum": true, "test": true, "[": true, "[[": true, "echo": true, "printf": true,
		"which": true, "type": true, "whereis": true, "tree": true, "jq": true, "yq": true,
		"xxd": true, "hexdump": true, "od": true, "basename": true, "dirname": true, "realpath": true,
		"readlink": true, "pwd": true, "true": true, "false": true, "nl": true, "cut": true, "tr": true,
		"rev": true, "strings": true, "id": true, "date": true, "uname": true, "env": true,
		"printenv": true, "whoami": true, "hostname": true, "column": true, "find": true, "sed": true,
	}
	findWriteOptions = []string{"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fls"}
	pushInCode       = regexp.MustCompile(`(?i)\bgit\b['"\s,\[\]]{1,6}push\b`)
	patchFileRe      = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+?)\s*$`)
)

// baseName 取命令词的最后一段路径并转小写（兼容 /usr/bin/git 与 git.exe）。
func baseName(s string) string {
	s = strings.ToLower(s)
	if i := strings.LastIndexAny(s, "/\\"); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSuffix(s, ".exe")
}

// commandIndex 返回命令词在段内的下标：跳过前置的环境变量赋值与包装词（及其选项）；无命令词时返回 -1。
func commandIndex(seg segment) int {
	seenWrapper := false
	for i, w := range seg.words {
		if isAssignment(w) {
			continue
		}
		if wrappers[baseName(w.text)] {
			seenWrapper = true
			continue
		}
		if seenWrapper && strings.HasPrefix(w.text, "-") {
			continue
		}
		return i
	}
	return -1
}

// isAssignment 报告词是否形如 NAME=value 的环境变量赋值（值可以带引号）。
func isAssignment(w word) bool {
	i := strings.IndexByte(w.text, '=')
	if i <= 0 {
		return false
	}
	for _, c := range w.text[:i] {
		if !(c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

// inspect 分析一条命令行，报告其是否会执行 git push、是否向 /tmp 写入。
// 引号内的字面量与注释被忽略；sh -c / eval / 解释器 -e 携带的脚本体会被递归分析。
func inspect(cmdline string) (push, tmp bool) {
	for _, seg := range tokenize(cmdline) {
		p, t, script := inspectSegment(seg)
		push, tmp = push || p, tmp || t
		if script != "" {
			sp, st := inspect(script)
			push, tmp = push || sp, tmp || st
		}
	}
	return push, tmp
}

func inspectSegment(seg segment) (push, tmp bool, script string) {
	ci := commandIndex(seg)
	name := ""
	if ci >= 0 {
		name = baseName(seg.words[ci].text)
	}
	args := seg.words[ci+1:]
	if ci < 0 {
		args = nil
	}

	// ---- git push ----
	switch {
	case name == "git-push":
		push = true
	case name == "git":
		if j := gitSubcommand(args); j >= 0 && args[j].text == "push" {
			push = true
		}
	case shellInterpreters[name]:
		for i := ci + 1; i < len(seg.words); i++ {
			if seg.words[i].text == "-c" && i+1 < len(seg.words) {
				script = seg.words[i+1].text
				break
			}
		}
	case name == "eval":
		parts := make([]string, 0, len(args))
		for _, w := range args {
			parts = append(parts, w.text)
		}
		script = strings.Join(parts, " ")
	case scriptInterpreters[name]:
		for i, w := range args {
			if w.text == "-e" || (w.text == "-c" && name != "node") {
				if i+1 < len(args) {
					code := args[i+1].text
					push = push || pushInCode.MatchString(code)
					tmp = tmp || strings.Contains(code, "/tmp/") || strings.Contains(code, "/private/tmp/") // exdevai:allow-tmp
				}
				break
			}
		}
	}

	// ---- /tmp 写入 ----
	for i, w := range seg.words {
		if !referencesTmp(w.text) {
			continue
		}
		if ci < 0 || i <= ci || !readOnlyCommand(name, args) {
			tmp = true
		}
	}
	return push, tmp, script
}

// gitSubcommand 返回 git 子命令在 args 中的下标（跳过全局选项）；不存在时返回 -1。
func gitSubcommand(args []word) int {
	for j := 0; j < len(args); j++ {
		w := args[j]
		if strings.HasPrefix(w.text, "-") {
			if w.text == "-c" || w.text == "-C" || gitValueOptions[w.text] {
				j++
			}
			continue
		}
		return j
	}
	return -1
}

// referencesTmp 报告一个词是否引用了 /tmp 或 /private/tmp（含 --opt=/tmp/x、KEY=/tmp/x 形式）。exdevai:allow-tmp
func referencesTmp(w string) bool {
	if isTmpPath(w) {
		return true
	}
	if i := strings.IndexByte(w, '='); i >= 0 {
		return isTmpPath(w[i+1:])
	}
	return false
}

func isTmpPath(p string) bool {
	return p == "/tmp" || p == "/private/tmp" || strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "/private/tmp/") // exdevai:allow-tmp
}

// readOnlyCommand 报告命令是否只读（其 /tmp 参数仅为读取）；find / sed 带可写选项时不算只读。
func readOnlyCommand(name string, args []word) bool {
	if !readOnlyCommands[name] {
		return false
	}
	for _, w := range args {
		switch name {
		case "find":
			for _, opt := range findWriteOptions {
				if strings.HasPrefix(w.text, opt) {
					return false
				}
			}
		case "sed":
			if w.text == "--in-place" || strings.HasPrefix(w.text, "-i") {
				return false
			}
		}
	}
	return true
}

// patchPaths 从 apply_patch 风格的自由文本中提取被增删改的文件路径。
func patchPaths(text string) []string {
	var paths []string
	for _, m := range patchFileRe.FindAllStringSubmatch(text, -1) {
		if p := strings.TrimSpace(m[1]); p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}
