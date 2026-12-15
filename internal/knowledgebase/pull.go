package knowledgebase

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// EnvSharedCacheDir 是覆盖远端共享经验卡本地缓存目录的环境变量名。
	EnvSharedCacheDir = "EXDEVAI_SHARED_CACHE_DIR"
	// PullMarkerFile 是共享缓存目录完成过至少一次 pull 同步的元数据标记文件。
	PullMarkerFile = ".pull.json"

	maxSharedCardBytes = 1 << 20 // 单张共享经验卡最大允许 1 MiB
)

// PullOptions 是 pull 子命令的入参。
type PullOptions struct {
	SharedDir  string                                // 本地共享缓存目录；为空按 DefaultSharedDir 解析
	Repo       string                                // 目标 GitHub 仓库 owner/name；为空取 EXDEVAI_SHARED_REPO 或默认仓库
	Branch     string                                // 目标分支；为空默认 main
	SeedFS     fs.FS                                 // 可选本地内置快照（同 Git blob SHA 时直接复用零下载）
	Token      string                                // 可选显式 GitHub Token
	APIBase    string                                // GitHub API 基地址（测试注入 httptest.Server 用）
	HTTPClient *http.Client                          // 可选 HTTP 客户端
	LookupEnv  func(string) string                   // 环境变量读取（为空取 os.Getenv）
	HomeDir    func() (string, error)                // 用户主目录解析（为空取 os.UserHomeDir）
	RunGHToken func(context.Context) (string, error) // 调用 gh auth token（为空走默认本机 gh）
}

type pullMetadata struct {
	Repo     string `json:"repo"`
	Branch   string `json:"branch"`
	PulledAt string `json:"pulled_at"`
	Count    int    `json:"count"`
}

// DefaultSharedDir 返回远端共享经验卡的本地缓存目录：
// 环境变量 EXDEVAI_SHARED_CACHE_DIR 优先，其次 <home>/.exdevai/shared-knowledgebase。
func DefaultSharedDir(lookupEnv func(string) string, userHomeDir func() (string, error)) (string, error) {
	if lookupEnv != nil {
		if v := strings.TrimSpace(lookupEnv(EnvSharedCacheDir)); v != "" {
			return v, nil
		}
	}
	if userHomeDir == nil {
		userHomeDir = os.UserHomeDir
	}
	home, err := userHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("无法确定用户主目录；请设置环境变量 %s 或用 --shared-dir 指定共享缓存目录", EnvSharedCacheDir)
	}
	return filepath.Join(home, ".exdevai", "shared-knowledgebase"), nil
}

// ActiveSharedFS 选择当前生效的共享经验卡只读源：
// 若 sharedDir 下存在 .pull.json（即已执行过 pull 同步），优先以 os.DirFS(sharedDir) 完整接管共享层，
// 使远端新增、修改与删除即时生效且无需重编二进制；否则回退到 fallback（二进制内置基线快照）作离线兜底。
func ActiveSharedFS(sharedDir string, fallback fs.FS) fs.FS {
	sharedDir = strings.TrimSpace(sharedDir)
	if sharedDir != "" {
		if info, err := os.Stat(filepath.Join(sharedDir, PullMarkerFile)); err == nil && !info.IsDir() {
			return os.DirFS(sharedDir)
		}
	}
	return fallback
}

// gitBlobSHA 计算 Git blob 对象 SHA-1（sha1("blob <len>\x00" + content)）。
func gitBlobSHA(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func matchesBlobSHA(data []byte, wantSHA string) bool {
	if wantSHA == "" {
		return false
	}
	if strings.EqualFold(gitBlobSHA(data), wantSHA) {
		return true
	}
	if bytes.Contains(data, []byte("\r")) {
		norm := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		return strings.EqualFold(gitBlobSHA(norm), wantSHA)
	}
	return false
}

// Pull 从远程共享仓库按 Git blob SHA 增量同步纯文本经验卡至本机共享缓存目录（无需重编二进制、无需整仓 git clone）。
func Pull(ctx context.Context, o Options, p PullOptions) error {
	lookupEnv := p.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	repo, err := ResolveSharedRepo(p.Repo, lookupEnv)
	if err != nil {
		return err
	}
	branch := strings.TrimSpace(p.Branch)
	if branch == "" {
		branch = DefaultSharedBranch
	}
	if !validBranchRe.MatchString(branch) || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.Contains(branch, "..") {
		return usageErrorf("非法 --branch %q", branch)
	}

	sharedDir := strings.TrimSpace(p.SharedDir)
	if sharedDir == "" {
		if sharedDir, err = DefaultSharedDir(lookupEnv, p.HomeDir); err != nil {
			return err
		}
	}
	sharedDir, err = filepath.Abs(sharedDir)
	if err != nil {
		return fmt.Errorf("解析共享缓存目录失败: %w", err)
	}

	// 公开仓库支持免登录匿名拉取；若本机存在 token 则自动携带以提升速率上限并兼容私有 fork。
	token := strings.TrimSpace(p.Token)
	if token == "" {
		if resolved, tokErr := ResolveGitHubToken(ctx, "", lookupEnv, p.RunGHToken); tokErr == nil {
			token = resolved
		}
	}
	apiBase := strings.TrimRight(strings.TrimSpace(p.APIBase), "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}
	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: publishHTTPTimeout}
	}
	gh := &githubClient{base: apiBase, token: token, http: client}

	entries, err := gh.listSharedCards(ctx, repo, branch)
	if err != nil {
		// 若自动探测或本机残留的 token 已失效（401），自动降级为匿名请求重试一次，保证公开共享库仍能拉取。
		var apiErr *ghAPIError
		if gh.token != "" && errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			gh.token = ""
			entries, err = gh.listSharedCards(ctx, repo, branch)
		}
	}
	if err != nil {
		return wrapPullErr(repo, branch, err)
	}

	hadMarker := false
	if info, statErr := os.Stat(filepath.Join(sharedDir, PullMarkerFile)); statErr == nil && !info.IsDir() {
		hadMarker = true
	}
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		return fmt.Errorf("创建共享缓存目录失败: %w", err)
	}

	seedFS := p.SeedFS
	remoteSet := make(map[string]bool, len(entries))
	var added, updated, removed, unchanged int

	for _, e := range entries {
		remoteSet[e.Name] = true
		dst := filepath.Join(sharedDir, e.Name)
		localBytes, localErr := os.ReadFile(dst)
		existedLocally := localErr == nil
		if localErr != nil && !errors.Is(localErr, fs.ErrNotExist) {
			return fmt.Errorf("读取本地缓存 %s 失败: %w", dst, localErr)
		}
		if existedLocally && matchesBlobSHA(localBytes, e.SHA) {
			unchanged++
			continue
		}
		// 首次或缺失本地缓存时，若二进制内置基线快照已有同 SHA 文件，直接从内存落盘，避免逐张发起 HTTP 请求。
		if !existedLocally && seedFS != nil {
			if seedBytes, sErr := fs.ReadFile(seedFS, e.Name); sErr == nil && matchesBlobSHA(seedBytes, e.SHA) {
				norm := bytes.ReplaceAll(seedBytes, []byte("\r\n"), []byte("\n"))
				if err := writeFileAtomic(sharedDir, e.Name, norm); err != nil {
					return fmt.Errorf("写入缓存 %s 失败: %w", dst, err)
				}
				if hadMarker {
					added++
				} else {
					unchanged++
				}
				continue
			}
		}

		blob, err := gh.getBlob(ctx, repo, e.SHA)
		if err != nil {
			return wrapPullErr(repo, branch, err)
		}
		norm := bytes.ReplaceAll(blob, []byte("\r\n"), []byte("\n"))
		if err := writeFileAtomic(sharedDir, e.Name, norm); err != nil {
			return fmt.Errorf("写入缓存 %s 失败: %w", dst, err)
		}
		if existedLocally {
			updated++
		} else {
			added++
		}
	}

	// 清理远端已删除的旧经验卡
	dirEntries, err := os.ReadDir(sharedDir)
	if err != nil {
		return fmt.Errorf("扫描共享缓存目录失败: %w", err)
	}
	for _, d := range dirEntries {
		name := d.Name()
		if d.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		if !remoteSet[name] {
			if err := os.Remove(filepath.Join(sharedDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("清理已移除的共享卡 %s 失败: %w", name, err)
			}
			removed++
		}
	}

	meta, err := json.MarshalIndent(pullMetadata{
		Repo:     repo,
		Branch:   branch,
		PulledAt: o.now().UTC().Format(time.RFC3339),
		Count:    len(entries),
	}, "", "  ")
	if err != nil {
		return err
	}
	meta = append(meta, '\n')
	if err := writeFileAtomic(sharedDir, PullMarkerFile, meta); err != nil {
		return fmt.Errorf("写入同步标记失败: %w", err)
	}

	if hadMarker && added == 0 && updated == 0 && removed == 0 {
		fmt.Fprintf(o.Out, "[OK] 共享知识库已是最新: %s@%s（共 %d 张，零下载）\n", repo, branch, len(entries))
		return nil
	}
	fmt.Fprintf(o.Out, "[OK] 已同步共享知识库: %s@%s -> %s（共 %d 张：新增 %d，更新 %d，移除 %d，未变 %d）\n",
		repo, branch, sharedDir, len(entries), added, updated, removed, unchanged)
	return nil
}

type remoteCardEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	SHA  string `json:"sha"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

func (g *githubClient) listSharedCards(ctx context.Context, repo, branch string) ([]remoteCardEntry, error) {
	dirPath := strings.TrimRight(BuiltinRepoPrefix, "/")
	endpoint := fmt.Sprintf("/repos/%s/contents/%s?ref=%s", repo, dirPath, url.QueryEscape(branch))
	var raw []remoteCardEntry
	if _, err := g.doJSON(ctx, http.MethodGet, endpoint, nil, &raw); err != nil {
		return nil, err
	}
	var out []remoteCardEntry
	for _, e := range raw {
		if e.Type != "file" || !strings.HasSuffix(e.Name, ".md") || e.SHA == "" {
			continue
		}
		id := strings.TrimSuffix(e.Name, ".md")
		if !SafeID(id) || e.Size > maxSharedCardBytes {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (g *githubClient) getBlob(ctx context.Context, repo, sha string) ([]byte, error) {
	endpoint := fmt.Sprintf("/repos/%s/git/blobs/%s", repo, url.PathEscape(sha))
	var res struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	if _, err := g.doJSON(ctx, http.MethodGet, endpoint, nil, &res); err != nil {
		return nil, err
	}
	if res.Encoding != "base64" {
		return nil, publishErrorf("不支持的 Git blob 编码 %q（sha=%s）", res.Encoding, sha)
	}
	cleaned := strings.NewReplacer("\n", "", "\r", "").Replace(res.Content)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, publishErrorf("解码 Git blob %s 失败: %v", sha, err)
	}
	if len(decoded) > maxSharedCardBytes {
		return nil, publishErrorf("远端经验卡 %s 超过大小上限（%d 字节）", sha, len(decoded))
	}
	if !utf8.Valid(decoded) {
		return nil, publishErrorf("远端经验卡 %s 不是合法的 UTF-8 文本", sha)
	}
	if !matchesBlobSHA(decoded, sha) {
		return nil, publishErrorf("远端经验卡 %s SHA 校验不一致", sha)
	}
	return decoded, nil
}

// writeFileAtomic 在同一目录内写临时文件、先 Close 句柄再 Rename 替换目标文件（兼容 Windows 文件句柄锁）。
func writeFileAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func wrapPullErr(repo, branch string, err error) error {
	var apiErr *ghAPIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.Status {
	case http.StatusUnauthorized:
		return publishErrorf("拉取 %s@%s 认证失败（HTTP 401: %s）", repo, branch, apiErr.Message)
	case http.StatusForbidden:
		return publishErrorf("拉取 %s@%s 被拒绝或触发速率限制（HTTP 403: %s）；可运行 gh auth login 或设置 GITHUB_TOKEN 提升限额", repo, branch, apiErr.Message)
	case http.StatusNotFound:
		return publishErrorf("未找到远端共享知识库 %s@%s（HTTP 404: %s）；若是私有仓库请先运行 gh auth login", repo, branch, apiErr.Message)
	default:
		return publishErrorf("拉取 %s@%s 失败（%v）", repo, branch, apiErr)
	}
}
