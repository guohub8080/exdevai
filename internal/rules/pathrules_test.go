package rules

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestGoPathStdlib(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"bad.go": `package sample

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
)

func bad(dir, name string) {
	_, _ = os.Open("../../a/b")
	_, _ = os.OpenFile("testdata/foo.json", os.O_RDONLY, 0)
	_, _ = os.ReadFile(dir + "/a")
	_ = os.WriteFile(dir+"\\b.txt", []byte("ok"), 0o644)
	_, _ = os.Create(fmt.Sprintf("%s/%s", dir, name))
	_, _ = os.Stat(fmt.Sprintf("%s\\sub", dir))
	_, _ = os.Lstat("a/b")
	_, _ = os.ReadDir(dir + "/" + name)
	_ = os.Mkdir("sub/dir", 0o755)
	_ = os.MkdirAll(dir+"/nested", 0o755)
	_ = os.Remove("x/y")
	_ = os.RemoveAll(fmt.Sprintf("%s/tmp", dir))
	_ = os.Chdir("../sibling")
	_ = filepath.Walk("dir/sub", nil)
	_ = filepath.WalkDir(dir+"/sub", nil)
}

func good(dir, name string) {
	// 非路径与合法调用：零误报
	const url = "https://example.com/a/b"
	const mime = "text/xml"
	const timeSig = "4/4"
	_ = url + mime + timeSig
	_, _ = os.ReadFile("README.md")
	_, _ = os.Stat("/")
	_, _ = os.ReadDir(".")
	_ = os.Chdir("..")
	_, _ = os.ReadFile(name)
	_, _ = os.ReadFile(name + ".json")
	_, _ = os.ReadFile(fmt.Sprintf("%s.json", name))
	_, _ = os.ReadFile(filepath.Join(dir, "testdata/foo.json"))
	_, _ = os.ReadFile(path.Join("a", "b"))
	_ = os.WriteFile("out.txt", []byte("text/xml 4/4 a/b"), 0o644)
	// os.ReadFile("commented/path")
	/* os.Open(dir + "/block-comment") */
	_, _ = os.ReadFile("exempt/path.json") // exdevai:allow-path
	_, _ = os.ReadFile(
		"exempt/multiline.json", // exdevai:allow-path
	)
}
`,
		"alias.go": `package sample

import (
	myfmt "fmt"
	myos "os"
	fp "path/filepath"
)

func aliased(dir string) {
	_, _ = myos.ReadFile(myfmt.Sprintf("%s/%s", dir, "x"))
	_ = fp.WalkDir("a/b", nil)
	_, _ = myos.ReadFile(fp.Join(dir, "x"))
}
`,
		"shadow.go": `package sample

import os "example.com/custom/os"

func shadowed() {
	os.ReadFile("not/stdlib")
}
`,
	})

	want := []string{
		"go-path-stdlib: alias.go:10",
		"go-path-stdlib: alias.go:11",
		"go-path-stdlib: bad.go:11",
		"go-path-stdlib: bad.go:12",
		"go-path-stdlib: bad.go:13",
		"go-path-stdlib: bad.go:14",
		"go-path-stdlib: bad.go:15",
		"go-path-stdlib: bad.go:16",
		"go-path-stdlib: bad.go:17",
		"go-path-stdlib: bad.go:18",
		"go-path-stdlib: bad.go:19",
		"go-path-stdlib: bad.go:20",
		"go-path-stdlib: bad.go:21",
		"go-path-stdlib: bad.go:22",
		"go-path-stdlib: bad.go:23",
		"go-path-stdlib: bad.go:24",
		"go-path-stdlib: bad.go:25",
	}
	ok, got := runRules(t, repo, "go-path-stdlib")
	if ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Fatalf("go-path-stdlib 命中不符: ok=%v\ngot:  %v\nwant: %v\n完整输出:\n%s", ok, failLocations(got), want, got)
	}
	if !strings.Contains(got, "filepath.Join") || !strings.Contains(got, "path.Join") {
		t.Errorf("错误提示应引导使用 filepath.Join / path.Join:\n%s", got)
	}
}

func TestPyPathStdlib(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"app.py": `import io
import os
from pathlib import Path

def bad(base, name):
    open(base + "/a.txt", encoding="utf-8")
    io.open(base + "\\b.txt", encoding="utf-8")
    open(f"{base}/{name}/c.txt", encoding="utf-8")
    open(rf"{base}\d.txt", encoding="utf-8")
    open("{}/{}".format(base, name), encoding="utf-8")
    open("%s/%s" % (base, name), encoding="utf-8")
    os.listdir(base + "/sub")
    os.makedirs(f"{base}/out", exist_ok=True)
    os.mkdir("{}/d".format(base))
    os.remove("%s/old" % base)
    os.unlink(base + r"\tmp")
    os.stat(path=f"{base}/{name}")

def good(base, name, zipfile_obj, custom):
    url = f"https://example.com/{base}/{name}"
    mime = "text/xml"
    sig = "4/4"
    open(Path(base) / name / "c.txt", encoding="utf-8")
    open(os.path.join(base, name), encoding="utf-8")
    open(f"{name}.json", encoding="utf-8")
    open(f"{1 / 2}", encoding="utf-8")
    open(name + ".txt", encoding="utf-8")
    open(name + "\n", encoding="utf-8")
    open("plain.txt", encoding="utf-8").write(f"{base}/{name}")
    zipfile_obj.open(base + "/entry")
    custom.os.stat(base + "/entry")
    # open(base + "/commented")
    doc = """open(f"{base}/in-docstring")"""
    open(base + "/exempt", encoding="utf-8")  # exdevai:allow-path
    os.stat(
        f"{base}/exempt-multi"  # exdevai:allow-path
    )
    return url, mime, sig, doc
`,
	})

	want := []string{
		"py-path-stdlib: app.py:6",
		"py-path-stdlib: app.py:7",
		"py-path-stdlib: app.py:8",
		"py-path-stdlib: app.py:9",
		"py-path-stdlib: app.py:10",
		"py-path-stdlib: app.py:11",
		"py-path-stdlib: app.py:12",
		"py-path-stdlib: app.py:13",
		"py-path-stdlib: app.py:14",
		"py-path-stdlib: app.py:15",
		"py-path-stdlib: app.py:16",
		"py-path-stdlib: app.py:17",
	}
	ok, got := runRules(t, repo, "py-path-stdlib")
	if ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Fatalf("py-path-stdlib 命中不符: ok=%v\ngot:  %v\nwant: %v\n完整输出:\n%s", ok, failLocations(got), want, got)
	}
	if !strings.Contains(got, "pathlib.Path") || !strings.Contains(got, "os.path.join") {
		t.Errorf("错误提示应引导使用 pathlib.Path 或 os.path.join:\n%s", got)
	}
}

func TestRustPathStdlib(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"src/lib.rs": `use std::fs::{self, File};
use std::path::{Path, PathBuf};

fn bad<'a>(dir: &'a str, name: &'a str) {
    let _ = fs::read(format!("{}/a.txt", dir));
    let _ = std::fs::read_to_string(&format!("{}/{}", dir, name));
    let _ = fs::write(format!("{}\\b.txt", dir), b"ok");
    let _ = fs::read_dir(format!(r"{}\sub", dir));
    let _ = fs::create_dir(dir.to_owned() + "/new");
    let _ = fs::create_dir_all(&(dir.to_owned() + "\\nested"));
    let _ = fs::remove_file(format!("{}/old", dir).as_str());
    let _ = fs::remove_dir_all(format!("{}/dir", dir));
    let _ = fs::metadata(dir.to_string() + "/meta");
    let _ = File::open(format!("{}/f.bin", dir));
    let _ = std::fs::File::create(dir.to_owned() + "/out.bin");
}

fn good<'a>(dir: &'a Path, name: &'a str) {
    let _url = format!("https://example.com/{}/{}", "a", name);
    let _mime = "text/xml";
    let _sig = "4/4";
    let _ = fs::read(Path::new(dir).join(name));
    let _ = fs::read_to_string(PathBuf::from(dir).join("a.txt"));
    let _ = fs::write(dir.join("out.txt"), format!("text/xml {}", name));
    let _ = File::open(format!("{}.json", name));
    let _ = fs::read(name.to_owned() + ".txt");
    let _raw = r#"fs::read(format!("{}/raw", dir))"#;
    // fs::read(format!("{}/line-comment", dir));
    /* nested /* comment */ fs::read(format!("{}/block-comment", dir)); */
    let _ = fs::read(format!("{}/exempt", name)); // exdevai:allow-path
}
`,
	})

	want := []string{
		"rust-path-stdlib: src/lib.rs:5",
		"rust-path-stdlib: src/lib.rs:6",
		"rust-path-stdlib: src/lib.rs:7",
		"rust-path-stdlib: src/lib.rs:8",
		"rust-path-stdlib: src/lib.rs:9",
		"rust-path-stdlib: src/lib.rs:10",
		"rust-path-stdlib: src/lib.rs:11",
		"rust-path-stdlib: src/lib.rs:12",
		"rust-path-stdlib: src/lib.rs:13",
		"rust-path-stdlib: src/lib.rs:14",
		"rust-path-stdlib: src/lib.rs:15",
	}
	ok, got := runRules(t, repo, "rust-path-stdlib")
	if ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Fatalf("rust-path-stdlib 命中不符: ok=%v\ngot:  %v\nwant: %v\n完整输出:\n%s", ok, failLocations(got), want, got)
	}
	if !strings.Contains(got, "Path::new") || !strings.Contains(got, "PathBuf") {
		t.Errorf("错误提示应引导使用 Path::new / PathBuf:\n%s", got)
	}
}

func TestTSPathStdlib(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"src/io.ts": `import fs from 'node:fs';
import fsPromises from 'node:fs/promises';
import path from 'node:path';

export async function bad(dir: string, name: string) {
  fs.readFileSync(` + "`${dir}/file.txt`" + `, 'utf8');
  await fsPromises.readFile(` + "`${dir}\\\\file.txt`" + `, 'utf8');
  fs.writeFileSync(dir + '/out.txt', 'data');
  await fs.promises.appendFile(dir + '/' + name, 'x');
  fs.readdirSync(` + "`${dir}/sub`" + `);
  fs.mkdirSync(dir + "\\\\nested", { recursive: true });
  fs.rmSync(` + "`${dir}/old`" + `, { force: true });
  fs.unlinkSync(dir + '/tmp');
  fs.statSync(` + "`${dir}/${name}`" + `);
  fs.existsSync(dir + '/check');
  fs.createReadStream(` + "`${dir}/in.bin`" + `);
  fs.createWriteStream(dir + '/out.bin');
}

export async function good(dir: string, name: string, ratio: number, wrapper: { fs: typeof fs }) {
  const url = ` + "`https://example.com/${dir}/${name}`" + `;
  const mime = 'text/xml';
  const sig = '4/4';
  const re = /fs\.readFileSync\(` + "`${a}\\/b`" + `\)/;
  fs.readFileSync(path.join(dir, 'file.txt'), 'utf8');
  await fsPromises.writeFile(path.resolve(dir, name), ` + "`${dir}/${name}`" + `);
  fs.readFileSync(` + "`${name}.json`" + `, 'utf8');
  fs.readFileSync(` + "`${ratio / 2}.txt`" + `);
  fs.readFileSync(name + '.json');
  fs.readFileSync(name + '\n');
  wrapper.fs.readFileSync(` + "`${dir}/not-node-fs`" + `);
  // fs.readFileSync(` + "`${dir}/commented`" + `);
  /* fs.writeFileSync(dir + '/block', 'x'); */
  fs.readFileSync(` + "`${dir}/exempt`" + `); // exdevai:allow-path
  return [url, mime, sig, re];
}
`,
		"src/ui.tsx": `import fs from 'node:fs';
export const load = (d: string) => fs.readFileSync(` + "`${d}/a.tsx`" + `);
`,
		"scripts/run.mjs": `import fs from 'node:fs';
fs.existsSync(base + '/run');
`,
		"scripts/legacy.cjs": `const fs = require('node:fs');
fs.mkdirSync(base + '/legacy');
`,
		"scripts/plain.js": `const fs = require('node:fs');
fs.statSync(base + '/plain');
`,
	})

	want := []string{
		"ts-path-stdlib: scripts/legacy.cjs:2",
		"ts-path-stdlib: scripts/plain.js:2",
		"ts-path-stdlib: scripts/run.mjs:2",
		"ts-path-stdlib: src/io.ts:6",
		"ts-path-stdlib: src/io.ts:7",
		"ts-path-stdlib: src/io.ts:8",
		"ts-path-stdlib: src/io.ts:9",
		"ts-path-stdlib: src/io.ts:10",
		"ts-path-stdlib: src/io.ts:11",
		"ts-path-stdlib: src/io.ts:12",
		"ts-path-stdlib: src/io.ts:13",
		"ts-path-stdlib: src/io.ts:14",
		"ts-path-stdlib: src/io.ts:15",
		"ts-path-stdlib: src/io.ts:16",
		"ts-path-stdlib: src/io.ts:17",
		"ts-path-stdlib: src/ui.tsx:2",
	}
	ok, got := runRules(t, repo, "ts-path-stdlib")
	if ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Fatalf("ts-path-stdlib 命中不符: ok=%v\ngot:  %v\nwant: %v\n完整输出:\n%s", ok, failLocations(got), want, got)
	}
	if !strings.Contains(got, "path.join") || !strings.Contains(got, "path.resolve") {
		t.Errorf("错误提示应引导使用 path.join / path.resolve:\n%s", got)
	}
}

func TestNoManualPathConcatAggregateAndPerRuleScope(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"a.go":            "package a\nimport \"os\"\nfunc f() { os.ReadFile(\"a/b\") }\n",
		"b.py":            "open(d + '/x', encoding='utf-8')\n",
		"c.rs":            "fn f(d: &str) { let _ = fs::read(format!(\"{}/x\", d)); }\n",
		"d.ts":            "fs.readFileSync(`${d}/x`);\n",
		"vendor_dir/e.go": "package e\nimport \"os\"\nfunc f() { os.ReadFile(\"v/x\") }\n",
		"vendor_dir/f.ts": "fs.readFileSync(`${d}/v`);\n",
	})

	// 聚合规则一次启用等价 4 条原子规则
	wantAll := []string{
		"no-manual-path-concat: a.go:3",
		"no-manual-path-concat: b.py:1",
		"no-manual-path-concat: c.rs:1",
		"no-manual-path-concat: d.ts:1",
		"no-manual-path-concat: vendor_dir/e.go:3",
		"no-manual-path-concat: vendor_dir/f.ts:1",
	}
	ok, got := runRules(t, repo, "no-manual-path-concat")
	if ok || !reflect.DeepEqual(failLocations(got), wantAll) {
		t.Fatalf("聚合规则命中不符: ok=%v\ngot:  %v\nwant: %v\n%s", ok, failLocations(got), wantAll, got)
	}

	// 支持 [rules.<name>] 的 include / exclude 过滤
	var out bytes.Buffer
	ok, err := Run(Options{
		Root: repo.Root,
		Out:  &out,
		RuleConfigs: map[string]RuleConfig{
			"no-manual-path-concat": {Exclude: []string{"vendor_dir/**"}},
			"go-path-stdlib":        {Include: []string{"vendor_dir/**"}},
		},
	}, []string{"no-manual-path-concat", "go-path-stdlib"})
	if err != nil || ok {
		t.Fatalf("带目录过滤的 Run = (%v, %v)\n%s", ok, err, out.String())
	}
	wantScoped := []string{
		"no-manual-path-concat: a.go:3",
		"no-manual-path-concat: b.py:1",
		"no-manual-path-concat: c.rs:1",
		"no-manual-path-concat: d.ts:1",
		"go-path-stdlib: vendor_dir/e.go:3",
	}
	if locs := failLocations(out.String()); !reflect.DeepEqual(locs, wantScoped) {
		t.Fatalf("目录过滤后命中不符: got=%v want=%v\n%s", locs, wantScoped, out.String())
	}
}
