package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// TypeScript npm 包发包规范与本地 Verdaccio 探测规则。
//
// 静态原子规则（可按项目逐条自选，也可通过 ts-pkg-verdaccio 一键全选）：
//   - ts-pkg-no-publish-registry：禁非 private package.json 写死 publishConfig.registry
//   - ts-pkg-no-npmrc-registry：禁仓库 .npmrc 提交凭据或写死私有/本地源
//   - ts-pkg-no-link：禁 package.json / pnpm-workspace.yaml / pnpm-lock.yaml 提交跨仓 link:
// 实时探测规则（按项目自选；CI 环境自动跳过）：
//   - ts-pkg-verdaccio-probe：探测本地 Verdaccio HTTP /-/ping 与用户级 ~/.npmrc 路由/认证

const tsPkgVerdaccioAllowMarker = "exdevai:allow-ts-pkg-verdaccio"

const verdaccioProbeTimeout = 1500 * time.Millisecond

var pnpmLinkRe = regexp.MustCompile(`(?:^|[\s:'"])link:(?:\.\.?/|/|~)`)

type tsPkgManifest struct {
	Private              bool           `json:"private"`
	PublishConfig        map[string]any `json:"publishConfig"`
	Dependencies         map[string]any `json:"dependencies"`
	DevDependencies      map[string]any `json:"devDependencies"`
	PeerDependencies     map[string]any `json:"peerDependencies"`
	OptionalDependencies map[string]any `json:"optionalDependencies"`
	PNPM                 struct {
		Overrides map[string]any `json:"overrides"`
	} `json:"pnpm"`
}

// checkTSPkgPublishRegistry 实现原子规则 ts-pkg-no-publish-registry。
func checkTSPkgPublishRegistry(root string, files []string) ([]Finding, error) {
	return checkTSPkgStatic(root, files, true, false, false)
}

// checkTSPkgNpmrcRegistry 实现原子规则 ts-pkg-no-npmrc-registry。
func checkTSPkgNpmrcRegistry(root string, files []string) ([]Finding, error) {
	return checkTSPkgStatic(root, files, false, true, false)
}

// checkTSPkgLink 实现原子规则 ts-pkg-no-link。
func checkTSPkgLink(root string, files []string) ([]Finding, error) {
	return checkTSPkgStatic(root, files, false, false, true)
}

// checkTSPkgVerdaccio 实现组合规则 ts-pkg-verdaccio（等价同时执行上述 3 条静态检查）。
func checkTSPkgVerdaccio(root string, files []string) ([]Finding, error) {
	return checkTSPkgStatic(root, files, true, true, true)
}

func checkTSPkgStatic(root string, files []string, checkPublishReg, checkNpmrc, checkLink bool) ([]Finding, error) {
	var out []Finding
	for _, rel := range files {
		base := path.Base(rel)
		need := (base == "package.json" && (checkPublishReg || checkLink)) ||
			(base == ".npmrc" && checkNpmrc) ||
			((base == "pnpm-workspace.yaml" || base == "pnpm-lock.yaml") && checkLink)
		if !need {
			continue
		}
		data, ok, err := readTrackedText(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		if !ok {
			continue
		}
		switch base {
		case "package.json":
			out = append(out, scanTSPkgJSON(rel, data, checkPublishReg, checkLink)...)
		case ".npmrc":
			out = append(out, scanTSPkgNpmrc(rel, data)...)
		case "pnpm-workspace.yaml", "pnpm-lock.yaml":
			out = append(out, scanTSPkgPNPMYAML(rel, data)...)
		}
	}
	return out, nil
}

func scanTSPkgJSON(rel, data string, checkPublishReg, checkLink bool) []Finding {
	var pkg tsPkgManifest
	if err := json.Unmarshal([]byte(data), &pkg); err != nil {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	var out []Finding

	if checkPublishReg && !pkg.Private && pkg.PublishConfig != nil {
		if raw, exists := pkg.PublishConfig["registry"]; exists {
			if reg, ok := raw.(string); ok && strings.TrimSpace(reg) != "" {
				line := findJSONLine(lines, `"registry"`, fmt.Sprintf("%q", reg))
				if line == 0 {
					line = findJSONLine(lines, `"registry"`)
				}
				out = append(out, Finding{
					File: rel,
					Line: line,
					Message: fmt.Sprintf(
						"非 private 的 package.json 不得写死 publishConfig.registry（%q 会覆盖 pnpm publish --registry http://localhost:4873）；请移除该字段并在发包时通过 --registry 指定目标源",
						reg,
					),
				})
			}
		}
	}

	if !checkLink {
		return out
	}

	sections := []struct {
		name string
		deps map[string]any
	}{
		{"dependencies", pkg.Dependencies},
		{"devDependencies", pkg.DevDependencies},
		{"peerDependencies", pkg.PeerDependencies},
		{"optionalDependencies", pkg.OptionalDependencies},
		{"pnpm.overrides", pkg.PNPM.Overrides},
	}
	for _, sec := range sections {
		if len(sec.deps) == 0 {
			continue
		}
		keys := make([]string, 0, len(sec.deps))
		for k := range sec.deps {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, dep := range keys {
			val, ok := sec.deps[dep].(string)
			if !ok {
				continue
			}
			trimmed := strings.TrimSpace(val)
			if !strings.HasPrefix(trimmed, "link:") {
				continue
			}
			line := findJSONLine(lines, fmt.Sprintf("%q", dep), fmt.Sprintf("%q", val))
			if line == 0 {
				line = findJSONLine(lines, fmt.Sprintf("%q", val))
			}
			out = append(out, Finding{
				File: rel,
				Line: line,
				Message: fmt.Sprintf(
					"%s[%q] 使用了 %q；TS 包多仓联调请走本地 Verdaccio（http://localhost:4873）精确版本号消费，禁用 link:",
					sec.name, dep, trimmed,
				),
			})
		}
	}
	return out
}

func findJSONLine(lines []string, needles ...string) int {
	for i, line := range lines {
		matched := true
		for _, n := range needles {
			if !strings.Contains(line, n) {
				matched = false
				break
			}
		}
		if matched {
			return i + 1
		}
	}
	return 0
}

func scanTSPkgNpmrc(rel, data string) []Finding {
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	var out []Finding
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.Contains(raw, tsPkgVerdaccioAllowMarker) {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(val)
		kl := strings.ToLower(k)
		vl := strings.ToLower(v)

		if isNpmrcAuthKey(kl) {
			out = append(out, Finding{
				File:    rel,
				Line:    i + 1,
				Message: "禁止在仓库 .npmrc 提交认证凭据；路由与 token 只放本机 ~/.npmrc（0600），CI 通过环境变量注入",
			})
			continue
		}
		if strings.HasPrefix(k, "@") && strings.HasSuffix(kl, ":registry") {
			out = append(out, Finding{
				File: rel,
				Line: i + 1,
				Message: fmt.Sprintf(
					"禁止在仓库 .npmrc 写死作用域源 %s（会覆盖本机 ~/.npmrc 的本地 Verdaccio 路由）；请移除并改由 ~/.npmrc / CI 脚本控制",
					k,
				),
			})
			continue
		}
		if (kl == "registry" || strings.HasSuffix(kl, ":registry")) && hasForbiddenRegistryHost(vl) {
			out = append(out, Finding{
				File:    rel,
				Line:    i + 1,
				Message: "禁止在仓库 .npmrc 写死本地 Verdaccio 或私有注册表地址；请放本机 ~/.npmrc，不在仓库内写死",
			})
		}
	}
	return out
}

func isNpmrcAuthKey(kl string) bool {
	return kl == "_authtoken" || strings.HasSuffix(kl, ":_authtoken") ||
		kl == "_password" || strings.HasSuffix(kl, ":_password") ||
		kl == "_auth" || strings.HasSuffix(kl, ":_auth")
}

func hasForbiddenRegistryHost(vl string) bool {
	for _, host := range []string{"localhost:4873", "127.0.0.1:4873", "[::1]:4873", "npm.pkg.github.com"} {
		if strings.Contains(vl, host) {
			return true
		}
	}
	return false
}

func scanTSPkgPNPMYAML(rel, data string) []Finding {
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	var out []Finding
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(raw, tsPkgVerdaccioAllowMarker) {
			continue
		}
		code := stripYAMLComment(raw)
		if pnpmLinkRe.MatchString(code) {
			out = append(out, Finding{
				File:    rel,
				Line:    i + 1,
				Message: "禁止提交跨仓 link: 本地依赖；TS 包多仓联调请走本地 Verdaccio（http://localhost:4873）按精确版本号消费",
			})
		}
	}
	return out
}

// stripYAMLComment 去掉单行 YAML 中位于引号之外的 # 注释片段。
func stripYAMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

// ---- ts-pkg-verdaccio-probe ----

func isCIEnv() bool {
	ci := strings.ToLower(strings.TrimSpace(os.Getenv("CI")))
	gha := strings.ToLower(strings.TrimSpace(os.Getenv("GITHUB_ACTIONS")))
	return ci == "true" || ci == "1" || gha == "true"
}

// checkTSPkgVerdaccioProbe 探测本地 Verdaccio HTTP 服务（/-/ping）与本机 ~/.npmrc 路由/认证。
// CI 环境下自动跳过并打 [INFO]，不误伤远端构建；未在 exdevai.toml 勾选本项目时完全不运行。
func checkTSPkgVerdaccioProbe(rc RuleConfig, out io.Writer) ([]Finding, error) {
	if isCIEnv() {
		if out != nil {
			fmt.Fprintln(out, "[INFO] ts-pkg-verdaccio-probe: 检测到 CI 环境，自动跳过本地 Verdaccio 探测")
		}
		return nil, nil
	}

	rawURL := strings.TrimSpace(rc.URL)
	if rawURL == "" {
		rawURL = DefaultVerdaccioURL
	}
	baseURL := strings.TrimRight(rawURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("非法的 Verdaccio 探测地址 %q", rawURL)
	}

	var findings []Finding

	// 1. HTTP 健康探测：GET <baseURL>/-/ping
	pingURL := baseURL + "/-/ping"
	client := &http.Client{Timeout: verdaccioProbeTimeout}
	resp, pingErr := client.Get(pingURL)
	if pingErr != nil {
		findings = append(findings, Finding{
			File: "verdaccio",
			Message: fmt.Sprintf(
				"本地 Verdaccio 未响应（%s: %v）；请启动本地 Verdaccio，若本项目不需要探测请从 guards.rules 移除 ts-pkg-verdaccio-probe",
				pingURL, pingErr,
			),
		})
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			findings = append(findings, Finding{
				File: "verdaccio",
				Message: fmt.Sprintf(
					"本地 Verdaccio 探测返回异常状态码 %d（%s）",
					resp.StatusCode, pingURL,
				),
			})
		}
	}

	// 2. 检查本机 ~/.npmrc 是否已配置该 Verdaccio 源路由与认证令牌
	home, homeErr := os.UserHomeDir()
	if homeErr != nil || strings.TrimSpace(home) == "" {
		findings = append(findings, Finding{
			File:    "~/.npmrc",
			Message: "无法解析用户主目录以校验 ~/.npmrc",
		})
		return findings, nil
	}
	npmrcPath := filepath.Join(home, ".npmrc")
	rawNpmrc, readErr := os.ReadFile(npmrcPath)
	switch {
	case errors.Is(readErr, fs.ErrNotExist):
		findings = append(findings, Finding{
			File:    "~/.npmrc",
			Message: fmt.Sprintf("缺少本机 ~/.npmrc；请配置指向 %s 的作用域 registry 与 _authToken", baseURL),
		})
		return findings, nil
	case readErr != nil:
		return nil, fmt.Errorf("读取 %s: %w", npmrcPath, readErr)
	}

	hasRoute, hasAuth := inspectUserNpmrc(string(rawNpmrc), verdaccioHostAliases(parsed.Host))
	if !hasRoute {
		findings = append(findings, Finding{
			File: "~/.npmrc",
			Message: fmt.Sprintf(
				"本机 ~/.npmrc 未找到指向 %s 的 registry 配置（例如 @scope:registry=%s/）",
				baseURL, baseURL,
			),
		})
	}
	if !hasAuth {
		findings = append(findings, Finding{
			File: "~/.npmrc",
			Message: fmt.Sprintf(
				"本机 ~/.npmrc 未找到指向 %s 的认证配置（例如 //%s/:_authToken=<token>）",
				baseURL, parsed.Host,
			),
		})
	}

	if len(findings) == 0 && out != nil {
		fmt.Fprintf(out, "[INFO] ts-pkg-verdaccio-probe: 本地 Verdaccio 在线（%s），~/.npmrc 路由与认证已就绪\n", baseURL)
	}
	return findings, nil
}

// verdaccioHostAliases 把 localhost:<port> 与 127.0.0.1:<port> 视为等价本地别名。
func verdaccioHostAliases(host string) []string {
	h := strings.ToLower(strings.TrimSpace(host))
	aliases := []string{h}
	switch {
	case strings.HasPrefix(h, "127.0.0.1:"):
		aliases = append(aliases, "localhost:"+strings.TrimPrefix(h, "127.0.0.1:"))
	case strings.HasPrefix(h, "localhost:"):
		aliases = append(aliases, "127.0.0.1:"+strings.TrimPrefix(h, "localhost:"))
	case h == "127.0.0.1":
		aliases = append(aliases, "localhost")
	case h == "localhost":
		aliases = append(aliases, "127.0.0.1")
	}
	return aliases
}

func containsAnyHost(s string, hosts []string) bool {
	lower := strings.ToLower(s)
	for _, h := range hosts {
		if strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

func inspectUserNpmrc(data string, hosts []string) (hasRoute, hasAuth bool) {
	for _, raw := range strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(val)
		kl := strings.ToLower(k)
		if (kl == "registry" || strings.HasSuffix(kl, ":registry")) && containsAnyHost(v, hosts) {
			hasRoute = true
		}
		if isNpmrcAuthKey(kl) && strings.TrimSpace(v) != "" && (containsAnyHost(k, hosts) || kl == "_authtoken" || kl == "_auth") {
			hasAuth = true
		}
	}
	return hasRoute, hasAuth
}
