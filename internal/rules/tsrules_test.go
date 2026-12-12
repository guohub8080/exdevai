package rules

import (
	"reflect"
	"strings"
	"testing"
)

func TestTSRules(t *testing.T) {
	cases := []struct {
		rule string
		file string
		src  string
		want []string // "文件:行"
	}{
		{"ts-no-lodash", "a.ts", "import _ from 'lodash'\nimport x from \"lodash/get\"\nimport { y } from 'lodash-es'\nimport u from 'underscore'\nconst z = require('lodash')\nimport ok from 'es-toolkit/compat'\n",
			[]string{"a.ts:1", "a.ts:2", "a.ts:3", "a.ts:4", "a.ts:5"}},
		{"ts-no-lodash", "a.ts", "import _ from 'lodash' // exdevai:allow-ts-no-lodash\n// import _ from 'lodash'\n/* import _ from 'lodash' */\n", nil},
		{"ts-no-lodash", "a.py", "import lodash\nfrom 'lodash'\n", nil},
		{"ts-no-typeof", "a.ts", "if (typeof x === 'string') {}\nif (x !== typeof y) {}\ntype T = typeof foo\nconst k: keyof typeof obj = 'a'\n",
			[]string{"a.ts:1", "a.ts:2"}},
		{"ts-no-typeof", "a.ts", "if (typeof x === 'string') {} // exdevai:allow-ts-no-typeof\n// typeof x === 'a'\n", nil},
		{"ts-no-not-isnil", "a.tsx", "if (!isNil(x)) {}\nif (! isNil (x)) {}\nif (isNotNil(x)) {}\nif (isNil(x)) {}\n",
			[]string{"a.tsx:1", "a.tsx:2"}},
		{"ts-no-nullish", "a.ts", "const a = b ?? 1\nc ??= 2\nconst d = e?.f\n// x ?? y\nconst s = 'a ?? b'\n/* a ?? b */\nconst t = `a ?? b`\n",
			[]string{"a.ts:1", "a.ts:2"}},
		{"ts-no-nullish", "a.ts", "/*\n a ?? b\n*/\nconst x = y ?? 1 // exdevai:allow-ts-no-nullish\n", nil},
		{"ts-no-nil-compare", "a.ts", "if (x === undefined) {}\nif (x !== null) {}\nif (null == x) {}\nif (x != undefined) {}\nconst a = null\nlet b: string | undefined\n",
			[]string{"a.ts:1", "a.ts:2", "a.ts:3", "a.ts:4"}},
		{"ts-no-undefined-assign", "a.ts", "this.a = undefined\nlet b = undefined\nconst c = x === undefined\nlet d: string | undefined = void 0\nconst f = () => undefined\nlet g: A<T = undefined>\n",
			[]string{"a.ts:1", "a.ts:2", "a.ts:6"}},
		{"ts-es-toolkit-import", "a.ts", "import { isNil } from 'es-toolkit'\nimport { isNil as n, defaultTo } from 'es-toolkit/compat'\nimport { defaultTo, isArray, has } from 'es-toolkit/compat'\nimport { isNil } from 'es-toolkit/predicate'\nimport {\n  isString,\n  has,\n} from 'es-toolkit/compat'\n",
			[]string{"a.ts:1", "a.ts:2", "a.ts:5"}},
		{"ts-es-toolkit-import", "a.ts", "import { isNil } from 'es-toolkit' // exdevai:allow-ts-es-toolkit-import\n", nil},
	}
	for _, c := range cases {
		repo := seedRepo(t, map[string]string{c.file: c.src})
		ok, out := runRules(t, repo, c.rule)
		var want []string
		for _, w := range c.want {
			want = append(want, c.rule+": "+w)
		}
		if got := failLocations(out); !reflect.DeepEqual(got, want) || ok != (len(want) == 0) {
			t.Errorf("%s on %q:\n got %v (ok=%v)\nwant %v\n输出:\n%s", c.rule, c.src, got, ok, want, out)
		}
	}
}

func TestTSRulesCRLFAndNonTS(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"a.ts":    "const a = b ?? 1\r\nconst c = d ?? 2\r\n",
		"a.go":    "x := a ?? b\n",
		"b.d.txt": "a ?? b\n",
	})
	_, out := runRules(t, repo, "ts-no-nullish")
	want := []string{"ts-no-nullish: a.ts:1", "ts-no-nullish: a.ts:2"}
	if got := failLocations(out); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestTSRulesRegexLiteral(t *testing.T) {
	t.Run("用例1: 真实复现正则内三反引号不吞后续违规", func(t *testing.T) {
		src := strings.Join([]string{
			"const m = /^```(.*)$/.exec(lines[i])",
			"if (m) {",
			"  open = undefined",
			"  if (!isNil(x)) {",
			"    const v = a ?? b",
			"  }",
			"}",
		}, "\n") + "\n"
		repo := seedRepo(t, map[string]string{"docs-examples.test.ts": src})
		ok, out := runRules(t, repo, "ts-no-undefined-assign", "ts-no-not-isnil", "ts-no-nullish")
		want := []string{
			"ts-no-undefined-assign: docs-examples.test.ts:3",
			"ts-no-not-isnil: docs-examples.test.ts:4",
			"ts-no-nullish: docs-examples.test.ts:5",
		}
		if ok || !reflect.DeepEqual(failLocations(out), want) {
			t.Errorf("正则含三反引号后应检出全部后续违规: ok=%v got=%v want=%v\n输出:\n%s", ok, failLocations(out), want, out)
		}
	})

	t.Run("用例2: 正则含引号/块注释起止/字符类斜杠/转义斜杠且内部字面量不误报", func(t *testing.T) {
		src := strings.Join([]string{
			`const q = /['"]/g`,
			`const c = /\/\*[\s\S]*?\*\//`,
			`const cls = /[a/b]/`,
			`const esc = /a\/b/`,
			`const inner = /typeof x === 'a' ?? !isNil(x) = undefined/`,
			`const after = a ?? b`,
		}, "\n") + "\n"
		repo := seedRepo(t, map[string]string{"regex.ts": src})
		ok, out := runRules(t, repo, "ts-no-typeof", "ts-no-not-isnil", "ts-no-nullish", "ts-no-undefined-assign")
		want := []string{"ts-no-nullish: regex.ts:6"}
		if ok || !reflect.DeepEqual(failLocations(out), want) {
			t.Errorf("正则内部字面量不应误报且不得破坏后续扫描: ok=%v got=%v want=%v\n输出:\n%s", ok, failLocations(out), want, out)
		}
		// noComment 视图原样保留正则字面量，仅 code 视图抹空正则内容
		nc, cd := stripTS(strings.Split(strings.TrimSuffix(src, "\n"), "\n"))
		if nc[1] != `const c = /\/\*[\s\S]*?\*\//` {
			t.Errorf("noComment 应原样保留正则字面量，实际: %q", nc[1])
		}
		if strings.Contains(cd[4], "??") || strings.Contains(cd[4], "typeof") || strings.Contains(cd[4], "undefined") {
			t.Errorf("code 视图应抹空正则内容，实际: %q", cd[4])
		}
	})

	t.Run("用例3: 普通除法与除法后字符串/正则不误判导致漏报", func(t *testing.T) {
		src := strings.Join([]string{
			`const ratio = a / b / c; const v1 = x ?? 1`,
			`const x = arr[0] / 2; const v2 = y ?? 2`,
			`const y = fn() / 2; const v3 = z ?? 3`,
			`const z = i++ / 2; const v4 = w ?? 4`,
			`const s = a / b + "x ?? y"; const v5 = p ?? 5`,
			`const r = a / b + /foo` + "`" + `bar/.source`,
			`open = undefined`,
		}, "\n") + "\n"
		repo := seedRepo(t, map[string]string{"div.ts": src})
		ok, out := runRules(t, repo, "ts-no-nullish", "ts-no-undefined-assign")
		want := []string{
			"ts-no-nullish: div.ts:1",
			"ts-no-nullish: div.ts:2",
			"ts-no-nullish: div.ts:3",
			"ts-no-nullish: div.ts:4",
			"ts-no-nullish: div.ts:5",
			"ts-no-undefined-assign: div.ts:7",
		}
		if ok || !reflect.DeepEqual(failLocations(out), want) {
			t.Errorf("除法场景命中不符: ok=%v got=%v want=%v\n输出:\n%s", ok, failLocations(out), want, out)
		}
	})

	t.Run("用例4: 关键字与行首/箭头后正则、未闭合容错与成员名除法", func(t *testing.T) {
		src := strings.Join([]string{
			"function f() { return /foo`bar/ }",
			"switch (x) { case /\"/: break }",
			"const g = () => /a`b/",
			"const h = 1",
			"/^```/.test(s)",
			"const bad = obj.return / 2; const v1 = a ?? 1",
			"const broken = /unclosed",
			"open = undefined",
		}, "\n") + "\n"
		repo := seedRepo(t, map[string]string{"kw.ts": src})
		ok, out := runRules(t, repo, "ts-no-nullish", "ts-no-undefined-assign")
		want := []string{
			"ts-no-nullish: kw.ts:6",
			"ts-no-undefined-assign: kw.ts:8",
		}
		if ok || !reflect.DeepEqual(failLocations(out), want) {
			t.Errorf("关键字后正则与容错场景命中不符: ok=%v got=%v want=%v\n输出:\n%s", ok, failLocations(out), want, out)
		}
	})
}
