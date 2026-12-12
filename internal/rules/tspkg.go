package rules

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ts-pkg-verdaccio：TypeScript npm 包本地 Verdaccio 发包规范。
// 仅用于 TypeScript 包开发仓（--preset ts-pkg）；Web / WebView 应用（--preset ts）不启用本规则。

const tsPkgVerdaccioAllowMarker = "exdevai:allow-ts-pkg-verdaccio"

var (
	pnpmLinkRe = regexp.MustCompile(`(?:^|[\s:'"])link:(?:\.\.?/|/|~)`)
)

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

func checkTSPkgVerdaccio(root string, files []string) ([]Finding, error) {
	var out []Finding
	for _, rel := range files {
		base := path.Base(rel)
		if base != "package.json" && base != ".npmrc" && base != "pnpm-workspace.yaml" && base != "pnpm-lock.yaml" {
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
			out = append(out, scanTSPkgJSON(rel, data)...)
		case ".npmrc":
			out = append(out, scanTSPkgNpmrc(rel, data)...)
		case "pnpm-workspace.yaml", "pnpm-lock.yaml":
			out = append(out, scanTSPkgPNPMYAML(rel, data)...)
		}
	}
	return out, nil
}

func scanTSPkgJSON(rel, data string) []Finding {
	var pkg tsPkgManifest
	if err := json.Unmarshal([]byte(data), &pkg); err != nil {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	var out []Finding

	// 1. 非 private 包禁止在 package.json 写死 publishConfig.registry（会覆盖 pnpm publish --registry）
	if !pkg.Private && pkg.PublishConfig != nil {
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

	// 2. 禁止在依赖与 overrides 中提交 link: 本地链接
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
