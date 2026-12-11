package rules

import (
	"reflect"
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
