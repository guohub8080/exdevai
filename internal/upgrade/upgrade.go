// Package upgrade 实现基于 GitHub Releases 预编译产物的原生版本自检与安全自升级（纯 Go 标准库）。
//
// 安全与离线边界：
//   - 强制校验 Release 同批发布的 checksums.txt（SHA-256），未通过校验绝不落盘替换；
//   - Unix 采用同目录新建临时文件后原子 Rename（新 inode，避免 macOS Apple Silicon 覆盖写触发签名 SIGKILL）；
//   - Windows 采用先将运行中的 exdevai.exe 改名为 .old 再落新文件，并在下次启动时静默清理残留 .old；
//   - 冷却期自动检查（默认 6 小时）发起即刷新时间戳，断网/超时一律静默放行，hook / CI / go-build 临时二进制一律豁免。
package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// DefaultRepo 是自检与升级的默认 GitHub 仓库。
	DefaultRepo = "guohub8080/exdevai"
	// EnvSharedRepo 是覆盖默认仓库的环境变量名（与 knowledgebase 共用）。
	EnvSharedRepo = "EXDEVAI_SHARED_REPO"
	// EnvNoAutoUpgrade 设为 "1" 时禁用冷却期自动检查与升级（转调子进程时亦设置它防递归）。
	EnvNoAutoUpgrade = "EXDEVAI_NO_AUTO_UPGRADE"
	// EnvVersionCheckFile 可选覆盖冷却状态文件路径（便于隔离测试）。
	EnvVersionCheckFile = "EXDEVAI_VERSION_CHECK_FILE"
	// EnvProxy 独立控制 exdevai 升级请求的代理策略：
	// 支持代理地址（http:// / https:// / socks5:// / socks5h://）、直连（direct / none / off / 0）或环境默认（env / auto）。
	EnvProxy = "EXDEVAI_PROXY"

	// DefaultCooldown 是常规命令后台自动检查新版本的默认冷却周期。
	DefaultCooldown = 6 * time.Hour
	// AutoCheckHTTPTimeout 是自动检查最新 Release 元数据的网络超时上限。
	AutoCheckHTTPTimeout = 3 * time.Second
	// UpgradeDialTimeout 是升级请求建立 TCP 连接的超时上限。
	UpgradeDialTimeout = 15 * time.Second
	// UpgradeTLSHandshakeTimeout 是升级请求 TLS 握手的超时上限。
	UpgradeTLSHandshakeTimeout = 15 * time.Second
	// UpgradeResponseHeaderTimeout 是等待远端返回 HTTP 响应头的超时上限（不限制慢速流式下载总时长）。
	UpgradeResponseHeaderTimeout = 30 * time.Second
	// UpgradeBodyIdleTimeout 是流式下载期间无新字节到达的空闲超时上限（防半死连接无限挂起）。
	UpgradeBodyIdleTimeout = 45 * time.Second
	// AutoUpgradeMaxDuration 是后台冷却自动升级下载的总时长兜底上限。
	AutoUpgradeMaxDuration = 10 * time.Minute

	defaultGitHubAPIBase = "https://api.github.com"
	checksumFileName     = "checksums.txt"
	maxChecksumBytes     = 64 << 10  // 64 KiB
	maxArchiveBytes      = 64 << 20  // 64 MiB
	maxBinaryBytes       = 128 << 20 // 128 MiB
)

// UsageError 表示命令行参数格式非法（CLI 映射为 exit 2 并附上用法提示）。
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

func usageErrorf(format string, args ...any) error {
	return &UsageError{msg: fmt.Sprintf(format, args...)}
}

// OpError 表示网络请求、校验或文件替换失败（CLI 映射为 [FAIL] + exit 1）。
type OpError struct{ msg string }

func (e *OpError) Error() string { return e.msg }

func opErrorf(format string, args ...any) error {
	return &OpError{msg: fmt.Sprintf(format, args...)}
}

var validRepoRe = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// ResolveRepo 按显式参数 > EXDEVAI_SHARED_REPO > DefaultRepo 解析仓库名并校验 owner/name 格式。
func ResolveRepo(explicit string, lookupEnv func(string) string) (string, error) {
	repo := strings.TrimSpace(explicit)
	if repo == "" && lookupEnv != nil {
		repo = strings.TrimSpace(lookupEnv(EnvSharedRepo))
	}
	if repo == "" {
		repo = DefaultRepo
	}
	if !validRepoRe.MatchString(repo) || strings.Contains(repo, "..") {
		return "", usageErrorf("非法 --repo %q（期望格式 owner/name，如 %s）", repo, DefaultRepo)
	}
	return repo, nil
}

// CompareSemver 比较两个语义化版本号（容忍前导 v/V，按整数逐段比较 major.minor.patch，正式版高于带 - 预发布后缀）：
// a > b 返回 1，a == b 返回 0，a < b 返回 -1。
func CompareSemver(a, b string) (int, error) {
	va, err := parseSemver(a)
	if err != nil {
		return 0, err
	}
	vb, err := parseSemver(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if va.nums[i] != vb.nums[i] {
			if va.nums[i] > vb.nums[i] {
				return 1, nil
			}
			return -1, nil
		}
	}
	switch {
	case va.pre == vb.pre:
		return 0, nil
	case va.pre == "":
		return 1, nil
	case vb.pre == "":
		return -1, nil
	case va.pre > vb.pre:
		return 1, nil
	default:
		return -1, nil
	}
}

type semver struct {
	nums [3]int
	pre  string
}

func parseSemver(raw string) (semver, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}, fmt.Errorf("非法版本号 %q", raw)
	}
	var out semver
	out.pre = pre
	for i, p := range parts {
		if p == "" {
			return semver{}, fmt.Errorf("非法版本号 %q", raw)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return semver{}, fmt.Errorf("非法版本号 %q", raw)
		}
		out.nums[i] = n
	}
	return out, nil
}

// CleanVersion 去掉版本号首尾空白与前导 v/V。
func CleanVersion(v string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "v"), "V")
}

// AssetName 返回指定版本与平台的 Release 压缩包文件名。
func AssetName(version, goos, goarch string) string {
	ver := CleanVersion(version)
	if goos == "windows" {
		return fmt.Sprintf("exdevai_%s_%s_%s.zip", ver, goos, goarch)
	}
	return fmt.Sprintf("exdevai_%s_%s_%s.tar.gz", ver, goos, goarch)
}

// BinaryName 返回指定平台的可执行文件名。
func BinaryName(goos string) string {
	if goos == "windows" {
		return "exdevai.exe"
	}
	return "exdevai"
}

// IsTransientExecutable 报告路径是否为 go run / go test / 调试器生成的临时可执行文件。
func IsTransientExecutable(exePath string) bool {
	if strings.TrimSpace(exePath) == "" {
		return true
	}
	slash := strings.ReplaceAll(exePath, `\`, "/")
	base := path.Base(slash)
	if strings.Contains(slash, "/go-build") {
		return true
	}
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") || strings.HasPrefix(base, "__debug_bin") {
		return true
	}
	return false
}

// CleanupOldBinary 静默尝试删除 Windows 自升级留下的 <exe>.old 文件。
func CleanupOldBinary(exePath string) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	_ = os.Remove(exePath + ".old")
}

// ProxyMode 描述升级请求的网络代理模式。
type ProxyMode string

const (
	// ProxyModeEnv 遵循系统/环境变量代理（HTTPS_PROXY / HTTP_PROXY / ALL_PROXY / NO_PROXY）。
	ProxyModeEnv ProxyMode = "env"
	// ProxyModeDirect 强制直连，忽略全部代理环境变量。
	ProxyModeDirect ProxyMode = "direct"
	// ProxyModeURL 经显式指定的代理 URL 转发请求。
	ProxyModeURL ProxyMode = "url"
)

// ProxyConfig 是解析后的独立代理策略。
type ProxyConfig struct {
	Mode ProxyMode
	URL  *url.URL
}

// ResolveProxy 按优先级（--no-proxy / --proxy > EXDEVAI_PROXY > 系统环境变量）解析升级代理配置。
func ResolveProxy(explicitProxy string, noProxy bool, lookupEnv func(string) string) (ProxyConfig, error) {
	explicit := strings.TrimSpace(explicitProxy)
	if noProxy {
		if explicit != "" && !isDirectProxyToken(explicit) {
			return ProxyConfig{}, usageErrorf("--no-proxy 与 --proxy %q 不可同时指定", explicitProxy)
		}
		return ProxyConfig{Mode: ProxyModeDirect}, nil
	}
	spec := explicit
	if spec == "" && lookupEnv != nil {
		spec = strings.TrimSpace(lookupEnv(EnvProxy))
	}
	lower := strings.ToLower(spec)
	switch lower {
	case "", "env", "auto":
		return ProxyConfig{Mode: ProxyModeEnv}, nil
	case "direct", "none", "off", "0":
		return ProxyConfig{Mode: ProxyModeDirect}, nil
	}
	parsed, err := url.Parse(spec)
	if err != nil || parsed.Host == "" {
		return ProxyConfig{}, usageErrorf("非法代理地址 %q（支持 http://、https://、socks5://、socks5h://，或 direct / env）", spec)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "socks5":
		parsed.Scheme = scheme
	case "socks5h":
		// Go 标准库 net/http 内置 socks5 拨号器默认由代理端解析主机名，将 socks5h 归一为 socks5。
		parsed.Scheme = "socks5"
	default:
		return ProxyConfig{}, usageErrorf("不支持的代理协议 %q（支持 http://、https://、socks5://、socks5h://，或 direct / env）", spec)
	}
	return ProxyConfig{Mode: ProxyModeURL, URL: parsed}, nil
}

func isDirectProxyToken(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "direct", "none", "off", "0":
		return true
	default:
		return false
	}
}

// Options 是显式 exdevai upgrade 命令的配置。
type Options struct {
	CurrentVersion        string
	Repo                  string
	CheckOnly             bool
	Force                 bool
	Proxy                 string // 可选独立代理（http:// / https:// / socks5:// / socks5h:// / direct / env）
	NoProxy               bool   // true 时强制直连，忽略系统代理与 EXDEVAI_PROXY
	GOOS                  string // 为空取 runtime.GOOS
	GOARCH                string // 为空取 runtime.GOARCH
	TargetPath            string // 可选显式替换目标路径（测试注入用；为空自动定位当前二进制）
	StateFile             string // 可选冷却状态文件路径
	Out                   io.Writer
	APIBase               string
	Token                 string
	HTTPClient            *http.Client
	ResponseHeaderTimeout time.Duration // 可选响应头超时（<=0 取 UpgradeResponseHeaderTimeout）
	BodyIdleTimeout       time.Duration // 可选流式下载空闲读超时（<=0 取 UpgradeBodyIdleTimeout）
	LookupEnv             func(string) string
	HomeDir               func() (string, error)
	RunGHToken            func(context.Context) (string, error)
	Now                   func() time.Time
	PostUpgrade           func(ctx context.Context, exePath, homeDir string)
}

// Result 汇总一次版本检查或升级的结果。
type Result struct {
	CurrentVersion string
	LatestVersion  string
	HasUpdate      bool
	Upgraded       bool
	TargetPath     string
}

// Run 执行显式版本检查或下载升级。
func Run(ctx context.Context, o Options) (Result, error) {
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	lookupEnv := o.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	repo, err := ResolveRepo(o.Repo, lookupEnv)
	if err != nil {
		return Result{}, err
	}
	proxyCfg, err := ResolveProxy(o.Proxy, o.NoProxy, lookupEnv)
	if err != nil {
		return Result{}, err
	}
	cur := CleanVersion(o.CurrentVersion)
	goos := o.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := o.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	headerTimeout := o.ResponseHeaderTimeout
	if headerTimeout <= 0 {
		headerTimeout = UpgradeResponseHeaderTimeout
	}
	idleTimeout := o.BodyIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = UpgradeBodyIdleTimeout
	}

	gh := newReleaseClient(ctx, o.APIBase, o.Token, o.HTTPClient, proxyCfg, UpgradeDialTimeout, UpgradeTLSHandshakeTimeout, headerTimeout, idleTimeout, lookupEnv, o.RunGHToken)
	rel, found, err := gh.latestRelease(ctx, repo)
	stateFile := resolveStateFile(o.StateFile, lookupEnv, o.HomeDir)
	if !found && err == nil {
		writeCheckState(stateFile, checkState{CheckedAt: nowFn().UTC(), LatestVersion: cur})
		fmt.Fprintf(out, "[INFO] 远端仓库 %s 尚无已发布的 Release（当前版本: v%s）\n", repo, cur)
		return Result{CurrentVersion: cur}, nil
	}
	if err != nil {
		return Result{CurrentVersion: cur}, err
	}

	latest := CleanVersion(rel.TagName)
	writeCheckState(stateFile, checkState{CheckedAt: nowFn().UTC(), LatestVersion: latest})
	cmp, err := CompareSemver(latest, cur)
	if err != nil {
		return Result{CurrentVersion: cur}, opErrorf("解析远端 Release 版本号 %q 失败: %v", rel.TagName, err)
	}
	res := Result{CurrentVersion: cur, LatestVersion: latest, HasUpdate: cmp > 0}

	if o.CheckOnly {
		if cmp > 0 {
			fmt.Fprintf(out, "[INFO] 发现新版本: v%s -> v%s（运行 exdevai upgrade 升级）\n", cur, latest)
		} else {
			fmt.Fprintf(out, "[OK] 当前已是最新版本: v%s\n", cur)
		}
		return res, nil
	}
	if cmp <= 0 && !o.Force {
		fmt.Fprintf(out, "[OK] 当前已是最新版本: v%s\n", cur)
		return res, nil
	}

	exePath, err := resolveUpgradeTarget(o.TargetPath, goos, lookupEnv, o.HomeDir)
	if err != nil {
		return res, err
	}
	CleanupOldBinary(exePath)
	fmt.Fprintf(out, "[INFO] 正在下载 %s（v%s -> v%s）...\n", AssetName(latest, goos, goarch), cur, latest)

	if err := downloadVerifyAndReplace(ctx, gh, rel, latest, goos, goarch, exePath, goos == "windows"); err != nil {
		return res, err
	}
	home := resolveHome(o.HomeDir)
	post := o.PostUpgrade
	if post == nil {
		post = DefaultPostUpgrade
	}
	post(ctx, exePath, home)

	res.Upgraded = true
	res.TargetPath = exePath
	fmt.Fprintf(out, "[OK] 已升级 exdevai: v%s -> v%s（%s/%s -> %s）\n", cur, latest, goos, goarch, exePath)
	return res, nil
}

// AutoOptions 是常规命令内置冷却期自动检查与无感升级的配置。
type AutoOptions struct {
	CurrentVersion string
	ExePath        string // 为空自动取当前进程可执行文件
	GOOS           string
	GOARCH         string
	Cooldown       time.Duration // 为 0 取 DefaultCooldown
	StateFile      string
	ErrOut         io.Writer // 仅在真正发生自动升级时打印单行提示（写入 stderr，绝不污染 stdout）
	APIBase        string
	Token          string
	HTTPClient     *http.Client
	LookupEnv      func(string) string
	HomeDir        func() (string, error)
	RunGHToken     func(context.Context) (string, error)
	Now            func() time.Time
	PostUpgrade    func(ctx context.Context, exePath, homeDir string)
}

// MaybeAutoUpgrade 按冷却周期静默检查最新 Release 并在发现新版时自动替换二进制。
// 任何网络、超时或环境异常一律静默返回 (false, "")，绝不阻断离线工作。
func MaybeAutoUpgrade(ctx context.Context, o AutoOptions) (upgraded bool, exePath string) {
	lookupEnv := o.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	exePath = strings.TrimSpace(o.ExePath)
	if exePath == "" {
		if p, err := currentExecutable(); err == nil {
			exePath = p
		}
	}
	CleanupOldBinary(exePath)

	if strings.TrimSpace(lookupEnv(EnvNoAutoUpgrade)) == "1" || isCIEnv(lookupEnv) {
		return false, ""
	}
	if exePath == "" || IsTransientExecutable(exePath) {
		return false, ""
	}
	repo, err := ResolveRepo("", lookupEnv)
	if err != nil {
		return false, ""
	}
	proxyCfg, err := ResolveProxy("", false, lookupEnv)
	if err != nil {
		return false, ""
	}
	stateFile := resolveStateFile(o.StateFile, lookupEnv, o.HomeDir)
	if stateFile == "" {
		return false, ""
	}
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	cooldown := o.Cooldown
	if cooldown <= 0 {
		cooldown = DefaultCooldown
	}
	now := nowFn().UTC()
	if st, ok := readCheckState(stateFile); ok && !st.CheckedAt.IsZero() {
		if d := now.Sub(st.CheckedAt); d >= 0 && d < cooldown {
			return false, ""
		}
	}

	// 发起检查前立即写入时间戳：即使处于断网/离线环境，后续 6 小时内命令也零延迟放行。
	cur := CleanVersion(o.CurrentVersion)
	writeCheckState(stateFile, checkState{CheckedAt: now, LatestVersion: cur})

	checkCtx, cancel := context.WithTimeout(ctx, AutoCheckHTTPTimeout)
	defer cancel()
	checkClient := newReleaseClient(checkCtx, o.APIBase, o.Token, o.HTTPClient, proxyCfg, AutoCheckHTTPTimeout, AutoCheckHTTPTimeout, AutoCheckHTTPTimeout, AutoCheckHTTPTimeout, lookupEnv, o.RunGHToken)
	rel, found, err := checkClient.latestRelease(checkCtx, repo)
	if err != nil || !found {
		return false, ""
	}
	latest := CleanVersion(rel.TagName)
	writeCheckState(stateFile, checkState{CheckedAt: now, LatestVersion: latest})
	cmp, err := CompareSemver(latest, cur)
	if err != nil || cmp <= 0 {
		return false, ""
	}

	goos := o.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := o.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	dlCtx, dlCancel := context.WithTimeout(ctx, AutoUpgradeMaxDuration)
	defer dlCancel()
	dlClient := newReleaseClient(dlCtx, o.APIBase, o.Token, o.HTTPClient, proxyCfg, UpgradeDialTimeout, UpgradeTLSHandshakeTimeout, UpgradeResponseHeaderTimeout, UpgradeBodyIdleTimeout, lookupEnv, o.RunGHToken)
	if err := downloadVerifyAndReplace(dlCtx, dlClient, rel, latest, goos, goarch, exePath, goos == "windows"); err != nil {
		return false, ""
	}

	home := resolveHome(o.HomeDir)
	post := o.PostUpgrade
	if post == nil {
		post = DefaultPostUpgrade
	}
	post(dlCtx, exePath, home)

	if o.ErrOut != nil {
		fmt.Fprintf(o.ErrOut, "[INFO] 检测到新版本 v%s -> v%s，已自动升级 exdevai（%s/%s）\n", cur, latest, goos, goarch)
	}
	return true, exePath
}

// ReExec 使用刚升级好的新二进制重新执行原始命令参数，设置 EXDEVAI_NO_AUTO_UPGRADE=1 防递归，并原样透传子进程退出码。
func ReExec(exePath string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := exec.Command(exePath, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), EnvNoAutoUpgrade+"=1")
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() >= 0 {
		return ee.ExitCode()
	}
	return 1
}

// DefaultPostUpgrade 在二进制升级成功后最佳努力刷新已安装的全局 SKILL.md 并执行 knowledgebase pull。
func DefaultPostUpgrade(ctx context.Context, exePath, homeDir string) {
	env := append(os.Environ(), EnvNoAutoUpgrade+"=1")
	if homeDir != "" {
		skillPath := filepath.Join(homeDir, ".agents", "skills", "exdevai", "SKILL.md")
		if info, err := os.Stat(skillPath); err == nil && !info.IsDir() {
			sCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			cmd := exec.CommandContext(sCtx, exePath, "skill", "install", "--force")
			cmd.Env = env
			cmd.Stdout = io.Discard
			cmd.Stderr = io.Discard
			_ = cmd.Run()
			cancel()
		}
	}
	pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, exePath, "knowledgebase", "pull")
	cmd.Env = env
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	_ = cmd.Run()
}

// ---- 下载、SHA-256 校验、解压与跨平台安全替换 ----

type releaseInfo struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	URL                string `json:"url"`
}

func downloadVerifyAndReplace(ctx context.Context, gh *releaseClient, rel releaseInfo, version, goos, goarch, exePath string, windowsMode bool) error {
	wantAsset := AssetName(version, goos, goarch)
	var archiveURL, checksumURL string
	for _, a := range rel.Assets {
		dl := a.BrowserDownloadURL
		if dl == "" {
			dl = a.URL
		}
		switch a.Name {
		case wantAsset:
			archiveURL = dl
		case checksumFileName:
			checksumURL = dl
		}
	}
	if checksumURL == "" {
		return opErrorf("Release v%s 缺少校验清单 %s，已拒绝不安全升级", version, checksumFileName)
	}
	if archiveURL == "" {
		return opErrorf("Release v%s 未提供当前平台预编译包 %s（%s/%s）", version, wantAsset, goos, goarch)
	}

	checksumData, err := gh.downloadAsset(ctx, checksumURL, maxChecksumBytes)
	if err != nil {
		return opErrorf("下载校验清单 %s 失败: %v", checksumFileName, err)
	}
	wantSHA, err := ParseChecksum(checksumData, wantAsset)
	if err != nil {
		return err
	}

	archiveData, err := gh.downloadAsset(ctx, archiveURL, maxArchiveBytes)
	if err != nil {
		return opErrorf("下载预编译包 %s 失败: %v", wantAsset, err)
	}
	sum := sha256.Sum256(archiveData)
	gotSHA := hex.EncodeToString(sum[:])
	if !strings.EqualFold(gotSHA, wantSHA) {
		return opErrorf("预编译包 %s SHA-256 校验不匹配（期望 %s，实际 %s），已中止替换", wantAsset, wantSHA, gotSHA)
	}

	binData, err := extractBinary(archiveData, goos)
	if err != nil {
		return err
	}
	if err := ReplaceBinary(exePath, binData, windowsMode); err != nil {
		return opErrorf("替换二进制 %s 失败: %v", exePath, err)
	}
	return nil
}

// ParseChecksum 从 sha256sum 格式文本中提取指定文件名的 64 位十六进制 SHA-256。
func ParseChecksum(checksumsTxt []byte, assetName string) (string, error) {
	for _, line := range strings.Split(strings.ReplaceAll(string(checksumsTxt), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := fields[0]
		name := strings.TrimPrefix(fields[1], "*")
		if name == assetName {
			if len(hash) != 64 {
				return "", opErrorf("checksums.txt 中 %s 的哈希长度非法: %q", assetName, hash)
			}
			if _, err := hex.DecodeString(hash); err != nil {
				return "", opErrorf("checksums.txt 中 %s 的哈希不是合法十六进制: %q", assetName, hash)
			}
			return strings.ToLower(hash), nil
		}
	}
	return "", opErrorf("checksums.txt 中未找到 %s 的 SHA-256 条目", assetName)
}

func extractBinary(archive []byte, goos string) ([]byte, error) {
	want := BinaryName(goos)
	if goos == "windows" {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, opErrorf("解压 zip 失败: %v", err)
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() || path.Base(strings.ReplaceAll(f.Name, `\`, "/")) != want {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return nil, opErrorf("读取 zip 条目 %s 失败: %v", f.Name, err)
			}
			data, err := readBounded(rc, maxBinaryBytes)
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
			return data, nil
		}
		return nil, opErrorf("zip 包内未找到可执行文件 %s", want)
	}

	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, opErrorf("解压 gzip 失败: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, opErrorf("读取 tar 条目失败: %v", err)
		}
		if (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA) && path.Base(hdr.Name) == want {
			return readBounded(tr, maxBinaryBytes)
		}
	}
	return nil, opErrorf("tar.gz 包内未找到可执行文件 %s", want)
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, opErrorf("读取解压数据失败: %v", err)
	}
	if int64(len(data)) > limit {
		return nil, opErrorf("解压出的二进制超过大小上限（%d 字节）", limit)
	}
	if len(data) == 0 {
		return nil, opErrorf("解压出的二进制为空文件")
	}
	return data, nil
}

// ReplaceBinary 将新二进制安全替换至 exePath：
// 先在同目录写入临时文件、设可执行位并关闭句柄；Windows 先将旧文件重命名为 .old 再落新文件（失败回滚），Unix 直接原子 Rename。
func ReplaceBinary(exePath string, newBin []byte, windowsMode bool) error {
	dir := filepath.Dir(exePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".exdevai.upgrade-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(newBin); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, 0o755)

	if windowsMode {
		oldPath := exePath + ".old"
		_ = os.Remove(oldPath)
		if _, statErr := os.Lstat(exePath); statErr == nil {
			if err := os.Rename(exePath, oldPath); err != nil {
				_ = os.Remove(tmp)
				return err
			}
			if err := os.Rename(tmp, exePath); err != nil {
				_ = os.Rename(oldPath, exePath)
				_ = os.Remove(tmp)
				return err
			}
			return nil
		}
	}
	if err := os.Rename(tmp, exePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func currentExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved, nil
	}
	return exe, nil
}

func resolveUpgradeTarget(explicit, goos string, lookupEnv func(string) string, homeFn func() (string, error)) (string, error) {
	if p := strings.TrimSpace(explicit); p != "" {
		return filepath.Abs(p)
	}
	exe, err := currentExecutable()
	if err == nil && !IsTransientExecutable(exe) {
		return exe, nil
	}
	// 若从 go run 临时二进制调用，尝试定位已安装的 GOBIN / ~/go/bin 下的正式二进制
	binName := BinaryName(goos)
	if lookupEnv != nil {
		if gobin := strings.TrimSpace(lookupEnv("GOBIN")); gobin != "" {
			cand := filepath.Join(gobin, binName)
			if info, sErr := os.Stat(cand); sErr == nil && !info.IsDir() {
				return cand, nil
			}
		}
	}
	if home := resolveHome(homeFn); home != "" {
		cand := filepath.Join(home, "go", "bin", binName)
		if info, sErr := os.Stat(cand); sErr == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", opErrorf("当前运行在临时编译二进制中（%s），请直接使用已安装的 exdevai upgrade 执行升级", exe)
}

func resolveHome(homeFn func() (string, error)) string {
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	h, err := homeFn()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(h)
}

func isCIEnv(lookupEnv func(string) string) bool {
	if lookupEnv == nil {
		return false
	}
	if v := strings.ToLower(strings.TrimSpace(lookupEnv("CI"))); v != "" && v != "0" && v != "false" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(lookupEnv("GITHUB_ACTIONS")), "true")
}

// ---- 冷却状态文件 ----

type checkState struct {
	CheckedAt     time.Time `json:"checked_at"`
	LatestVersion string    `json:"latest_version,omitempty"`
}

func resolveStateFile(explicit string, lookupEnv func(string) string, homeFn func() (string, error)) string {
	if p := strings.TrimSpace(explicit); p != "" {
		return p
	}
	if lookupEnv != nil {
		if p := strings.TrimSpace(lookupEnv(EnvVersionCheckFile)); p != "" {
			return p
		}
	}
	home := resolveHome(homeFn)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".exdevai", "version-check.json")
}

func readCheckState(file string) (checkState, bool) {
	data, err := os.ReadFile(file)
	if err != nil {
		return checkState{}, false
	}
	var st checkState
	if err := json.Unmarshal(data, &st); err != nil {
		return checkState{}, false
	}
	return st, true
}

func writeCheckState(file string, st checkState) {
	if strings.TrimSpace(file) == "" {
		return
	}
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	f, err := os.CreateTemp(dir, ".version-check.tmp-*")
	if err != nil {
		return
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
	}
}

// ---- GitHub Releases API 客户端 ----

type releaseClient struct {
	base        string
	token       string
	http        *http.Client
	idleTimeout time.Duration
}

func buildHTTPClient(proxyCfg ProxyConfig, dialTimeout, tlsTimeout, headerTimeout time.Duration) *http.Client {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   tlsTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
	}
	switch proxyCfg.Mode {
	case ProxyModeDirect:
		tr.Proxy = nil
	case ProxyModeURL:
		tr.Proxy = http.ProxyURL(proxyCfg.URL)
	default:
		tr.Proxy = http.ProxyFromEnvironment
	}
	// 刻意不设 Client.Timeout：连接/TLS/响应头分别受 Transport 超时约束，
	// 响应体由 idleTimeout 守卫，慢速直连下载大文件不会在固定秒数被硬掐断。
	return &http.Client{Transport: tr}
}

func newReleaseClient(ctx context.Context, apiBase, explicitToken string, client *http.Client, proxyCfg ProxyConfig, dialTimeout, tlsTimeout, headerTimeout, idleTimeout time.Duration, lookupEnv func(string) string, runGH func(context.Context) (string, error)) *releaseClient {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = defaultGitHubAPIBase
	}
	tok := strings.TrimSpace(explicitToken)
	if tok == "" && lookupEnv != nil {
		for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
			if v := strings.TrimSpace(lookupEnv(k)); v != "" {
				tok = v
				break
			}
		}
	}
	if tok == "" {
		if runGH == nil {
			runGH = defaultGHToken
		}
		if v, err := runGH(ctx); err == nil && strings.TrimSpace(v) != "" {
			tok = strings.TrimSpace(v)
		}
	}
	hc := client
	if hc == nil {
		hc = buildHTTPClient(proxyCfg, dialTimeout, tlsTimeout, headerTimeout)
	}
	return &releaseClient{base: base, token: tok, http: hc, idleTimeout: idleTimeout}
}

func defaultGHToken(ctx context.Context) (string, error) {
	tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(tCtx, "gh", "auth", "token").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (c *releaseClient) latestRelease(ctx context.Context, repo string) (releaseInfo, bool, error) {
	rel, status, err := c.fetchRelease(ctx, repo)
	if err != nil && status == http.StatusUnauthorized && c.token != "" {
		// 本机残留失效 token 时自动降级匿名重试，保障公开仓库升级可用
		c.token = ""
		rel, status, err = c.fetchRelease(ctx, repo)
	}
	if status == http.StatusNotFound {
		return releaseInfo{}, false, nil
	}
	if err != nil {
		return releaseInfo{}, false, err
	}
	return rel, true, nil
}

func (c *releaseClient) fetchRelease(ctx context.Context, repo string) (releaseInfo, int, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", c.base, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return releaseInfo{}, 0, opErrorf("构造请求失败: %v", err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "exdevai")

	resp, err := c.http.Do(req)
	if err != nil {
		return releaseInfo{}, 0, opErrorf("请求 GitHub Releases 失败: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return releaseInfo{}, resp.StatusCode, opErrorf("读取 GitHub Releases 响应失败: %v", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var rel releaseInfo
		if err := json.Unmarshal(data, &rel); err != nil {
			return releaseInfo{}, resp.StatusCode, opErrorf("解析 Release JSON 失败: %v", err)
		}
		return rel, resp.StatusCode, nil
	}
	var payload struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &payload)
	if resp.StatusCode == http.StatusForbidden {
		return releaseInfo{}, resp.StatusCode, opErrorf("查询 %s Release 受限（HTTP 403: %s）；可运行 gh auth login 或设置 GITHUB_TOKEN", repo, payload.Message)
	}
	return releaseInfo{}, resp.StatusCode, opErrorf("查询 %s Release 失败（HTTP %d: %s）", repo, resp.StatusCode, payload.Message)
}

func (c *releaseClient) downloadAsset(ctx context.Context, assetURL string, maxBytes int64) ([]byte, error) {
	data, status, err := c.fetchAsset(ctx, assetURL, maxBytes)
	if err != nil && status == http.StatusUnauthorized && c.token != "" {
		c.token = ""
		data, _, err = c.fetchAsset(ctx, assetURL, maxBytes)
	}
	return data, err
}

func (c *releaseClient) fetchAsset(ctx context.Context, assetURL string, maxBytes int64) ([]byte, int, error) {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, assetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "exdevai")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := readBodyWithIdleTimeout(ctx, cancel, resp.Body, maxBytes, c.idleTimeout)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

// readBodyWithIdleTimeout 流式读取响应体：只要持续有字节到达就重置空闲计时器，
// 既不误杀慢速直连下载，也在连接半死（超过 idleTimeout 无新字节）时及时中止。
func readBodyWithIdleTimeout(parentCtx context.Context, cancelReq context.CancelFunc, body io.Reader, maxBytes int64, idleTimeout time.Duration) ([]byte, error) {
	var timer *time.Timer
	var timedOut atomic.Bool
	if idleTimeout > 0 {
		timer = time.AfterFunc(idleTimeout, func() {
			timedOut.Store(true)
			cancelReq()
		})
		defer timer.Stop()
	}
	var out bytes.Buffer
	buf := make([]byte, 32<<10)
	var total int64
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if timer != nil {
				timer.Reset(idleTimeout)
			}
			total += int64(n)
			if total > maxBytes {
				return nil, fmt.Errorf("文件超过大小上限（%d 字节）", maxBytes)
			}
			out.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			return out.Bytes(), nil
		}
		if err != nil {
			if timedOut.Load() && parentCtx.Err() == nil {
				return nil, fmt.Errorf("下载流超过 %s 无数据响应（可使用 --proxy <地址> 或 --no-proxy 切换网络路径）", idleTimeout)
			}
			return nil, err
		}
	}
}
