package rules

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// rust-sccache-probe：Rust 多 worktree 编译缓存探针（对齐 ts-pkg-verdaccio-probe 模式）。
//
// 校验两项本机环境条件：
//   1. 本机已安装可执行文件 sccache（在 PATH 中，或配置的 rustc-wrapper 指向实际存在的 sccache 路径）；
//   2. Cargo 已启用 rustc-wrapper = "sccache"（通过 RUSTC_WRAPPER / CARGO_BUILD_RUSTC_WRAPPER，
//      或仓库 .cargo/config(.toml) / $CARGO_HOME/config(.toml) / ~/.cargo/config(.toml) 的 [build] 节）。
// CI 环境（CI=true / 1 或 GITHUB_ACTIONS=true）自动跳过并输出 [INFO]，绝不误伤远端构建。

type rustSccacheProbeDeps struct {
	isCI       func() bool
	lookupEnv  func(string) string
	lookPath   func(string) (string, error)
	userHome   func() (string, error)
	statFile   func(string) (fs.FileInfo, error)
	readFile   func(string) ([]byte, error)
}

func defaultRustSccacheProbeDeps() rustSccacheProbeDeps {
	return rustSccacheProbeDeps{
		isCI:      isCIEnv,
		lookupEnv: os.Getenv,
		lookPath:  exec.LookPath,
		userHome:  os.UserHomeDir,
		statFile:  os.Stat,
		readFile:  os.ReadFile,
	}
}

func checkRustSccacheProbe(root string, out io.Writer) ([]Finding, error) {
	return runRustSccacheProbe(root, out, defaultRustSccacheProbeDeps())
}

func runRustSccacheProbe(root string, out io.Writer, deps rustSccacheProbeDeps) ([]Finding, error) {
	if deps.isCI() {
		if out != nil {
			fmt.Fprintln(out, "[INFO] rust-sccache-probe: 检测到 CI 环境，自动跳过本机 sccache 探测")
		}
		return nil, nil
	}

	wrapperVal, wrapperSource, otherWrapper, otherSource, err := findCargoSccacheWrapper(root, deps)
	if err != nil {
		return nil, err
	}

	binFound := false
	if _, lpErr := deps.lookPath("sccache"); lpErr == nil {
		binFound = true
	} else if wrapperVal != "" && hasPathSep(wrapperVal) {
		if info, stErr := deps.statFile(wrapperVal); stErr == nil && !info.IsDir() {
			binFound = true
		}
	}

	var findings []Finding
	if !binFound {
		findings = append(findings, Finding{
			File: "sccache",
			Message: "本机未找到 sccache 可执行文件（多 worktree 编译 Rust 推荐强制启用以跨分支复用依赖缓存）；" +
				"请安装（Windows: winget install Mozilla.sccache / macOS: brew install sccache / 通用: cargo install sccache --locked），" +
				"若本项目不需要探测请从 guards.rules 移除 rust-sccache-probe",
		})
	}

	if wrapperSource == "" {
		if otherWrapper != "" {
			findings = append(findings, Finding{
				File: otherSource,
				Message: fmt.Sprintf(
					"Cargo 当前 rustc-wrapper 为 %q 而非 sccache；请改为 rustc-wrapper = \"sccache\"（或设置 RUSTC_WRAPPER=sccache）",
					otherWrapper,
				),
			})
		} else {
			findings = append(findings, Finding{
				File: "~/.cargo/config.toml",
				Message: "Cargo 未启用 sccache 编译缓存；请在 ~/.cargo/config.toml 加入 [build] rustc-wrapper = \"sccache\"" +
					"（或设置环境变量 RUSTC_WRAPPER=sccache，建议同时设 SCCACHE_CACHE_SIZE=20G）",
			})
		}
	}

	if len(findings) == 0 && out != nil {
		fmt.Fprintf(out, "[INFO] rust-sccache-probe: 本机 sccache 就绪（%s）\n", wrapperSource)
	}
	return findings, nil
}

// findCargoSccacheWrapper 按 Cargo 优先级检查环境变量、项目 .cargo/config(.toml)、$CARGO_HOME 与 ~/.cargo。
func findCargoSccacheWrapper(root string, deps rustSccacheProbeDeps) (wrapper, source, otherWrapper, otherSource string, err error) {
	// 1. 环境变量：RUSTC_WRAPPER 与 CARGO_BUILD_RUSTC_WRAPPER
	for _, envKey := range []string{"RUSTC_WRAPPER", "CARGO_BUILD_RUSTC_WRAPPER"} {
		if v := strings.TrimSpace(deps.lookupEnv(envKey)); v != "" {
			if isSccacheWrapper(v) {
				return v, envKey, "", "", nil
			}
			if otherWrapper == "" {
				otherWrapper, otherSource = v, envKey
			}
		}
	}

	// 2. 候选 Cargo 配置文件：仓库 .cargo/config(.toml) > $CARGO_HOME/config(.toml) > ~/.cargo/config(.toml)
	type candidate struct {
		absPath string
		label   string
	}
	var candidates []candidate
	seen := map[string]bool{}
	addCandidate := func(absPath, label string) {
		clean := filepath.Clean(absPath)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		candidates = append(candidates, candidate{absPath: clean, label: label})
	}

	if strings.TrimSpace(root) != "" {
		addCandidate(filepath.Join(root, ".cargo", "config.toml"), ".cargo/config.toml")
		addCandidate(filepath.Join(root, ".cargo", "config"), ".cargo/config")
	}
	if cargoHome := strings.TrimSpace(deps.lookupEnv("CARGO_HOME")); cargoHome != "" {
		addCandidate(filepath.Join(cargoHome, "config.toml"), "$CARGO_HOME/config.toml")
		addCandidate(filepath.Join(cargoHome, "config"), "$CARGO_HOME/config")
	}
	if home, hErr := deps.userHome(); hErr == nil && strings.TrimSpace(home) != "" {
		addCandidate(filepath.Join(home, ".cargo", "config.toml"), "~/.cargo/config.toml")
		addCandidate(filepath.Join(home, ".cargo", "config"), "~/.cargo/config")
	}

	for _, c := range candidates {
		data, rErr := deps.readFile(c.absPath)
		if errors.Is(rErr, fs.ErrNotExist) {
			continue
		}
		if rErr != nil {
			return "", "", "", "", fmt.Errorf("读取 %s: %w", c.label, rErr)
		}
		if w, ok := parseCargoBuildRustcWrapper(string(data)); ok {
			if isSccacheWrapper(w) {
				return w, c.label, "", "", nil
			}
			if otherWrapper == "" {
				otherWrapper, otherSource = w, c.label
			}
		}
	}

	return "", "", otherWrapper, otherSource, nil
}

// isSccacheWrapper 判定配置的 rustc-wrapper 字符串是否指向 sccache（兼容绝对路径、Windows 反斜杠与 .exe 后缀）。
func isSccacheWrapper(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	base := path.Base(strings.ReplaceAll(s, `\`, "/"))
	lower := strings.ToLower(base)
	return lower == "sccache" || lower == "sccache.exe"
}

func hasPathSep(s string) bool {
	return strings.ContainsAny(s, `/\`)
}

// parseCargoBuildRustcWrapper 从 Cargo config TOML 中提取 [build] 节的 rustc-wrapper 值（兼容双引号、单引号与行内注释）。
func parseCargoBuildRustcWrapper(data string) (string, bool) {
	section := ""
	lines := strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(stripTOMLComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if strings.HasPrefix(line, "[[") {
				section = ""
				continue
			}
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if !((section == "build" && key == "rustc-wrapper") || (section == "" && key == "build.rustc-wrapper")) {
			continue
		}
		val, ok := unquoteTOMLString(strings.TrimSpace(v))
		if ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), true
		}
	}
	return "", false
}

// stripTOMLComment 去掉 TOML 行中引号之外的 # 注释。
func stripTOMLComment(line string) string {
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
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' {
			return line[:i]
		}
	}
	return line
}

func unquoteTOMLString(raw string) (string, bool) {
	if len(raw) < 2 {
		return "", false
	}
	if raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1], true
	}
	if raw[0] == '"' && raw[len(raw)-1] == '"' {
		var b strings.Builder
		inner := raw[1 : len(raw)-1]
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case '\\', '"':
					b.WriteByte(inner[i])
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte(inner[i])
				}
				continue
			}
			b.WriteByte(inner[i])
		}
		return b.String(), true
	}
	return "", false
}
