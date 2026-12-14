package knowledgebase

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateForPublishPassesAllBuiltinCards(t *testing.T) {
	fsys := BuiltinFS()
	cards, err := listCardsFS(fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cards {
		raw, err := fs.ReadFile(fsys, c.ID+".md")
		if err != nil {
			t.Fatal(err)
		}
		norm, findings, err := ValidateForPublish(c.ID, raw)
		if err != nil || len(findings) > 0 {
			t.Errorf("内置卡 %s.md 应通过安检: err=%v, findings=%v", c.ID, err, findings)
		}
		if !bytes.Equal(norm, raw) {
			t.Errorf("内置卡 %s.md 应已是规范 LF", c.ID)
		}
	}
}

func TestValidateForPublishDetectsLeaksAndBadFormat(t *testing.T) {
	// 非法 id 返回 UsageError
	if _, _, err := ValidateForPublish("../bad", []byte("x")); err == nil || !isUsageErr(err) {
		t.Fatalf("非法 id 应返回 UsageError: %v", err)
	}
	// 非 UTF-8 返回阻断项
	if _, findings, err := ValidateForPublish("bad-utf8", []byte{0xff, 0xfe}); err != nil || len(findings) == 0 {
		t.Errorf("非 UTF-8 应产出 findings: (%v, %v)", findings, err)
	}

	// 各类泄密与规范违规应全部抓出
	leaky := strings.Join([]string{
		"---",
		"id: wrong-id",
		"title: \"\"",
		"tags: []",
		"---",
		"",
		"不要在正文写 kb 简拼",
		"token1: ghp_1234567890abcdefghij1234567890",
		"token2: AKIAIOSFODNN7EXAMPLE",
		"token3: sk-proj-abcdefghijklmnopqrstuvwxyz123456",
		"-----BEGIN RSA PRIVATE KEY-----",
		"//localhost:4873/:_authToken=npm_RealSecretToken999",
		"本机路径 /Users/guo/project 和 C:\\Users\\pop\\code",
		"安全占位 /Users/someone/a 与 C:\\Users\\<user>\\b 与 _authToken=<local-token>",
	}, "\r\n")
	norm, findings, err := ValidateForPublish("my-card", []byte(leaky))
	if err != nil {
		t.Fatalf("意外 error: %v", err)
	}
	if bytes.Contains(norm, []byte("\r")) {
		t.Error("ValidateForPublish 应将 CRLF 规范化为 LF")
	}
	joined := strings.Join(findings, "\n")
	for _, want := range []string{
		"不一致", "title", "tags", "created",
		"简拼", "GitHub 凭据", "AWS Access Key", "API Key", "私钥头",
		"npm _authToken", "/Users/guo/", `Users\pop`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("安检结果缺少 %q:\n%s", want, joined)
		}
	}
	// 占位符行（第 14 行）不应误报
	if strings.Contains(joined, "第 14 行") {
		t.Errorf("安全占位符行不应被误报:\n%s", joined)
	}
}

func TestResolveSharedRepoAndToken(t *testing.T) {
	noEnv := func(string) string { return "" }
	if got, err := ResolveSharedRepo("", noEnv); err != nil || got != DefaultSharedRepo {
		t.Errorf("默认仓库 = (%q, %v)", got, err)
	}
	if got, err := ResolveSharedRepo("", func(k string) string {
		if k == EnvSharedRepo {
			return "alice/my-exdevai"
		}
		return ""
	}); err != nil || got != "alice/my-exdevai" {
		t.Errorf("环境变量仓库 = (%q, %v)", got, err)
	}
	if got, err := ResolveSharedRepo("bob/fork", func(string) string { return "alice/my-exdevai" }); err != nil || got != "bob/fork" {
		t.Errorf("显式 --repo 应优先 = (%q, %v)", got, err)
	}
	for _, bad := range []string{"onlyone", "a/b/c", "../evil/repo", "bad repo/name"} {
		if _, err := ResolveSharedRepo(bad, noEnv); err == nil || !isUsageErr(err) {
			t.Errorf("非法 repo %q 应返回 UsageError: %v", bad, err)
		}
	}

	ctx := context.Background()
	ghCalled := false
	fakeGH := func(context.Context) (string, error) {
		ghCalled = true
		return "tok-from-gh", nil
	}
	if tok, err := ResolveGitHubToken(ctx, "tok-explicit", noEnv, fakeGH); err != nil || tok != "tok-explicit" || ghCalled {
		t.Errorf("显式 token 优先: (%q, %v, ghCalled=%v)", tok, err, ghCalled)
	}
	if tok, err := ResolveGitHubToken(ctx, "", func(k string) string {
		if k == "GITHUB_TOKEN" {
			return "tok-env"
		}
		return ""
	}, fakeGH); err != nil || tok != "tok-env" || ghCalled {
		t.Errorf("GITHUB_TOKEN 优先: (%q, %v, ghCalled=%v)", tok, err, ghCalled)
	}
	if tok, err := ResolveGitHubToken(ctx, "", noEnv, fakeGH); err != nil || tok != "tok-from-gh" || !ghCalled {
		t.Errorf("回退 gh auth token: (%q, %v, ghCalled=%v)", tok, err, ghCalled)
	}
	if _, err := ResolveGitHubToken(ctx, "", noEnv, func(context.Context) (string, error) {
		return "", errors.New("not logged in")
	}); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Errorf("无凭据应给出明确提示: %v", err)
	}
}

func TestPublishDirectCreateUpdateAndIdempotent(t *testing.T) {
	o, out, _ := newStore(t)
	if err := Add(o, AddOptions{
		ID: "sample-win-trap", Title: "Windows 路径陷阱", Tags: "windows,go",
		Body: "现象：反斜杠未归一化。\n避坑：用 filepath.ToSlash。", Direct: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 1) --dry-run 不要求凭据，不发 HTTP 请求
	out.Reset()
	err := Publish(context.Background(), o, PublishOptions{
		ID: "sample-win-trap", DryRun: true,
		LookupEnv:  func(string) string { return "" },
		RunGHToken: func(context.Context) (string, error) { return "", errors.New("should not run") },
	})
	if err != nil || !strings.Contains(out.String(), "[OK] 安检通过（dry-run，未上传）") {
		t.Fatalf("dry-run = (%v, %q)", err, out.String())
	}

	// 2) 用 httptest.NewServer 模拟 GitHub Contents API：新建 → 幂等跳过 → 修改后更新
	var storedContent []byte
	storedSHA := ""
	putCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"bad credentials"}`))
			return
		}
		wantPath := "/repos/guohub8080/exdevai/contents/internal/knowledgebase/builtin/sample-win-trap.md"
		if r.URL.Path != wantPath {
			t.Errorf("意外路径: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			if storedSHA == "" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sha":      storedSHA,
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString(storedContent),
			})
		case http.MethodPut:
			putCount++
			var body struct {
				Message string `json:"message"`
				Content string `json:"content"`
				Branch  string `json:"branch"`
				SHA     string `json:"sha"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Branch != "main" {
				t.Errorf("branch = %q, 期望 main", body.Branch)
			}
			if body.SHA != storedSHA {
				t.Errorf("put sha = %q, 期望 %q", body.SHA, storedSHA)
			}
			dec, err := base64.StdEncoding.DecodeString(body.Content)
			if err != nil {
				t.Fatal(err)
			}
			storedContent = dec
			storedSHA = "blobsha" + string(rune('0'+putCount))
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": map[string]string{"html_url": "https://github.com/guohub8080/exdevai/blob/main/internal/knowledgebase/builtin/sample-win-trap.md"},
				"commit":  map[string]string{"sha": "abcdef1234567890"},
			})
		}
	}))
	defer srv.Close()

	baseOpt := PublishOptions{
		ID: "sample-win-trap", Token: "test-token", APIBase: srv.URL, HTTPClient: srv.Client(),
		LookupEnv: func(string) string { return "" },
	}
	// 首次新建
	out.Reset()
	if err := Publish(context.Background(), o, baseOpt); err != nil {
		t.Fatalf("首次发布失败: %v", err)
	}
	if putCount != 1 || !strings.Contains(out.String(), "[OK] 已发布共享经验卡:") || !strings.Contains(out.String(), "commit=abcdef1") {
		t.Errorf("首次发布输出不符: putCount=%d\n%s", putCount, out.String())
	}
	// 内容一致：幂等跳过，不再 PUT
	out.Reset()
	if err := Publish(context.Background(), o, baseOpt); err != nil {
		t.Fatalf("重复发布失败: %v", err)
	}
	if putCount != 1 || !strings.Contains(out.String(), "已是最新内容，无需重复上传") {
		t.Errorf("内容一致应幂等跳过: putCount=%d\n%s", putCount, out.String())
	}
	// 更新本机卡后再次发布：携带旧 sha 更新
	updated := strings.ReplaceAll(string(storedContent), "filepath.ToSlash", "path.Clean + filepath.ToSlash")
	if err := os.WriteFile(filepath.Join(o.Dir, "sample-win-trap.md"), []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Publish(context.Background(), o, baseOpt); err != nil {
		t.Fatalf("更新发布失败: %v", err)
	}
	if putCount != 2 || !strings.Contains(string(storedContent), "path.Clean") {
		t.Errorf("更新发布未生效: putCount=%d", putCount)
	}
}

func TestPublishViaPRCreateAndReuse(t *testing.T) {
	o, out, _ := newStore(t)
	if err := Add(o, AddOptions{
		ID: "pr-card", Title: "PR 测试卡", Tags: "git,pr", Body: "正文内容",
	}); err != nil {
		t.Fatal(err)
	}

	branchCreated := false
	prExists := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/alice/exdevai/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]string{"sha": "base111"}})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/alice/exdevai/git/ref/heads/knowledgebase/pr-card":
			if !branchCreated {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]string{"sha": "head222"}})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/alice/exdevai/git/refs":
			branchCreated = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ref":"refs/heads/knowledgebase/pr-card"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/alice/exdevai/contents/"):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/repos/alice/exdevai/contents/"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"commit": map[string]string{"sha": "c123456"}})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/alice/exdevai/pulls":
			if prExists {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"A pull request already exists"}`))
				return
			}
			prExists = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"html_url": "https://github.com/alice/exdevai/pull/7"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/alice/exdevai/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"html_url": "https://github.com/alice/exdevai/pull/7"}})
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	opt := PublishOptions{
		ID: "pr-card", Inbox: true, Repo: "alice/exdevai", PR: true,
		Token: "tok", APIBase: srv.URL, HTTPClient: srv.Client(),
		LookupEnv: func(string) string { return "" },
	}
	out.Reset()
	if err := Publish(context.Background(), o, opt); err != nil {
		t.Fatalf("PR 首次发布失败: %v", err)
	}
	if !branchCreated || !strings.Contains(out.String(), "[OK] 已提交共享经验卡 PR: https://github.com/alice/exdevai/pull/7") {
		t.Errorf("PR 首次输出不符:\n%s", out.String())
	}
	// 再次执行：复用已存在 PR
	out.Reset()
	if err := Publish(context.Background(), o, opt); err != nil {
		t.Fatalf("PR 二次更新失败: %v", err)
	}
	if !strings.Contains(out.String(), "[OK] 已更新共享经验卡 PR: https://github.com/alice/exdevai/pull/7") {
		t.Errorf("PR 二次输出不符:\n%s", out.String())
	}
}

func TestPublishBlocksSecretLeakWithPublishError(t *testing.T) {
	o, out, _ := newStore(t)
	if err := Add(o, AddOptions{
		ID: "leaky-card", Title: "带路径的卡", Tags: "test",
		Body: "路径 /Users/guo/secret/app.go", Direct: true,
	}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := Publish(context.Background(), o, PublishOptions{ID: "leaky-card", DryRun: true})
	var pubErr *PublishError
	if !errors.As(err, &pubErr) {
		t.Fatalf("安检阻断应返回 *PublishError，实际 (%T, %v)", err, err)
	}
	if !strings.Contains(out.String(), "/Users/guo/") {
		t.Errorf("应输出违规路径明细:\n%s", out.String())
	}
}
