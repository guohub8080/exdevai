package rules

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

	// 三条原子规则可独立按需自选，互不串扰
	atomicCases := []struct {
		rule string
		want []string
	}{
		{"ts-pkg-no-publish-registry", []string{"ts-pkg-no-publish-registry: package.json:5"}},
		{"ts-pkg-no-npmrc-registry", []string{"ts-pkg-no-npmrc-registry: .npmrc:1", "ts-pkg-no-npmrc-registry: .npmrc:2", "ts-pkg-no-npmrc-registry: .npmrc:3"}},
		{"ts-pkg-no-link", []string{"ts-pkg-no-link: package.json:8", "ts-pkg-no-link: package.json:12", "ts-pkg-no-link: pnpm-lock.yaml:6", "ts-pkg-no-link: pnpm-workspace.yaml:2"}},
	}
	for _, tc := range atomicCases {
		ok, out := runRules(t, repo, tc.rule)
		if ok || !reflect.DeepEqual(failLocations(out), tc.want) {
			t.Errorf("原子规则 %s: ok=%v got=%v want=%v\n%s", tc.rule, ok, failLocations(out), tc.want, out)
		}
	}
}

// 混合仓库（packages/ 发 TS 包 + webview/ 做前端应用）：单规则 [rules.<name>] 作用域精准隔离。
func TestPerRulePathScopeMixedMonorepo(t *testing.T) {
	repo := seedRepo(t, map[string]string{
		"packages/kit/package.json": `{"name":"@g/kit","version":"0.1.0","dependencies":{"es-toolkit":"1.52.0"}}` + "\n",
		"packages/kit/src/a.ts":     "export const v = x ?? 1\n",
		"webview/package.json":      `{"name":"web","private":true,"dependencies":{"@g/kit":"link:../packages/kit"}}` + "\n",
		"webview/src/app.ts":        "export const w = y ?? 2\n",
	})

	var out bytes.Buffer
	ok, err := Run(Options{
		Root: repo.Root,
		Out:  &out,
		RuleConfigs: map[string]RuleConfig{
			"ts-pkg-verdaccio": {Include: []string{"packages/**"}},
			"ts-no-nullish":    {Exclude: []string{"webview/**"}},
		},
	}, []string{"ts-pkg-verdaccio", "ts-no-nullish"})
	if err != nil || ok {
		t.Fatalf("Run = (%v, %v)\n%s", ok, err, out.String())
	}
	// webview/package.json 的 link: 不被 ts-pkg-verdaccio 报出（作用域限定 packages/**）；
	// ts-no-nullish 仅报 packages/kit/src/a.ts，跳过 webview/**。
	want := []string{"ts-no-nullish: packages/kit/src/a.ts:1"}
	if got := failLocations(out.String()); !reflect.DeepEqual(got, want) {
		t.Fatalf("按规则作用域过滤后命中位置不符: got=%v want=%v\n%s", got, want, out.String())
	}
}

func setFakeHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
}

func TestTSPkgVerdaccioProbe(t *testing.T) {
	repo := seedRepo(t, map[string]string{"package.json": "{\"name\":\"@g/pkg\",\"version\":\"0.1.0\"}\n"})

	// 1. 本地模拟 Verdaccio HTTP /-/ping + 完整 ~/.npmrc（并测试 127.0.0.1 vs localhost 别名互通）
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/-/ping" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	localhostHost := strings.Replace(parsed.Host, "127.0.0.1", "localhost", 1)

	home := t.TempDir()
	setFakeHome(t, home)
	npmrc := "@guohub8080:registry=http://" + localhostHost + "/\n//" + localhostHost + "/:_authToken=local-secret\n"
	if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte(npmrc), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	ok, err := Run(Options{
		Root: repo.Root,
		Out:  &out,
		RuleConfigs: map[string]RuleConfig{
			"ts-pkg-verdaccio-probe": {URL: srv.URL},
		},
	}, []string{"ts-pkg-verdaccio-probe"})
	if err != nil || !ok {
		t.Fatalf("本地 Verdaccio 在线且 ~/.npmrc 就绪时应通过: (%v, %v)\n%s", ok, err, out.String())
	}
	if !strings.Contains(out.String(), "本地 Verdaccio 在线") {
		t.Errorf("通过时应输出在线确认:\n%s", out.String())
	}

	// 2. ~/.npmrc 缺少认证 token → 报 ~/.npmrc 缺失认证
	if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte("@guohub8080:registry=http://"+localhostHost+"/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	ok, err = Run(Options{
		Root:        repo.Root,
		Out:         &out,
		RuleConfigs: map[string]RuleConfig{"ts-pkg-verdaccio-probe": {URL: srv.URL}},
	}, []string{"ts-pkg-verdaccio-probe"})
	if err != nil || ok || !strings.Contains(out.String(), "认证配置") {
		t.Errorf("缺 token 应失败并提示认证配置: (%v, %v)\n%s", ok, err, out.String())
	}

	// 3. 本地服务不可达（关闭服务器）→ 报未响应
	closedURL := srv.URL
	srv.Close()
	if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte(npmrc), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	ok, err = Run(Options{
		Root:        repo.Root,
		Out:         &out,
		RuleConfigs: map[string]RuleConfig{"ts-pkg-verdaccio-probe": {URL: closedURL}},
	}, []string{"ts-pkg-verdaccio-probe"})
	if err != nil || ok || !strings.Contains(out.String(), "本地 Verdaccio 未响应") {
		t.Errorf("服务未启动应失败并提示未响应: (%v, %v)\n%s", ok, err, out.String())
	}

	// 4. CI 环境下即使服务不可达也自动跳过并放行
	t.Setenv("CI", "true")
	out.Reset()
	ok, err = Run(Options{
		Root:        repo.Root,
		Out:         &out,
		RuleConfigs: map[string]RuleConfig{"ts-pkg-verdaccio-probe": {URL: closedURL}},
	}, []string{"ts-pkg-verdaccio-probe"})
	if err != nil || !ok || !strings.Contains(out.String(), "检测到 CI 环境，自动跳过") {
		t.Errorf("CI 环境应自动跳过探测并放行: (%v, %v)\n%s", ok, err, out.String())
	}
}
