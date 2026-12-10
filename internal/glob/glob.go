// Package glob 实现 POSIX 风格的严格路径 glob，并提供两份 glob 写锁的精确相交判定。
//
// 语义（路径一律先归一化为 POSIX `/`，且相对仓库根）：
//   - `*` 匹配零个或多个非 `/` 字符（不跨段）；`?` 恰好匹配一个非 `/` 字符；
//   - `**` 必须独占一段：`**/x` 匹配 0+ 段，`a/**` 匹配 a 的全部后代（不含 a 本身），`**` 匹配任意路径。
//
// 模式被编译为一个小型 NFA：路径匹配与模式对相交判定共用同一套程序，保证二者语义一致。
package glob

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

type op uint8

const (
	opChar     op = iota // 消耗一个指定 rune
	opNotSlash           // 消耗一个非 '/' 的 rune
	opAny                // 消耗任意 rune（含 '/'）
	opSplit              // ε 转移：先走 x，再走 y
	opJmp                // ε 转移：跳到 x
	opMatch              // 接受态
)

type instr struct {
	op op
	r  rune
	x  int
	y  int
}

// Pattern 是编译后的 glob，只读且可并发复用。
type Pattern struct {
	src  string
	prog []instr
}

// ToPOSIX 把 Windows 风格的 `\` 分隔符归一化为 POSIX `/`（其余字节原样保留）。
func ToPOSIX(p string) string {
	if !strings.Contains(p, "\\") {
		return p
	}
	return strings.ReplaceAll(p, "\\", "/")
}

// Compile 校验并编译一个写锁 glob；非法模式返回明确错误（调用方映射为 exit 2）。
func Compile(pattern string) (*Pattern, error) {
	p := strings.TrimSpace(ToPOSIX(pattern))
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	switch {
	case p == "":
		return nil, fmt.Errorf("空 glob")
	case len(p) >= 2 && p[1] == ':' && isLetter(p[0]):
		return nil, fmt.Errorf("glob 不能是绝对路径: %q", pattern)
	case strings.HasPrefix(p, "/"):
		return nil, fmt.Errorf("glob 不能以 / 开头（一律相对仓库根）: %q", pattern)
	case strings.HasSuffix(p, "/"):
		return nil, fmt.Errorf("glob 不能以 / 结尾（目录内容请写 dir/**）: %q", pattern)
	}
	var segs []string
	for _, s := range strings.Split(p, "/") {
		switch {
		case s == "":
			return nil, fmt.Errorf("glob 含空路径段: %q", pattern)
		case s == "." || s == "..":
			return nil, fmt.Errorf("glob 不支持 %q 段: %q", s, pattern)
		case s == "**":
			// 连续的 ** 段折叠为一个（a/**/** 等价于 a/**）
			if len(segs) > 0 && segs[len(segs)-1] == "**" {
				continue
			}
		case strings.Contains(s, "**"):
			return nil, fmt.Errorf("** 必须独占一段（如 src/** 或 **/x.go）: %q", pattern)
		}
		segs = append(segs, s)
	}
	return &Pattern{src: strings.Join(segs, "/"), prog: compile(segs)}, nil
}

// CompileAll 依序编译一组 glob。
func CompileAll(patterns []string) ([]*Pattern, error) {
	out := make([]*Pattern, 0, len(patterns))
	for _, p := range patterns {
		pat, err := Compile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, pat)
	}
	return out, nil
}

// String 返回归一化后的模式文本。
func (p *Pattern) String() string { return p.src }

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// compiler 顺序发射指令；ε 转移的目标通过回填 x / y 指向后续指令。
type compiler struct{ prog []instr }

func (c *compiler) consume(op op, r rune) {
	c.prog = append(c.prog, instr{op: op, r: r, x: len(c.prog) + 1, y: -1})
}

// star 发射 body*（body 恰好消耗一个单元）。
func (c *compiler) star(body func()) {
	split := len(c.prog)
	c.prog = append(c.prog, instr{op: opSplit})
	body()
	jmp := len(c.prog)
	c.prog = append(c.prog, instr{op: opJmp, x: split})
	c.prog[split].x, c.prog[split].y = split+1, jmp+1
}

// plus 发射 body+。
func (c *compiler) plus(body func()) {
	start := len(c.prog)
	body()
	split := len(c.prog)
	c.prog = append(c.prog, instr{op: opSplit, x: start, y: split + 1})
}

func compile(segs []string) []instr {
	c := &compiler{}
	for i, seg := range segs {
		last := i == len(segs)-1
		if seg == "**" {
			switch {
			case len(segs) == 1:
				c.plus(func() { c.consume(opAny, 0) })
			case last:
				// a/** → a/.+ ：仅匹配后代
				c.consume(opChar, '/')
				c.plus(func() { c.consume(opAny, 0) })
			default:
				// **/x 或 a/**/x → ([^/]*/)* ：匹配 0+ 段（前置分隔符已由上一段发射或位于开头）
				c.star(func() {
					c.star(func() { c.consume(opNotSlash, 0) })
					c.consume(opChar, '/')
				})
			}
			continue
		}
		for _, r := range seg {
			switch r {
			case '*':
				c.star(func() { c.consume(opNotSlash, 0) })
			case '?':
				c.consume(opNotSlash, 0)
			default:
				c.consume(opChar, r)
			}
		}
		// 段间分隔符；若下一段是末尾的 **，则由该 ** 自己发射（a/**）
		if !last && !(segs[i+1] == "**" && i+1 == len(segs)-1) {
			c.consume(opChar, '/')
		}
	}
	c.prog = append(c.prog, instr{op: opMatch, x: -1, y: -1})
	return c.prog
}

// Match 报告路径（会先做 POSIX 归一化）是否命中该模式。
func (p *Pattern) Match(name string) bool {
	prog := p.prog
	name = ToPOSIX(name)
	seen := make([]bool, len(prog))
	var touched []int
	clist := make([]int, 0, 4)
	nlist := make([]int, 0, 4)
	var stack []int

	// add 把 pc 的 ε 闭包并入 list
	add := func(list []int, pc int) []int {
		stack = append(stack[:0], pc)
		for len(stack) > 0 {
			pc = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[pc] {
				continue
			}
			seen[pc] = true
			touched = append(touched, pc)
			switch prog[pc].op {
			case opJmp:
				stack = append(stack, prog[pc].x)
			case opSplit:
				stack = append(stack, prog[pc].x, prog[pc].y)
			default:
				list = append(list, pc)
			}
		}
		return list
	}
	reset := func() {
		for _, pc := range touched {
			seen[pc] = false
		}
		touched = touched[:0]
	}

	clist = add(clist, 0)
	for _, r := range name {
		reset()
		nlist = nlist[:0]
		for _, pc := range clist {
			in := &prog[pc]
			switch in.op {
			case opChar:
				if in.r != r {
					continue
				}
			case opNotSlash:
				if r == '/' {
					continue
				}
			case opAny:
			default:
				continue
			}
			nlist = add(nlist, in.x)
		}
		if len(nlist) == 0 {
			return false
		}
		clist, nlist = nlist, clist
	}
	for _, pc := range clist {
		if prog[pc].op == opMatch {
			return true
		}
	}
	return false
}

// MatchAny 报告路径是否命中任一模式。
func MatchAny(pats []*Pattern, name string) bool {
	for _, p := range pats {
		if p.Match(name) {
			return true
		}
	}
	return false
}

// Intersect 精确判定两个模式是否存在至少一个同时命中两者的路径。
//
// 做法是在两个 NFA 的状态对上做可达性搜索：ε 转移各自独立推进，
// 消费转移仅在两侧可被同一个 rune 同时满足时推进；能到达（接受态，接受态）即相交。
func Intersect(a, b *Pattern) bool {
	pa, pb := a.prog, b.prog
	nb := len(pb)
	seen := make([]bool, len(pa)*nb)
	type pair struct{ p, q int }
	stack := []pair{{0, 0}}
	seen[0] = true
	push := func(p, q int) {
		if !seen[p*nb+q] {
			seen[p*nb+q] = true
			stack = append(stack, pair{p, q})
		}
	}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		ia, ib := &pa[s.p], &pb[s.q]
		if ia.op == opMatch && ib.op == opMatch {
			return true
		}
		switch ia.op {
		case opJmp:
			push(ia.x, s.q)
			continue
		case opSplit:
			push(ia.x, s.q)
			push(ia.y, s.q)
		}
		switch ib.op {
		case opJmp:
			push(s.p, ib.x)
			continue
		case opSplit:
			push(s.p, ib.x)
			push(s.p, ib.y)
		}
		if compat(ia, ib) {
			push(ia.x, ib.x)
		}
	}
	return false
}

// compat 报告两个消费型指令能否被同一个 rune 同时满足（非消费型指令一律不兼容）。
func compat(ia, ib *instr) bool {
	if !consuming(ia) || !consuming(ib) {
		return false
	}
	switch {
	case ia.op == opAny || ib.op == opAny:
		return true
	case ia.op == opNotSlash && ib.op == opNotSlash:
		return true
	case ia.op == opChar && ib.op == opChar:
		return ia.r == ib.r
	case ia.op == opChar && ib.op == opNotSlash:
		return ia.r != '/'
	case ia.op == opNotSlash && ib.op == opChar:
		return ib.r != '/'
	}
	return false
}

func consuming(i *instr) bool {
	return i.op == opChar || i.op == opNotSlash || i.op == opAny
}

// OverlapLists 返回两组模式中所有两两相交的模式对（按各组内部顺序）。
func OverlapLists(as, bs []*Pattern) [][2]string {
	var out [][2]string
	for _, a := range as {
		for _, b := range bs {
			if Intersect(a, b) {
				out = append(out, [2]string{a.src, b.src})
			}
		}
	}
	return out
}

// Rel 把 target 归一化为相对仓库根 root 的 POSIX 路径。
//
// target 可以是 POSIX 或 Windows 风格；绝对路径直接比对，相对路径先基于 base
// （通常是进程 cwd；base 不在仓库内时退回 root）补全。target 不在 root 之下时 ok=false。
// 比较不区分大小写，并在纯字符串比对失败且路径真实存在时解析符号链接后重试，
// 以兼容 macOS 的 /var → /private/var 与大小写不敏感文件系统。
func Rel(root, base, target string) (rel string, ok bool) {
	root = ToPOSIX(root)
	base = ToPOSIX(base)
	target = ToPOSIX(target)
	if !isAbs(target) {
		anchor := root
		if base != "" {
			if _, inside := relUnder(root, base); inside {
				anchor = base
			}
		}
		target = strings.TrimSuffix(anchor, "/") + "/" + target
	}
	if rel, ok = relUnder(root, target); ok {
		return rel, true
	}
	// 纯字符串比对失败：双方真实存在时解析符号链接后重试（目标文件尚不存在则解析其父目录）
	realRoot, okRoot := resolve(root)
	realTarget, okTarget := resolve(target)
	if okRoot && okTarget {
		rel, ok = relUnder(realRoot, realTarget)
	}
	return rel, ok
}

// resolve 返回解析符号链接后的 POSIX 路径；路径本身不存在时退回解析父目录。
func resolve(p string) (string, bool) {
	if r, err := filepath.EvalSymlinks(filepath.FromSlash(p)); err == nil {
		return ToPOSIX(r), true
	}
	if d, err := filepath.EvalSymlinks(filepath.FromSlash(path.Dir(p))); err == nil {
		return strings.TrimSuffix(ToPOSIX(d), "/") + "/" + path.Base(p), true
	}
	return "", false
}

func isAbs(p string) bool {
	return strings.HasPrefix(p, "/") || len(p) >= 2 && p[1] == ':' && isLetter(p[0])
}

// relUnder 做纯字符串的词法比对（不触碰文件系统），返回相对路径；两者相等时返回 "."。
func relUnder(root, target string) (string, bool) {
	// 统一补前导 / 再 Clean，使盘符路径（C:/x）与 POSIX 路径走同一套词法清洗
	root = strings.TrimSuffix(path.Clean("/"+strings.Trim(root, "/")), "/")
	target = path.Clean("/" + target)
	if root == "" { // root 是文件系统根
		return strings.TrimPrefix(target, "/"), true
	}
	lr, lt := strings.ToLower(root), strings.ToLower(target)
	if lt == lr {
		return ".", true
	}
	if strings.HasPrefix(lt, lr+"/") {
		return target[len(lr)+1:], true
	}
	return "", false
}
