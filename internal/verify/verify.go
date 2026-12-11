// Package verify 是跨平台门禁执行器：打印环境印章后按 exdevai.toml 中 [verify.<target>]
// 的顺序逐步执行命令，原样透传子进程的 stdout / stderr（直接继承、不缓冲）与真实退出码。
package verify

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil"
)

// TimeoutExitCode 是步骤超时被强制终止时的退出码（对齐 POSIX timeout(1) 约定）。
const TimeoutExitCode = 124

// Run 执行 [verify.<target>] 的全部步骤。
//
// 返回 (退出码, error)：error 非空表示用法/环境错误（调用方映射为 exit 2）；
// 否则退出码为 0，或首个失败步骤的真实退出码（超时返回 TimeoutExitCode=124；后续步骤不再执行）。
func Run(root string, cfg *config.Config, target string, out, errW io.Writer) (int, error) {
	return runWithOS(root, cfg, target, runtime.GOOS, out, errW)
}

func runWithOS(root string, cfg *config.Config, target, goos string, out, errW io.Writer) (int, error) {
	t, ok := cfg.Target(target)
	if !ok {
		names := cfg.TargetNames()
		if len(names) == 0 {
			names = []string{"（无）"}
		}
		fmt.Fprintf(out, "[INFO] 可用 targets: %s\n", strings.Join(names, ", "))
		return 2, fmt.Errorf("未定义的 verify target: %s（可用: %s）", target, strings.Join(names, ", "))
	}
	sha, err := headStamp(root)
	if err != nil {
		return 2, err
	}
	fmt.Fprintf(out, "[env] os=%s/%s git=%s\n", goos, runtime.GOARCH, sha)
	if summary := guardSummary(t); summary != "" {
		fmt.Fprintf(out, "[INFO] 资源保护: %s\n", summary)
	}
	if t.Lock != "" {
		unlock, err := acquireLock(t.Lock, target, root, out)
		if err != nil {
			return 2, err
		}
		defer unlock()
	}
	for i, step := range t.Steps {
		if !step.MatchesOS(goos) {
			fmt.Fprintf(out, "==> [%d. %s] SKIPPED (os=%s, current=%s)\n", i+1, step.Cmd, strings.Join(step.OS, ","), goos)
			continue
		}
		limit := step.Timeout
		if limit <= 0 {
			limit = t.Timeout
		}
		fmt.Fprintf(out, "==> [%d. %s]\n", i+1, step.Cmd)
		res, err := runStep(step, root, t, limit, out)
		if err != nil {
			return 2, fmt.Errorf("步骤 %d 无法启动: %w", i+1, err)
		}
		if res.code != 0 {
			if res.timedOut {
				fmt.Fprintf(errW, "==> [%d] rc=timeout FAILED (%s, limit=%s)\n", i+1, formatDuration(res.elapsed), res.limit)
			} else {
				fmt.Fprintf(errW, "==> [%d] rc=%s FAILED (%s)\n", i+1, res.rcLabel(), formatDuration(res.elapsed))
			}
			return res.code, nil
		}
		fmt.Fprintf(out, "==> [%d] OK (%s)\n", i+1, formatDuration(res.elapsed))
	}
	return 0, nil
}

// guardSummary 拼接本 target 启用的资源保护摘要（env 仅打印键名、不回显值）。
func guardSummary(t config.VerifyTarget) string {
	var parts []string
	if t.Lock != "" {
		parts = append(parts, "lock="+t.Lock)
	}
	if t.LowPriority {
		parts = append(parts, "low_priority=true")
	}
	if t.Timeout > 0 {
		parts = append(parts, "timeout="+t.Timeout.String())
	}
	if len(t.EnvOrder) > 0 {
		parts = append(parts, "env=["+strings.Join(t.EnvOrder, ", ")+"]")
	}
	return strings.Join(parts, ", ")
}

// headStamp 返回环境印章用的 HEAD 短 SHA；仓库尚无任何提交时为 "none"。
func headStamp(root string) (string, error) {
	ok, err := gitutil.IsRepo(root)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("不是一个 Git 仓库（未找到 .git）: %s", root)
	}
	sha, err := gitutil.ShortSHA(root)
	if err == nil {
		return sha, nil
	}
	var ge *gitutil.Error
	if errors.As(err, &ge) {
		if out, cerr := gitutil.New(root).Output("rev-list", "-n", "1", "--all"); cerr == nil && strings.TrimSpace(string(out)) == "" {
			return "none", nil // 空仓库：HEAD 尚未出生
		}
	}
	return "", fmt.Errorf("读取 HEAD 失败: %w", err)
}

// stepResult 是一步的执行结果。被信号终止的子进程没有退出码：按失败（code=1）处理并以 signal 标注。
type stepResult struct {
	code     int
	elapsed  time.Duration
	signal   bool
	timedOut bool
	limit    time.Duration
}

// rcLabel 返回写入 FAILED 行的退出码文本。
func (r stepResult) rcLabel() string {
	if r.timedOut {
		return "timeout"
	}
	if r.signal {
		return "signal"
	}
	return strconv.Itoa(r.code)
}

// runStep 执行一条步骤并计时；仅当进程无法启动（环境错误）时返回 error。
func runStep(step config.Step, root string, target config.VerifyTarget, limit time.Duration, out io.Writer) (stepResult, error) {
	start := time.Now()
	dir, err := stepDir(root, step.Dir)
	if err != nil {
		return stepResult{}, err
	}
	cmd := buildCommand(step.Cmd)
	cmd.Dir = dir
	if len(target.EnvOrder) > 0 {
		cmd.Env = mergeEnv(os.Environ(), target.Env, target.EnvOrder)
	}
	configureProcess(cmd, target.LowPriority, limit > 0)
	cmd.Stdout = os.Stdout // 直接继承，不经管道、不缓冲
	cmd.Stderr = os.Stderr

	var runErr error
	if limit <= 0 && !target.LowPriority {
		runErr = cmd.Run()
	} else {
		if err := cmd.Start(); err != nil {
			return stepResult{}, err
		}
		if target.LowPriority {
			applyLowPriority(cmd, out)
		}
		if limit <= 0 {
			runErr = cmd.Wait()
		} else {
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			timer := time.NewTimer(limit)
			defer timer.Stop()
			select {
			case runErr = <-done:
			case <-timer.C:
				killProcessTree(cmd)
				<-done
				return stepResult{code: TimeoutExitCode, elapsed: time.Since(start), timedOut: true, limit: limit}, nil
			}
		}
	}
	res := stepResult{elapsed: time.Since(start)}
	if runErr == nil {
		return res, nil
	}
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		if code := ee.ExitCode(); code >= 0 {
			res.code = code
			return res, nil
		}
		res.code, res.signal = 1, true
		return res, nil
	}
	return res, runErr
}

// mergeEnv 在 base 环境变量列表上按 order 覆盖或追加 overrides（Windows 上键名大小写不敏感）。
func mergeEnv(base []string, overrides map[string]string, order []string) []string {
	canon := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	drop := make(map[string]bool, len(order))
	for _, k := range order {
		drop[canon(k)] = true
	}
	out := make([]string, 0, len(base)+len(order))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		if !drop[canon(k)] {
			out = append(out, entry)
		}
	}
	for _, k := range order {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func stepDir(root, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return root, nil
	}
	p := filepath.FromSlash(dir)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("步骤工作目录不可用: %s", dir)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("步骤工作目录不是目录: %s", dir)
	}
	return p, nil
}

// buildCommand 构造步骤进程：macOS/Linux 经 `sh -c`；
// Windows 对不含 shell 元字符的常规命令直接按参数启动，否则经 `cmd /C`。
func buildCommand(cmdline string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		if !strings.ContainsAny(cmdline, "\n&|<>()^%!") {
			if args := splitWindowsArgs(cmdline); len(args) > 0 {
				return exec.Command(args[0], args[1:]...)
			}
		}
		return exec.Command("cmd", "/C", cmdline)
	}
	return exec.Command("sh", "-c", cmdline)
}

// splitWindowsArgs 按空白切分命令行并去除成对双引号（不展开变量）。
func splitWindowsArgs(s string) []string {
	var args []string
	var cur strings.Builder
	inWord, quoted := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			quoted = !quoted
			inWord = true
		case unicode.IsSpace(rune(c)) && !quoted:
			if inWord {
				args = append(args, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		args = append(args, cur.String())
	}
	return args
}

// formatDuration 以秒（不足 1 秒时以毫秒）展示耗时，如 3s、350ms。
func formatDuration(d time.Duration) string {
	if d >= time.Second {
		return d.Truncate(time.Second).String()
	}
	return d.Truncate(time.Millisecond).String()
}
