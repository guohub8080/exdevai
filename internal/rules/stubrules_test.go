package rules

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestNoUnfinishedStub(t *testing.T) {
	if !SupportsPathScope("no-unfinished-stub") {
		t.Fatal("no-unfinished-stub 应支持 [rules.<name>] include / exclude")
	}

	repo := seedRepo(t, map[string]string{
		"src/lib.rs": strings.Join([]string{
			"pub fn ok<'a>(s: &'a str) -> &'a str {",
			`    let msg = "todo!() and unimplemented!() inside string";`,
			`    let raw = r#"todo!()"#;`,
			"    // todo!() in line comment",
			"    /* unimplemented!() in block comment */",
			"    let _ = (msg, raw);",
			"    s",
			"}",
			"pub fn bad1() { todo!() }",
			`pub fn bad2() { unimplemented!("later") }`,
			"pub fn allowed() { todo!() } // exdevai:allow-stub",
			"#[cfg(test)]",
			"mod tests {",
			"    fn in_test() { todo!() }",
			"}",
		}, "\n") + "\n",

		"pkg/service.go": strings.Join([]string{
			"package pkg",
			"func ok() {",
			`    _ = "panic(\"TODO\")"`,
			"    // panic(\"TODO\")",
			"    /*\n    panic(\"not implemented\")\n    */",
			`    panic("unexpected nil state")`,
			"}",
			`func bad1() { panic("TODO: wire cache") }`,
			"func bad2() { panic(`Not Implemented yet`) }",
			`func bad3() { panic("未实现") }`,
			`func allowed() { panic("TODO") } // exdevai:allow-stub`,
		}, "\n") + "\n",

		"app/worker.py": strings.Join([]string{
			`"""`,
			`raise NotImplementedError`,
			`"""`,
			"def ok():",
			`    s = "raise NotImplementedError"`,
			"    # raise NotImplementedError",
			"    return s",
			"def bad():",
			`    raise NotImplementedError("finish me")`,
			"def allowed():",
			"    raise NotImplementedError  # exdevai:allow-stub",
		}, "\n") + "\n",

		"web/client.ts": strings.Join([]string{
			"export function ok() {",
			`  const s = 'throw new Error("TODO")';`,
			`  // throw new Error("TODO")`,
			`  if (!s) throw new Error("invalid response");`,
			"  return s;",
			"}",
			`export function bad1() { throw new Error("TODO: retry"); }`,
			`export function bad2() { throw Error('not implemented'); }`,
			"export function bad3() { throw new TypeError(`WIP handler`); }",
			`export function allowed() { throw new Error("TODO"); } // exdevai:allow-stub`,
		}, "\n") + "\n",

		// 测试文件与测试目录一律豁免
		"pkg/service_test.go": "package pkg\nfunc TestX() { panic(\"TODO\") }\n",
		"tests/it.rs":         "fn t() { todo!() }\n",
		"web/client.test.ts":  "throw new Error('TODO');\n",
		"app/test_worker.py":  "raise NotImplementedError\n",
		"benches/bench.rs":    "fn b() { unimplemented!() }\n",
		"examples/demo.rs":    "fn e() { todo!() }\n",
		"docs/notes.md":       "todo!() panic(\"TODO\") raise NotImplementedError\n",
	})

	want := []string{
		"no-unfinished-stub: app/worker.py:9",
		"no-unfinished-stub: pkg/service.go:10",
		"no-unfinished-stub: pkg/service.go:11",
		"no-unfinished-stub: pkg/service.go:12",
		"no-unfinished-stub: src/lib.rs:9",
		"no-unfinished-stub: src/lib.rs:10",
		"no-unfinished-stub: web/client.ts:7",
		"no-unfinished-stub: web/client.ts:8",
		"no-unfinished-stub: web/client.ts:9",
	}
	ok, got := runRules(t, repo, "no-unfinished-stub")
	if ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Fatalf("no-unfinished-stub 命中位置不符: ok=%v\n got: %v\nwant: %v\n输出:\n%s", ok, failLocations(got), want, got)
	}

	// 支持 [rules.no-unfinished-stub] include / exclude 目录过滤
	var out bytes.Buffer
	ok, err := Run(Options{
		Root: repo.Root,
		Out:  &out,
		RuleConfigs: map[string]RuleConfig{
			"no-unfinished-stub": {Include: []string{"src/**"}},
		},
	}, []string{"no-unfinished-stub"})
	if err != nil || ok {
		t.Fatalf("include 过滤 Run = (%v, %v)\n%s", ok, err, out.String())
	}
	wantFiltered := []string{"no-unfinished-stub: src/lib.rs:9", "no-unfinished-stub: src/lib.rs:10"}
	if gotLocs := failLocations(out.String()); !reflect.DeepEqual(gotLocs, wantFiltered) {
		t.Errorf("include 过滤后命中不符: got=%v want=%v", gotLocs, wantFiltered)
	}
}

func TestMatchStubLine(t *testing.T) {
	hits := []struct {
		ext  string
		line string
	}{
		{".rs", "    todo!()"},
		{".rs", `    unimplemented!("missing")`},
		{".go", `	panic("TODO: handle edge")`},
		{".go", `	panic("not yet implemented")`},
		{".go", "	panic(`待实现`)"},
		{".py", "    raise NotImplementedError"},
		{".py", `    raise NotImplementedError("todo")`},
		{".ts", `  throw new Error("TODO: fill")`},
		{".js", `  throw new Error('unimplemented')`},
		{".mjs", "  throw Error(`FIXME: later`)"},
	}
	for _, tc := range hits {
		if reason, ok := MatchStubLine(tc.ext, tc.line); !ok || reason == "" {
			t.Errorf("MatchStubLine(%q, %q) = (%q, %v), 期望命中", tc.ext, tc.line, reason, ok)
		}
	}

	misses := []struct {
		ext  string
		line string
	}{
		{".rs", `    // todo!()`},
		{".rs", `    let x = "todo!()";`},
		{".rs", `    todo!() // exdevai:allow-stub`},
		{".go", `    panic("invalid argument")`},
		{".go", `    // panic("TODO")`},
		{".go", `    msg := "panic(\"TODO\")"`},
		{".go", `    panic("TODO") // exdevai:allow-stub`},
		{".py", `    # raise NotImplementedError`},
		{".py", `    s = "raise NotImplementedError"`},
		{".py", `    raise NotImplementedError  # exdevai:allow-stub`},
		{".ts", `  throw new Error("connection refused")`},
		{".ts", `  /* throw new Error("TODO") */`},
		{".ts", `  * throw new Error("TODO")`},
		{".md", `todo!()`},
	}
	for _, tc := range misses {
		if reason, ok := MatchStubLine(tc.ext, tc.line); ok {
			t.Errorf("MatchStubLine(%q, %q) = (%q, true), 不应误报", tc.ext, tc.line, reason)
		}
	}
}
