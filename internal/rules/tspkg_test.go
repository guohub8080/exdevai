package rules

import (
	"reflect"
	"strings"
	"testing"
)

func TestTSPkgVerdaccioPass(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"package.json": `{
  "name": "@guohub8080/sample-pkg",
  "version": "0.1.0",
  "dependencies": {
    "es-toolkit": "1.52.0"
  },
  "peerDependencies": {
    "react": ">=19.0.0"
  }
}
`,
		// private 子包（如 playground / template / webview）即使含 publishConfig 也不算发包对象
		"template/package.json": `{
  "name": "sample-template",
  "private": true,
  "publishConfig": {
    "registry": "https://npm.pkg.github.com"
  },
  "dependencies": {
    "@guohub8080/sample-pkg": "0.1.0"
  }
}
`,
		// 仅注释或公共镜像的 .npmrc 允许通过；显式行内豁免也通过
		".npmrc": "# 本地走 ~/.npmrc 的 Verdaccio\n; 旧配置已移除\nregistry=https://registry.npmmirror.com\n@exempt:registry=https://example.com # exdevai:allow-ts-pkg-verdaccio\n",
		"pnpm-workspace.yaml": "packages:\n  - '.'\n# 不再使用 link:../other\n",
		"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      es-toolkit:\n        specifier: 1.52.0\n        version: 1.52.0\n",
	})

	ok, got := runRules(t, repo, "ts-pkg-verdaccio")
	if !ok {
		t.Fatalf("合法 TS 包仓应通过 ts-pkg-verdaccio，实际输出:\n%s", got)
	}
}

func TestTSPkgVerdaccioFindings(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"package.json": "{\n" +
			"  \"name\": \"@guohub8080/bad-pkg\",\n" +
			"  \"version\": \"0.1.0\",\n" +
			"  \"publishConfig\": {\n" +
			"    \"registry\": \"https://npm.pkg.github.com\"\n" +
			"  },\n" +
			"  \"dependencies\": {\n" +
			"    \"@guohub8080/dep-a\": \"link:../dep-a\"\n" +
			"  },\n" +
			"  \"pnpm\": {\n" +
			"    \"overrides\": {\n" +
			"      \"@guohub8080/dep-b\": \"link:../../dep-b\"\n" +
			"    }\n" +
			"  }\n" +
			"}\n",
		".npmrc": "@guohub8080:registry=https://npm.pkg.github.com\r\n" +
			"//localhost:4873/:_authToken=secret-token\r\n" +
			"registry=http://localhost:4873/\r\n",
		"pnpm-workspace.yaml": "overrides:\n" +
			"  '@guohub8080/dep-a': link:../dep-a\n" +
			"  '@guohub8080/allowed': link:../allowed # exdevai:allow-ts-pkg-verdaccio\n",
		"pnpm-lock.yaml": "importers:\n" +
			"  .:\n" +
			"    dependencies:\n" +
			"      '@guohub8080/dep-a':\n" +
			"        specifier: 0.1.0\n" +
			"        version: link:../dep-a\n" +
			"      permalink:\n" +
			"        version: 1.0.0\n",
	})

	want := []string{
		"ts-pkg-verdaccio: .npmrc:1",
		"ts-pkg-verdaccio: .npmrc:2",
		"ts-pkg-verdaccio: .npmrc:3",
		"ts-pkg-verdaccio: package.json:5",
		"ts-pkg-verdaccio: package.json:8",
		"ts-pkg-verdaccio: package.json:12",
		"ts-pkg-verdaccio: pnpm-lock.yaml:6",
		"ts-pkg-verdaccio: pnpm-workspace.yaml:2",
	}
	ok, got := runRules(t, repo, "ts-pkg-verdaccio")
	if ok || !reflect.DeepEqual(failLocations(got), want) {
		t.Fatalf("Run = (%v)\n命中位置: %v\n期望位置: %v\n完整输出:\n%s", ok, failLocations(got), want, got)
	}
	for _, kw := range []string{"publishConfig.registry", "Verdaccio", "认证凭据", "作用域源"} {
		if !strings.Contains(got, kw) {
			t.Errorf("错误提示应包含 %q:\n%s", kw, got)
		}
	}
}
