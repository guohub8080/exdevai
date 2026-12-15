package knowledgebase

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestDefaultSharedDirAndActiveSharedFS(t *testing.T) {
	home := func() (string, error) { return "/users/someone", nil }
	if got, err := DefaultSharedDir(func(string) string { return "  /data/shared  " }, home); err != nil || got != "/data/shared" {
		t.Errorf("环境变量优先: (%q, %v)", got, err)
	}
	if got, err := DefaultSharedDir(func(string) string { return "" }, home); err != nil || got != filepath.Join("/users/someone", ".exdevai", "shared-knowledgebase") {
		t.Errorf("默认共享缓存目录: (%q, %v)", got, err)
	}
	if _, err := DefaultSharedDir(func(string) string { return "" }, func() (string, error) { return "", errors.New("no home") }); err == nil {
		t.Error("无主目录且无环境变量时应报错")
	}

	// ActiveSharedFS：无 .pull.json 时退回 fallback；有 .pull.json 时切换为 sharedDir（支持增改删覆盖 fallback）
	fallback := fstest.MapFS{
		"old-builtin.md": &fstest.MapFile{Data: []byte("---\nid: old-builtin\ntitle: 旧内置\ntags: [a]\ncreated: 2026-12-10\n---\n\n旧正文\n")},
	}
	sharedDir := t.TempDir()
	if cards, err := listCardsFS(ActiveSharedFS(sharedDir, fallback)); err != nil || len(cards) != 1 || cards[0].ID != "old-builtin" {
		t.Errorf("未同步前应退回 fallback: cards=%v err=%v", cards, err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "pulled-only.md"), []byte("---\nid: pulled-only\ntitle: 新拉取\ntags: [b]\ncreated: 2026-12-15\n---\n\n新正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, PullMarkerFile), []byte(`{"count":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	active := ActiveSharedFS(sharedDir, fallback)
	cards, err := listCardsFS(active)
	if err != nil || len(cards) != 1 || cards[0].ID != "pulled-only" {
		t.Errorf("存在 .pull.json 后应完全由 sharedDir 接管（不复活已删内置卡）: cards=%v err=%v", cards, err)
	}
}

func TestPullIncrementalSeedUpdateDeleteAndThreeTierPriority(t *testing.T) {
	o, out, localDir := newStore(t)
	sharedDir := filepath.Join(t.TempDir(), "shared-cache")

	seedCardA := []byte("---\nid: card-a\ntitle: 基线 A\ntags: [go]\ncreated: 2026-12-11\n---\n\n基线 A 正文\n")
	seedCardB := []byte("---\nid: card-b\ntitle: 基线 B\ntags: [rust]\ncreated: 2026-12-11\n---\n\n基线 B 正文\n")
	remoteCardC := []byte("---\nid: card-c\ntitle: 远端新卡 C\ntags: [ffmpeg]\ncreated: 2026-12-15\n---\n\n远端新增正文\n")

	seedFS := fstest.MapFS{
		"card-a.md": &fstest.MapFile{Data: seedCardA},
		"card-b.md": &fstest.MapFile{Data: seedCardB},
	}

	// 动态远端状态
	remoteFiles := map[string][]byte{
		"card-a.md": seedCardA,
		"card-b.md": seedCardB,
		"card-c.md": remoteCardC,
	}
	blobFetches := 0
	rejectTokenOnce := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 模拟本机残留过期 token 访问公开仓返回 401，验证自动降级匿名重试
		if auth := r.Header.Get("Authorization"); auth != "" && rejectTokenOnce {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/guohub8080/exdevai/contents/internal/knowledgebase/builtin":
			var list []map[string]any
			for name, data := range remoteFiles {
				list = append(list, map[string]any{
					"name": name,
					"path": BuiltinRepoPrefix + name,
					"sha":  gitBlobSHA(data),
					"type": "file",
					"size": len(data),
				})
			}
			// 夹杂子目录与隐藏文件，确认被安全忽略
			list = append(list,
				map[string]any{"name": ".gitkeep", "sha": "111", "type": "file", "size": 0},
				map[string]any{"name": "subdir", "sha": "222", "type": "dir", "size": 0},
			)
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/guohub8080/exdevai/git/blobs/"):
			blobFetches++
			wantSHA := strings.TrimPrefix(r.URL.Path, "/repos/guohub8080/exdevai/git/blobs/")
			for _, data := range remoteFiles {
				if gitBlobSHA(data) == wantSHA {
					_ = json.NewEncoder(w).Encode(map[string]string{
						"sha":      wantSHA,
						"encoding": "base64",
						"content":  base64.StdEncoding.EncodeToString(data),
					})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	pullOpt := PullOptions{
		SharedDir:  sharedDir,
		SeedFS:     seedFS,
		APIBase:    srv.URL,
		HTTPClient: srv.Client(),
		LookupEnv:  func(string) string { return "" },
		RunGHToken: func(context.Context) (string, error) { return "expired-local-token", nil },
	}

	// 1) 首次 pull：401 自动降级匿名成功；card-a 与 card-b 复用 seedFS（0 blob 请求），仅下载 card-c（1 次 blob 请求）
	if err := Pull(context.Background(), o, pullOpt); err != nil {
		t.Fatalf("首次 Pull 失败: %v", err)
	}
	if blobFetches != 1 {
		t.Errorf("首次 Pull 应仅下载新增的 card-c（1 次 blob 请求），实际 %d 次", blobFetches)
	}
	if !strings.Contains(out.String(), "共 3 张：新增 1，更新 0，移除 0，未变 2") {
		t.Errorf("首次 Pull 汇总不符: %q", out.String())
	}

	// 2) 二次 pull（远端无变化）：0 次 blob 请求
	out.Reset()
	if err := Pull(context.Background(), o, pullOpt); err != nil {
		t.Fatalf("二次 Pull 失败: %v", err)
	}
	if blobFetches != 1 || !strings.Contains(out.String(), "已是最新") {
		t.Errorf("二次无变化 Pull 应零下载: blobFetches=%d out=%q", blobFetches, out.String())
	}

	// 3) 远端更新 card-a、删除 card-b：仅下载更新后的 card-a（+1 blob 请求），并删除本地缓存的 card-b.md
	remoteFiles["card-a.md"] = []byte("---\nid: card-a\ntitle: 基线 A（远端新版）\ntags: [go, updated]\ncreated: 2026-12-15\n---\n\n远端修订后的正文\n")
	delete(remoteFiles, "card-b.md")
	out.Reset()
	if err := Pull(context.Background(), o, pullOpt); err != nil {
		t.Fatalf("增量更新/删除 Pull 失败: %v", err)
	}
	if blobFetches != 2 {
		t.Errorf("更新 1 张卡应仅新增 1 次 blob 请求，累计 %d 次", blobFetches)
	}
	if !strings.Contains(out.String(), "共 2 张：新增 0，更新 1，移除 1，未变 1") {
		t.Errorf("增量更新/删除汇总不符: %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(sharedDir, "card-b.md")); !os.IsNotExist(err) {
		t.Errorf("远端已删除的 card-b.md 应从缓存移除: %v", err)
	}

	// 4) 验证三层读取优先级：本机个人卡 > pull 共享缓存 > 二进制内置兜底（已删除的 card-b 不再复活）
	o.BuiltinFS = ActiveSharedFS(sharedDir, seedFS)
	if err := os.WriteFile(filepath.Join(localDir, "card-c.md"),
		[]byte("---\nid: card-c\ntitle: 本机定制 C\ntags: [local]\ncreated: 2026-12-15\n---\n\n本机最高优先级正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Index(o, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "card-b") {
		t.Errorf("远端已删除的 card-b 不应从内置快照复活:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "| card-a | 基线 A（远端新版） |") || !strings.Contains(out.String(), "| card-c | 本机定制 C |") {
		t.Errorf("三层合并结果不符:\n%s", out.String())
	}
	out.Reset()
	if err := Show(o, false, []string{"card-a", "card-c"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "远端修订后的正文") || !strings.Contains(out.String(), "本机最高优先级正文") {
		t.Errorf("Show 三层优先级不符:\n%s", out.String())
	}
}
