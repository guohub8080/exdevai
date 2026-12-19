package rules

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCargoBuildRustcWrapper(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want string
		ok   bool
	}{
		{
			name: "双引号标准配置",
			toml: "# comment\n[build]\njobs = 8\nrustc-wrapper = \"sccache\" # inline\n",
			want: "sccache",
			ok:   true,
		},
		{
			name: "单引号Windows路径",
			toml: "[target.x86_64-pc-windows-msvc]\r\nlinker = \"rust-lld\"\r\n\r\n[build]\r\nrustc-wrapper = 'C:\\tools\\sccache.exe'\r\n",
			want: `C:\tools\sccache.exe`,
			ok:   true,
		},
		{
			name: "双引号转义反斜杠",
			toml: "[build]\nrustc-wrapper = \"C:\\\\Users\\\\dev\\\\bin\\\\sccache.exe\"\n",
			want: `C:\Users\dev\bin\sccache.exe`,
			ok:   true,
		},
		{
			name: "非build节不生效",
			toml: "[env]\nrustc-wrapper = \"sccache\"\n",
			want: "",
			ok:   false,
		},
		{
			name: "仅注释掉的配置不算启用",
			toml: "[build]\n# rustc-wrapper = \"sccache\"\njobs = 4\n",
			want: "",
			ok:   false,
		},
	}
	for _, tc := range cases {
		got, ok := parseCargoBuildRustcWrapper(tc.toml)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: parseCargoBuildRustcWrapper = (%q, %v), 期望 (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestRustSccacheProbe(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	fakeExe := filepath.Join(t.TempDir(), "sccache.exe")
	if err := os.WriteFile(fakeExe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	makeDeps := func(ci bool, env map[string]string, inPath bool) rustSccacheProbeDeps {
		return rustSccacheProbeDeps{
			isCI: func() bool { return ci },
			lookupEnv: func(k string) string {
				if env == nil {
					return ""
				}
				return env[k]
			},
			lookPath: func(file string) (string, error) {
				if inPath && file == "sccache" {
					return "/usr/local/bin/sccache", nil
				}
				return "", errors.New("not found")
			},
			userHome: func() (string, error) { return home, nil },
			statFile: os.Stat,
			readFile: os.ReadFile,
		}
	}

	// 1) CI 环境自动跳过并放行
	var out bytes.Buffer
	findings, err := runRustSccacheProbe(root, &out, makeDeps(true, nil, false))
	if err != nil || len(findings) != 0 || !strings.Contains(out.String(), "检测到 CI 环境，自动跳过") {
		t.Fatalf("CI 环境应自动跳过: findings=%+v err=%v out=%q", findings, err, out.String())
	}

	// 2) 未装 sccache 且未配 Cargo -> 同时报两项清晰指引
	out.Reset()
	findings, err = runRustSccacheProbe(root, &out, makeDeps(false, nil, false))
	if err != nil || len(findings) != 2 {
		t.Fatalf("双缺失应报 2 项: findings=%+v err=%v", findings, err)
	}
	if !strings.Contains(findings[0].Message, "winget install Mozilla.sccache") || !strings.Contains(findings[1].Message, "rustc-wrapper") {
		t.Errorf("错误指引不完整: %+v", findings)
	}

	// 3) 装了 sccache 且 ~/.cargo/config.toml 配了 [build] rustc-wrapper = "sccache" -> 通过
	cargoDir := filepath.Join(home, ".cargo")
	if err := os.MkdirAll(cargoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cargoCfg := filepath.Join(cargoDir, "config.toml")
	if err := os.WriteFile(cargoCfg, []byte("[build]\njobs = 12\nrustc-wrapper = \"sccache\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	findings, err = runRustSccacheProbe(root, &out, makeDeps(false, nil, true))
	if err != nil || len(findings) != 0 || !strings.Contains(out.String(), "本机 sccache 就绪（~/.cargo/config.toml）") {
		t.Fatalf("就绪时应通过: findings=%+v err=%v out=%q", findings, err, out.String())
	}

	// 4) ~/.cargo/config.toml 配了别的 wrapper -> 明确报错
	if err := os.WriteFile(cargoCfg, []byte("[build]\nrustc-wrapper = \"custom-wrap\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	findings, err = runRustSccacheProbe(root, &out, makeDeps(false, nil, true))
	if err != nil || len(findings) != 1 || !strings.Contains(findings[0].Message, "custom-wrap") {
		t.Fatalf("非 sccache wrapper 应报错: findings=%+v err=%v", findings, err)
	}

	// 5) RUSTC_WRAPPER 指向绝对路径的真实 sccache.exe（即使不在 PATH）-> 通过
	out.Reset()
	findings, err = runRustSccacheProbe(root, &out, makeDeps(false, map[string]string{"RUSTC_WRAPPER": fakeExe}, false))
	if err != nil || len(findings) != 0 || !strings.Contains(out.String(), "RUSTC_WRAPPER") {
		t.Fatalf("绝对路径 RUSTC_WRAPPER 应通过: findings=%+v err=%v out=%q", findings, err, out.String())
	}

	// 6) 项目内 .cargo/config.toml 优先覆盖 ~/.cargo/config.toml
	projCargoDir := filepath.Join(root, ".cargo")
	if err := os.MkdirAll(projCargoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projCargoDir, "config.toml"), []byte("[build]\nrustc-wrapper = \"sccache\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	findings, err = runRustSccacheProbe(root, &out, makeDeps(false, nil, true))
	if err != nil || len(findings) != 0 || !strings.Contains(out.String(), ".cargo/config.toml") {
		t.Fatalf("项目内 .cargo/config.toml 应生效: findings=%+v err=%v out=%q", findings, err, out.String())
	}

	// 7) 通过 Run 入口验证 CI 环境变量端到端集成
	repo := seedRepo(t, map[string]string{"Cargo.toml": "[package]\nname = \"demo\"\n"})
	t.Setenv("CI", "true")
	var runOut bytes.Buffer
	ok, err := Run(Options{Root: repo.Root, Out: &runOut}, []string{"rust-sccache-probe"})
	if err != nil || !ok || !strings.Contains(runOut.String(), "检测到 CI 环境，自动跳过") {
		t.Fatalf("Run(rust-sccache-probe) in CI = (%v, %v)\n%s", ok, err, runOut.String())
	}

	// 确保未用变量不告警（statFile 返回的接口类型校验）
	var _ fs.FileInfo
}
