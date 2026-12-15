package knowledgebase

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guohub8080/exdevai/internal/frontmatter"
)

const (
	// DefaultSharedRepo 是内置共享经验卡的默认目标 GitHub 仓库。
	DefaultSharedRepo = "guohub8080/exdevai"
	// EnvSharedRepo 是覆盖默认共享目标仓库的环境变量名（格式 owner/name）。
	EnvSharedRepo = "EXDEVAI_SHARED_REPO"
	// DefaultSharedBranch 是发布共享经验卡的默认目标基分支。
	DefaultSharedBranch = "main"
	// BuiltinRepoPrefix 是共享经验卡在目标仓库中的目录前缀（POSIX 风格）。
	BuiltinRepoPrefix = "internal/knowledgebase/builtin/"

	defaultGitHubAPIBase = "https://api.github.com"
	publishHTTPTimeout   = 30 * time.Second
)

// PublishError 表示安检阻断或远端发布失败（CLI 映射为 exit 1，区别于用法/缺文件错误 exit 2）。
type PublishError struct{ msg string }

func (e *PublishError) Error() string { return e.msg }

func publishError(msg string) error { return &PublishError{msg: msg} }

func publishErrorf(format string, args ...any) error {
	return &PublishError{msg: fmt.Sprintf(format, args...)}
}

// PublishOptions 是 publish 子命令的入参。
type PublishOptions struct {
	ID         string                                // 要发布的本机经验卡 id
	Inbox      bool                                  // 为 true 时从本机 inbox/ 读取
	Repo       string                                // 目标 GitHub 仓库 owner/name；为空取 EXDEVAI_SHARED_REPO 或默认仓库
	Branch     string                                // 目标基分支；为空默认 main
	PR         bool                                  // 为 true 时建分支 knowledgebase/<id> 并创建 Pull Request
	DryRun     bool                                  // 仅执行本地格式与防泄密安检，不查凭据、不发起网络请求
	Token      string                                // 显式 GitHub Token（测试注入用；为空时按环境变量与 gh CLI 解析）
	APIBase    string                                // GitHub API 基地址（测试注入 httptest.Server 用）
	HTTPClient *http.Client                          // 可选 HTTP 客户端
	LookupEnv  func(string) string                   // 环境变量读取（为空取 os.Getenv）
	RunGHToken func(context.Context) (string, error) // 调用 gh auth token（为空走默认本机 gh）
}

var (
	validRepoRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	validBranchRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	abbrevCheckRe  = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9])` + "k" + "b" + `([A-Z_][A-Za-z0-9_]*)?([^A-Za-z0-9]|$)`)
	githubTokenRe  = regexp.MustCompile(`\b(gh[pous]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`)
	awsKeyRe       = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	apiKeyRe       = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`)
	privateKeyRe   = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	npmAuthTokenRe = regexp.MustCompile(`_authToken=([^\s"'` + "`" + `]+)`)
	macHomePathRe  = regexp.MustCompile(`/Users/([A-Za-z0-9._-]+)/`)
	winHomePathRe  = regexp.MustCompile(`[A-Za-z]:[\\/]Users[\\/]([A-Za-z0-9._-]+)[\\/]`)
)

var safePlaceholderUsers = map[string]bool{
	"user": true, "username": true, "yourname": true,
	"your-name": true, "your_name": true, "someone": true, "example": true,
}

var safePlaceholderTokenRe = regexp.MustCompile(`(?i)^(your[-_]?token|placeholder|example|dummy|xxx+|redacted|local[-_]?token|token)$`)

// ValidateForPublish 对待发布至公开共享库的经验卡执行结构校验与防泄密安检：
// 返回 LF 规范化后的字节内容与全部违规项列表；若 id 非法返回 *UsageError。
func ValidateForPublish(id string, raw []byte) ([]byte, []string, error) {
	if !ValidID(id) {
		return nil, nil, usageErrorf("非法经验卡 id %q（%s）", id, idRule)
	}
	if !utf8.Valid(raw) {
		return nil, []string{"文件内容不是合法的 UTF-8 文本"}, nil
	}
	text := strings.TrimRight(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") + "\n"
	normalized := []byte(text)

	var findings []string
	m, err := frontmatter.Parse(normalized)
	if err != nil {
		findings = append(findings, fmt.Sprintf("缺少合法 YAML frontmatter: %v", err))
	} else {
		if gotID, _ := m.Get("id"); strings.TrimSpace(gotID) != id {
			findings = append(findings, fmt.Sprintf("frontmatter id (%q) 与经验卡文件名 (%q) 不一致", strings.TrimSpace(gotID), id))
		}
		if title, _ := m.Get("title"); strings.TrimSpace(title) == "" {
			findings = append(findings, "frontmatter 缺少非空 title")
		}
		if len(m.ListOrScalar("tags")) == 0 {
			findings = append(findings, "frontmatter 缺少 tags（至少 1 个检索线索标签）")
		}
		if created, _ := m.Get("created"); strings.TrimSpace(created) == "" {
			findings = append(findings, "frontmatter 缺少 created 日期")
		}
		if strings.TrimSpace(m.Body()) == "" {
			findings = append(findings, "经验卡正文不能为空")
		}
	}

	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, line := range lines {
		ln := i + 1
		if abbrevCheckRe.FindStringIndex(line) != nil {
			findings = append(findings, fmt.Sprintf("第 %d 行包含简拼标识符（公开共享库禁止简拼，请使用全称 knowledgebase）", ln))
		}
		if githubTokenRe.FindStringIndex(line) != nil {
			findings = append(findings, fmt.Sprintf("第 %d 行疑似包含 GitHub 凭据（ghp_/gho_/github_pat_）", ln))
		}
		if awsKeyRe.FindStringIndex(line) != nil {
			findings = append(findings, fmt.Sprintf("第 %d 行疑似包含 AWS Access Key（AKIA...）", ln))
		}
		if apiKeyRe.FindStringIndex(line) != nil {
			findings = append(findings, fmt.Sprintf("第 %d 行疑似包含 API Key（sk-...）", ln))
		}
		if privateKeyRe.FindStringIndex(line) != nil {
			findings = append(findings, fmt.Sprintf("第 %d 行包含私钥头（PRIVATE KEY）", ln))
		}
		for _, match := range npmAuthTokenRe.FindAllStringSubmatch(line, -1) {
			val := match[1]
			if !isPlaceholderToken(val) {
				findings = append(findings, fmt.Sprintf("第 %d 行疑似包含真实 npm _authToken 凭据（请改为占位符如 <local-token>）", ln))
				break
			}
		}
		for _, match := range macHomePathRe.FindAllStringSubmatch(line, -1) {
			if !safePlaceholderUsers[strings.ToLower(match[1])] {
				findings = append(findings, fmt.Sprintf("第 %d 行包含本机绝对用户路径 /Users/%s/（请脱敏为 ~/ 或占位符）", ln, match[1]))
				break
			}
		}
		for _, match := range winHomePathRe.FindAllStringSubmatch(line, -1) {
			if !safePlaceholderUsers[strings.ToLower(match[1])] {
				findings = append(findings, fmt.Sprintf("第 %d 行包含本机绝对用户路径 Users\\%s（请脱敏为 %%USERPROFILE%% 或占位符）", ln, match[1]))
				break
			}
		}
	}
	return normalized, findings, nil
}

func isPlaceholderToken(val string) bool {
	if val == "" || strings.HasPrefix(val, "<") || strings.HasPrefix(val, "$") || strings.HasPrefix(val, "${") {
		return true
	}
	return safePlaceholderTokenRe.MatchString(val)
}

// ResolveSharedRepo 按优先级解析共享目标仓库：显式参数 > EXDEVAI_SHARED_REPO > DefaultSharedRepo。
func ResolveSharedRepo(explicit string, lookupEnv func(string) string) (string, error) {
	repo := strings.TrimSpace(explicit)
	if repo == "" && lookupEnv != nil {
		repo = strings.TrimSpace(lookupEnv(EnvSharedRepo))
	}
	if repo == "" {
		repo = DefaultSharedRepo
	}
	if !validRepoRe.MatchString(repo) || strings.Contains(repo, "..") {
		return "", usageErrorf("非法 --repo %q（期望格式 owner/name，如 %s）", repo, DefaultSharedRepo)
	}
	return repo, nil
}

// ResolveGitHubToken 按优先级解析 GitHub 凭据：显式 Token > GITHUB_TOKEN > GH_TOKEN > gh auth token。
func ResolveGitHubToken(ctx context.Context, explicit string, lookupEnv func(string) string, runGH func(context.Context) (string, error)) (string, error) {
	if t := strings.TrimSpace(explicit); t != "" {
		return t, nil
	}
	if lookupEnv != nil {
		for _, key := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
			if t := strings.TrimSpace(lookupEnv(key)); t != "" {
				return t, nil
			}
		}
	}
	if runGH == nil {
		runGH = defaultGHToken
	}
	tok, err := runGH(ctx)
	if err == nil && strings.TrimSpace(tok) != "" {
		return strings.TrimSpace(tok), nil
	}
	return "", errors.New("未找到 GitHub 凭据：请先运行 gh auth login，或设置环境变量 GITHUB_TOKEN")
}

func defaultGHToken(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", "auth", "token")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Publish 将本机经验卡经过格式与防泄密安检后发布到远程共享仓库的 internal/knowledgebase/builtin/<id>.md。
func Publish(ctx context.Context, o Options, p PublishOptions) error {
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return usageError("publish 需要指定一个本机经验卡 id")
	}
	if !ValidID(id) {
		return usageErrorf("非法经验卡 id %q（%s）", p.ID, idRule)
	}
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

	dir, err := o.area(p.Inbox)
	if err != nil {
		return err
	}
	src := cardPath(dir, id)
	raw, err := os.ReadFile(src)
	if errors.Is(err, fs.ErrNotExist) {
		where := "本机正式区；若在收件箱请加 --inbox"
		if p.Inbox {
			where = "本机收件箱"
		}
		return fmt.Errorf("本机经验卡不存在（%s）: %s", where, id)
	}
	if err != nil {
		return err
	}

	normalized, findings, err := ValidateForPublish(id, raw)
	if err != nil {
		return err
	}
	if len(findings) > 0 {
		for _, f := range findings {
			fmt.Fprintf(o.Out, "[FAIL] %s.md: %s\n", id, f)
		}
		return publishErrorf("安检未通过（%d 项），已阻止上传公开共享库: %s", len(findings), src)
	}

	remotePath := BuiltinRepoPrefix + id + ".md"
	if p.DryRun {
		mode := "直推分支 " + branch
		if p.PR {
			mode = fmt.Sprintf("提 PR（knowledgebase/%s -> %s）", id, branch)
		}
		fmt.Fprintf(o.Out, "[OK] 安检通过（dry-run，未上传）: %s -> %s/%s（%s，%d 字节）\n", src, repo, remotePath, mode, len(normalized))
		return nil
	}

	token, err := ResolveGitHubToken(ctx, p.Token, lookupEnv, p.RunGHToken)
	if err != nil {
		return err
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
	card := parseCard(id, string(normalized))

	if p.PR {
		return publishViaPR(ctx, gh, o.Out, repo, branch, remotePath, card, normalized)
	}
	return publishDirect(ctx, gh, o.Out, repo, branch, remotePath, id, normalized)
}

func publishDirect(ctx context.Context, gh *githubClient, out io.Writer, repo, branch, remotePath, id string, content []byte) error {
	sha, identical, err := gh.checkContent(ctx, repo, remotePath, branch, content)
	if err != nil {
		return err
	}
	if identical {
		fmt.Fprintf(out, "[INFO] 远端共享库已是最新内容，无需重复上传: %s/%s（branch=%s）\n", repo, remotePath, branch)
		return nil
	}
	action := "add"
	if sha != "" {
		action = "update"
	}
	msg := fmt.Sprintf("docs(knowledgebase): %s builtin card %s", action, id)
	commitSHA, htmlURL, err := gh.putContent(ctx, repo, remotePath, branch, sha, msg, content)
	if err != nil {
		return err
	}
	short := commitSHA
	if len(short) > 7 {
		short = short[:7]
	}
	fmt.Fprintf(out, "[OK] 已发布共享经验卡: %s/%s（branch=%s, commit=%s）\n", repo, remotePath, branch, short)
	if htmlURL != "" {
		fmt.Fprintf(out, "[INFO] 链接: %s\n", htmlURL)
	}
	return nil
}

func publishViaPR(ctx context.Context, gh *githubClient, out io.Writer, repo, baseBranch, remotePath string, card Card, content []byte) error {
	baseSHA, err := gh.getBranchSHA(ctx, repo, baseBranch)
	if err != nil {
		return err
	}
	headBranch := "knowledgebase/" + card.ID
	if err := gh.ensureBranch(ctx, repo, headBranch, baseSHA); err != nil {
		return err
	}
	sha, identical, err := gh.checkContent(ctx, repo, remotePath, headBranch, content)
	if err != nil {
		return err
	}
	action := "add"
	if sha != "" {
		action = "update"
	}
	if !identical {
		msg := fmt.Sprintf("docs(knowledgebase): %s builtin card %s", action, card.ID)
		if _, _, err := gh.putContent(ctx, repo, remotePath, headBranch, sha, msg, content); err != nil {
			return err
		}
	}
	title := fmt.Sprintf("docs(knowledgebase): %s builtin card %s", action, card.ID)
	body := fmt.Sprintf("发布共享经验卡 `%s`：\n\n- **标题**：%s\n- **标签**：%s\n- **路径**：`%s`\n", card.ID, card.Title, tagsText(card.Tags), remotePath)
	prURL, reused, err := gh.createOrFindPR(ctx, repo, headBranch, baseBranch, title, body)
	if err != nil {
		return err
	}
	if reused {
		fmt.Fprintf(out, "[OK] 已更新共享经验卡 PR: %s（branch=%s -> %s）\n", prURL, headBranch, baseBranch)
	} else {
		fmt.Fprintf(out, "[OK] 已提交共享经验卡 PR: %s（branch=%s -> %s）\n", prURL, headBranch, baseBranch)
	}
	return nil
}

// ---- GitHub REST API 客户端（纯标准库）----

type githubClient struct {
	base  string
	token string
	http  *http.Client
}

type ghAPIError struct {
	Status  int
	Message string
}

func (e *ghAPIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("GitHub API HTTP %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("GitHub API HTTP %d", e.Status)
}

func (g *githubClient) doJSON(ctx context.Context, method, path string, reqBody, respOut any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		buf, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, bodyReader)
	if err != nil {
		return 0, err
	}
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "exdevai")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return 0, publishErrorf("请求 GitHub 失败: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, publishErrorf("读取 GitHub 响应失败: %v", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if respOut != nil && len(data) > 0 {
			if err := json.Unmarshal(data, respOut); err != nil {
				return resp.StatusCode, publishErrorf("解析 GitHub 响应失败: %v", err)
			}
		}
		return resp.StatusCode, nil
	}
	var errPayload struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &errPayload)
	return resp.StatusCode, &ghAPIError{Status: resp.StatusCode, Message: errPayload.Message}
}

func (g *githubClient) checkContent(ctx context.Context, repo, remotePath, ref string, local []byte) (sha string, identical bool, err error) {
	endpoint := fmt.Sprintf("/repos/%s/contents/%s?ref=%s", repo, remotePath, url.QueryEscape(ref))
	var res struct {
		SHA      string `json:"sha"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	status, apiErr := g.doJSON(ctx, http.MethodGet, endpoint, nil, &res)
	if status == http.StatusNotFound {
		return "", false, nil
	}
	if apiErr != nil {
		return "", false, wrapGitHubErr(repo, ref, apiErr)
	}
	if res.Encoding == "base64" {
		cleaned := strings.NewReplacer("\n", "", "\r", "").Replace(res.Content)
		if decoded, decErr := base64.StdEncoding.DecodeString(cleaned); decErr == nil {
			remoteNorm := strings.TrimRight(strings.ReplaceAll(string(decoded), "\r\n", "\n"), "\n") + "\n"
			if remoteNorm == string(local) {
				return res.SHA, true, nil
			}
		}
	}
	return res.SHA, false, nil
}

func (g *githubClient) putContent(ctx context.Context, repo, remotePath, branch, sha, message string, content []byte) (commitSHA, htmlURL string, err error) {
	endpoint := fmt.Sprintf("/repos/%s/contents/%s", repo, remotePath)
	payload := map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"branch":  branch,
	}
	if sha != "" {
		payload["sha"] = sha
	}
	var res struct {
		Content struct {
			HTMLURL string `json:"html_url"`
		} `json:"content"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	_, apiErr := g.doJSON(ctx, http.MethodPut, endpoint, payload, &res)
	if apiErr != nil {
		return "", "", wrapGitHubErr(repo, branch, apiErr)
	}
	return res.Commit.SHA, res.Content.HTMLURL, nil
}

func (g *githubClient) getBranchSHA(ctx context.Context, repo, branch string) (string, error) {
	endpoint := fmt.Sprintf("/repos/%s/git/ref/heads/%s", repo, escapePathSegments(branch))
	var res struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	_, apiErr := g.doJSON(ctx, http.MethodGet, endpoint, nil, &res)
	if apiErr != nil {
		return "", wrapGitHubErr(repo, branch, apiErr)
	}
	if res.Object.SHA == "" {
		return "", publishErrorf("无法获取仓库 %s 分支 %s 的 HEAD 提交", repo, branch)
	}
	return res.Object.SHA, nil
}

func (g *githubClient) ensureBranch(ctx context.Context, repo, branch, baseSHA string) error {
	getEndpoint := fmt.Sprintf("/repos/%s/git/ref/heads/%s", repo, escapePathSegments(branch))
	status, apiErr := g.doJSON(ctx, http.MethodGet, getEndpoint, nil, nil)
	if apiErr == nil {
		return nil
	}
	if status != http.StatusNotFound {
		return wrapGitHubErr(repo, branch, apiErr)
	}
	postEndpoint := fmt.Sprintf("/repos/%s/git/refs", repo)
	payload := map[string]string{
		"ref": "refs/heads/" + branch,
		"sha": baseSHA,
	}
	_, apiErr = g.doJSON(ctx, http.MethodPost, postEndpoint, payload, nil)
	if apiErr != nil {
		return wrapGitHubErr(repo, branch, apiErr)
	}
	return nil
}

func (g *githubClient) createOrFindPR(ctx context.Context, repo, headBranch, baseBranch, title, body string) (string, bool, error) {
	endpoint := fmt.Sprintf("/repos/%s/pulls", repo)
	payload := map[string]string{
		"title": title,
		"head":  headBranch,
		"base":  baseBranch,
		"body":  body,
	}
	var created struct {
		HTMLURL string `json:"html_url"`
	}
	status, apiErr := g.doJSON(ctx, http.MethodPost, endpoint, payload, &created)
	if apiErr == nil {
		return created.HTMLURL, false, nil
	}
	if status == http.StatusUnprocessableEntity {
		owner := strings.SplitN(repo, "/", 2)[0]
		listEndpoint := fmt.Sprintf("/repos/%s/pulls?state=open&head=%s&base=%s",
			repo, url.QueryEscape(owner+":"+headBranch), url.QueryEscape(baseBranch))
		var existing []struct {
			HTMLURL string `json:"html_url"`
		}
		if _, listErr := g.doJSON(ctx, http.MethodGet, listEndpoint, nil, &existing); listErr == nil && len(existing) > 0 {
			return existing[0].HTMLURL, true, nil
		}
	}
	return "", false, wrapGitHubErr(repo, baseBranch, apiErr)
}

func escapePathSegments(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func wrapGitHubErr(repo, branch string, err error) error {
	var apiErr *ghAPIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.Status {
	case http.StatusUnauthorized:
		return publishErrorf("GitHub 认证失败（HTTP 401: %s）；请检查 GITHUB_TOKEN 或重新运行 gh auth login", apiErr.Message)
	case http.StatusForbidden:
		return publishErrorf("无权写入 %s（branch=%s，HTTP 403: %s）；请检查 token 的 repo 权限，或改用 --pr / --repo <你的fork>", repo, branch, apiErr.Message)
	case http.StatusNotFound:
		return publishErrorf("目标仓库或分支不存在（%s, branch=%s，HTTP 404: %s）", repo, branch, apiErr.Message)
	default:
		return publishErrorf("发布到 %s 失败（%v）", repo, apiErr)
	}
}
