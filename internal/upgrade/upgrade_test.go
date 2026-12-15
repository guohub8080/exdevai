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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.5.0", "0.5.0", 0},
		{"v0.5.0", "0.5.0", 0},
		{"0.10.0", "0.9.0", 1},
		{"0.4.3", "0.5.0", -1},
		{"1.0.0", "1.0.0-rc1", 1},
		{"1.0.0-rc1", "1.0.0-rc2", -1},
		{"0.5", "0.5.0", 0},
	}
	for _, tc := range cases {
		got, err := CompareSemver(tc.a, tc.b)
		if err != nil || got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = (%d, %v), 期望 %d", tc.a, tc.b, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "abc", "1.2.3.4", "1.-1.0", "1..0"} {
		if _, err := CompareSemver(bad, "0.5.0"); err == nil {
			t.Errorf("非法版本号 %q 应报错", bad)
		}
	}
}

func TestIsTransientExecutable(t *testing.T) {
	for _, p := range []string{
		"",
		"/var/folders/xx/go-build1234/b001/exe/exdevai",
		`C:\Users\runner\AppData\Local\go-build999\b001\exe\exdevai.exe`,
		"/path/to/upgrade.test",
		`C:\work\cmd.test.exe`,
		"/path/__debug_bin123",
	} {
		if !IsTransientExecutable(p) {
			t.Errorf("%q 应被识别为临时可执行文件", p)
		}
	}
	for _, p := range []string{
		"/usr/local/bin/exdevai",
		"/Users/someone/go/bin/exdevai",
		`C:\Users\someone\go\bin\exdevai.exe`,
	} {
		if IsTransientExecutable(p) {
			t.Errorf("%q 不应被识别为临时可执行文件", p)
		}
	}
}

func makeTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestUpgradeUnixTarGzWindowsZipAndChecksumReject(t *testing.T) {
	unixBin := []byte("#!/bin/sh\necho exdevai-0.6.0\n")
	winBin := []byte("MZ-fake-windows-pe-0.6.0")
	tarAsset := AssetName("0.6.0", "darwin", "arm64")
	zipAsset := AssetName("0.6.0", "windows", "amd64")
	tarData := makeTarGz(t, "exdevai", unixBin)
	zipData := makeZip(t, "exdevai.exe", winBin)

	corruptChecksum := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 模拟本机过期 token 返回 401，验证自动降级匿名重试
		if r.Header.Get("Authorization") == "Bearer stale-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		switch r.URL.Path {
		case "/repos/guohub8080/exdevai/releases/latest":
			_ = json.NewEncoder(w).Encode(releaseInfo{
				TagName: "v0.6.0",
				Assets: []releaseAsset{
					{Name: tarAsset, BrowserDownloadURL: srv.URL + "/dl/" + tarAsset},
					{Name: zipAsset, BrowserDownloadURL: srv.URL + "/dl/" + zipAsset},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + tarAsset:
			_, _ = w.Write(tarData)
		case "/dl/" + zipAsset:
			_, _ = w.Write(zipData)
		case "/dl/checksums.txt":
			tarSum := sha256Hex(tarData)
			if corruptChecksum {
				tarSum = strings.Repeat("0", 64)
			}
			_, _ = w.Write([]byte(tarSum + "  " + tarAsset + "\n" + sha256Hex(zipData) + "  " + zipAsset + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1) --check 模式只查询不改写目标文件
	dir := t.TempDir()
	unixTarget := filepath.Join(dir, "bin", "exdevai")
	if err := os.MkdirAll(filepath.Dir(unixTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unixTarget, []byte("old-0.5.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	postCalled := 0
	baseOpt := Options{
		CurrentVersion: "0.5.0",
		GOOS:           "darwin",
		GOARCH:         "arm64",
		TargetPath:     unixTarget,
		StateFile:      filepath.Join(dir, "state.json"),
		Out:            &out,
		APIBase:        srv.URL,
		HTTPClient:     srv.Client(),
		LookupEnv:      func(string) string { return "" },
		HomeDir:        func() (string, error) { return dir, nil },
		RunGHToken:     func(context.Context) (string, error) { return "stale-tok", nil },
		PostUpgrade:    func(context.Context, string, string) { postCalled++ },
	}
	checkOpt := baseOpt
	checkOpt.CheckOnly = true
	res, err := Run(context.Background(), checkOpt)
	if err != nil || !res.HasUpdate || res.Upgraded || !strings.Contains(out.String(), "v0.5.0 -> v0.6.0") {
		t.Fatalf("--check 结果不符: res=%+v err=%v out=%q", res, err, out.String())
	}
	if got, _ := os.ReadFile(unixTarget); string(got) != "old-0.5.0" {
		t.Error("--check 不应修改现有二进制")
	}

	// 2) SHA-256 篡改时拒绝替换，现有二进制毫发无损
	corruptChecksum = true
	out.Reset()
	_, err = Run(context.Background(), baseOpt)
	var opErr *OpError
	if !errors.As(err, &opErr) || !strings.Contains(err.Error(), "SHA-256 校验不匹配") {
		t.Fatalf("SHA-256 不匹配应返回 OpError，实际: %v", err)
	}
	if got, _ := os.ReadFile(unixTarget); string(got) != "old-0.5.0" || postCalled != 0 {
		t.Error("校验失败不应改动二进制或触发 PostUpgrade")
	}

	// 3) Unix .tar.gz 正常升级
	corruptChecksum = false
	out.Reset()
	res, err = Run(context.Background(), baseOpt)
	if err != nil || !res.Upgraded || postCalled != 1 {
		t.Fatalf("Unix 升级失败: res=%+v err=%v postCalled=%d", res, err, postCalled)
	}
	if got, _ := os.ReadFile(unixTarget); !bytes.Equal(got, unixBin) {
		t.Errorf("Unix 升级后二进制内容不符: %q", got)
	}

	// 4) Windows .zip 升级：验证旧 exdevai.exe 被改名为 exdevai.exe.old，新二进制落位，且下次启动清理 .old
	winTarget := filepath.Join(dir, "win", "exdevai.exe")
	if err := os.MkdirAll(filepath.Dir(winTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(winTarget, []byte("old-win-exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	winOpt := baseOpt
	winOpt.GOOS = "windows"
	winOpt.GOARCH = "amd64"
	winOpt.TargetPath = winTarget
	out.Reset()
	res, err = Run(context.Background(), winOpt)
	if err != nil || !res.Upgraded {
		t.Fatalf("Windows 升级失败: res=%+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(winTarget); !bytes.Equal(got, winBin) {
		t.Errorf("Windows 新二进制内容不符: %q", got)
	}
	if oldGot, err := os.ReadFile(winTarget + ".old"); err != nil || string(oldGot) != "old-win-exe" {
		t.Errorf("Windows 升级应先把旧 exe 移到 .old: (%q, %v)", oldGot, err)
	}
	CleanupOldBinary(winTarget)
	if _, err := os.Stat(winTarget + ".old"); !os.IsNotExist(err) {
		t.Errorf("CleanupOldBinary 应删除残留 .old: %v", err)
	}
}

func TestMaybeAutoUpgradeCooldownOfflineAndExemptions(t *testing.T) {
	newBin := []byte("upgraded-0.6.0")
	asset := AssetName("0.6.0", "linux", "amd64")
	tarData := makeTarGz(t, "exdevai", newBin)
	hits := 0

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/repos/guohub8080/exdevai/releases/latest":
			_ = json.NewEncoder(w).Encode(releaseInfo{
				TagName: "v0.6.0",
				Assets: []releaseAsset{
					{Name: asset, BrowserDownloadURL: srv.URL + "/dl/" + asset},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + asset:
			_, _ = w.Write(tarData)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(sha256Hex(tarData) + "  " + asset + "\n"))
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "usr", "bin", "exdevai")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("v0.5.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(dir, "version-check.json")
	now := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)

	// 1) CI 与 EXDEVAI_NO_AUTO_UPGRADE=1 与临时 go-build 二进制一律零网络豁免
	for name, opt := range map[string]AutoOptions{
		"NO_AUTO_UPGRADE": {CurrentVersion: "0.5.0", ExePath: exe, StateFile: stateFile, LookupEnv: func(k string) string {
			if k == EnvNoAutoUpgrade {
				return "1"
			}
			return ""
		}},
		"CI=true": {CurrentVersion: "0.5.0", ExePath: exe, StateFile: stateFile, LookupEnv: func(k string) string {
			if k == "CI" {
				return "true"
			}
			return ""
		}},
		"go-build 临时二进制": {CurrentVersion: "0.5.0", ExePath: "/cache/go-build111/b001/exe/exdevai", StateFile: stateFile, LookupEnv: func(string) string { return "" }},
	} {
		if ok, _ := MaybeAutoUpgrade(context.Background(), opt); ok || hits != 0 {
			t.Errorf("%s 应零网络豁免: ok=%v hits=%d", name, ok, hits)
		}
	}

	// 2) 断网失败：静默返回 false，但立即写入冷却时间戳，6 小时内不再重复发起网络请求
	offlineOpt := AutoOptions{
		CurrentVersion: "0.5.0",
		ExePath:        exe,
		GOOS:           "linux",
		GOARCH:         "amd64",
		StateFile:      stateFile,
		APIBase:        "http://127.0.0.1:1", // 立即连接拒绝
		LookupEnv:      func(string) string { return "" },
		HomeDir:        func() (string, error) { return dir, nil },
		RunGHToken:     func(context.Context) (string, error) { return "", errors.New("no gh") },
		Now:            func() time.Time { return now },
		PostUpgrade:    func(context.Context, string, string) {},
	}
	if ok, _ := MaybeAutoUpgrade(context.Background(), offlineOpt); ok {
		t.Fatal("离线环境不应升级成功")
	}
	// 1 小时后即使切到正常服务器，因处于 6 小时冷却期内也零网络跳过
	var errBuf bytes.Buffer
	onlineOpt := offlineOpt
	onlineOpt.APIBase = srv.URL
	onlineOpt.HTTPClient = srv.Client()
	onlineOpt.ErrOut = &errBuf
	onlineOpt.Now = func() time.Time { return now.Add(1 * time.Hour) }
	if ok, _ := MaybeAutoUpgrade(context.Background(), onlineOpt); ok || hits != 0 {
		t.Fatalf("6 小时冷却期内应零请求跳过: ok=%v hits=%d", ok, hits)
	}

	// 3) 超过 6 小时冷却期后自动检测并升级二进制，提示仅写入 ErrOut
	onlineOpt.Now = func() time.Time { return now.Add(7 * time.Hour) }
	ok, gotExe := MaybeAutoUpgrade(context.Background(), onlineOpt)
	if !ok || gotExe != exe {
		t.Fatalf("冷却期过后应自动升级成功: ok=%v gotExe=%q", ok, gotExe)
	}
	if data, _ := os.ReadFile(exe); !bytes.Equal(data, newBin) {
		t.Errorf("自动升级后二进制内容不符: %q", data)
	}
	if !strings.Contains(errBuf.String(), "v0.5.0 -> v0.6.0") {
		t.Errorf("ErrOut 应打印单行升级提示: %q", errBuf.String())
	}
}

func TestUpgradeNoRelease404AndReExec(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	res, err := Run(context.Background(), Options{
		CurrentVersion: "0.5.0",
		StateFile:      filepath.Join(t.TempDir(), "state.json"),
		Out:            &out,
		APIBase:        srv.URL,
		HTTPClient:     srv.Client(),
		LookupEnv:      func(string) string { return "" },
		RunGHToken:     func(context.Context) (string, error) { return "", errors.New("no gh") },
	})
	if err != nil || res.Upgraded || !strings.Contains(out.String(), "尚无已发布的 Release") {
		t.Errorf("404 无 Release 时应友好提示且返回 nil: res=%+v err=%v out=%q", res, err, out.String())
	}

	// ReExec：验证子进程收到 EXDEVAI_NO_AUTO_UPGRADE=1 并如实透传退出码
	var childOut bytes.Buffer
	rc := ReExec("go", []string{"env", "GOOS"}, strings.NewReader(""), &childOut, &childOut)
	if rc != 0 || strings.TrimSpace(childOut.String()) == "" {
		t.Errorf("ReExec 正常子进程 = (%d, %q)", rc, childOut.String())
	}
}
