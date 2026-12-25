// Package verify 是跨平台门禁执行器：打印环境印章后按 exdevai.toml 中 [verify.<target>]
// 的顺序逐步执行命令（或借用目标的资源保护执行单条临时命令），原样透传子进程的 stdout / stderr
// （直接继承、不缓冲）与真实退出码，并在中断或超时时回收整棵子进程树后再释放资源锁。
package verify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/governance"
)

// TimeoutExitCode 是步骤超时或等锁超时被终止时的退出码（对齐 POSIX timeout(1) 约定）。
const TimeoutExitCode = 124

// Options 控制 verify.RunWithOptions 的全量模式与工单基线解析行为。
type Options struct {
	Full      bool   // 强制全量模式（跳过缓存读取、忽略 changed_cmd、优先执行 full_cmd）
	EnvTicket string // EXDEVAI_TICKET 环境变量（用于解析活跃工单的 base_commit）
}

// Run 执行 [verify.<target>] 的全部步骤。
//
// 返回 (退出码, error)：error 非空表示用法/环境错误（调用方映射为 exit 2）；
// 否则退出码为 0，或首个失败步骤的真实退出码（超时返回 TimeoutExitCode=124，中断返回 1；后续步骤不再执行）。
func Run(root string, cfg *config.Config, target string, out, errW io.Writer) (int, error) {
	return RunWithOptions(root, cfg, target, Options{}, out, errW)
}

// RunWithOptions 按指定选项执行 [verify.<target>] 的全部步骤（支持 --full 全量切换、活跃工单 base_commit 增量命令与跨 worktree 输入指纹缓存）。
func RunWithOptions(root string, cfg *config.Config, target string, opts Options, out, errW io.Writer) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), verifySignals()...)
	defer stop()
	return runWithContextOpts(ctx, root, cfg, target, runtime.GOOS, opts, nil, out, errW)
}

// RunExec 复用 [verify.<target>] 的资源保护（lock / lock_timeout / low_priority / timeout / env），
// 直接以参数数组执行单条临时命令（不经 shell 二次拆词）；dir 为空时在仓库根执行。
func RunExec(root string, cfg *config.Config, target, dir string, argv []string, out, errW io.Writer) (int, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return 2, errors.New("缺少要执行的命令（用法: exdevai verify <target> [--dir <subdir>] -- <cmd> [args...]）")
	}
	ctx, stop := signal.NotifyContext(context.Background(), verifySignals()...)
	defer stop()
	step := execStep{label: formatArgv(argv), argv: append([]string(nil), argv...), dir: dir}
	return runWithContextOpts(ctx, root, cfg, target, runtime.GOOS, Options{}, []execStep{step}, out, errW)
}

type execStep struct {
	label         string
	cmdLine       string
	fullRefCmd    string
	fullCmd       string
	isIncremental bool
	inputs        []string
	argv          []string
	dir           string
	os            []string
	timeout       time.Duration
}

func (s execStep) matchesOS(goos string) bool {
	return (config.Step{OS: s.os}).MatchesOS(goos)
}

func runWithOS(root string, cfg *config.Config, target, goos string, out, errW io.Writer) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), verifySignals()...)
	defer stop()
	return runWithContextOpts(ctx, root, cfg, target, goos, Options{}, nil, out, errW)
}

func runWithContext(ctx context.Context, root string, cfg *config.Config, target, goos string, override []execStep, out, errW io.Writer) (int, error) {
	return runWithContextOpts(ctx, root, cfg, target, goos, Options{}, override, out, errW)
}

func isTruthyEnv(v string) bool {
	s := strings.TrimSpace(v)
	return s == "1" || strings.EqualFold(s, "true")
}

func hasEnvKey(env map[string]string, name string) bool {
	if len(env) == 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		for k := range env {
			if strings.EqualFold(k, name) {
				return true
			}
		}
		return false
	}
	_, ok := env[name]
	return ok
}

func resolveBaseCommit(root string, targetEnv map[string]string, envTicket string) string {
	for _, cand := range []string{targetEnv["EXDEVAI_BASE_COMMIT"], os.Getenv("EXDEVAI_BASE_COMMIT")} {
		cand = strings.TrimSpace(cand)
		if cand == "" || !gitutil.IsValidSHA(cand) {
			continue
		}
		if ok, err := gitutil.CommitExists(root, cand); err == nil && ok {
			return cand
		}
	}
	return governance.ResolveVerifyBaseCommit(root, envTicket)
}

func runWithContextOpts(ctx context.Context, root string, cfg *config.Config, target, goos string, opts Options, override []execStep, out, errW io.Writer) (int, error) {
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
		unlock, code, err := acquireLock(ctx, t.LockTimeout, t.Lock, target, root, out, errW)
		if err != nil {
			return 2, err
		}
		if code != 0 {
			return code, nil
		}
		defer unlock()
	}

	full := opts.Full || isTruthyEnv(os.Getenv("EXDEVAI_VERIFY_FULL")) || isTruthyEnv(t.Env["EXDEVAI_VERIFY_FULL"])
	baseCommit := resolveBaseCommit(root, t.Env, opts.EnvTicket)

	var extraEnv map[string]string
	var extraOrder []string
	addExtraEnv := func(k, v string) {
		if hasEnvKey(t.Env, k) {
			return
		}
		if extraEnv == nil {
			extraEnv = make(map[string]string, 2)
		}
		extraEnv[k] = v
		extraOrder = append(extraOrder, k)
	}
	if baseCommit != "" {
		addExtraEnv("EXDEVAI_BASE_COMMIT", baseCommit)
	}
	if full {
		addExtraEnv("EXDEVAI_VERIFY_FULL", "1")
	}

	steps := override
	if steps == nil {
		steps = make([]execStep, len(t.Steps))
		for i, st := range t.Steps {
			effectiveCmd := st.Cmd
			isIncremental := false
			if full {
				if st.FullCmd != "" {
					effectiveCmd = st.FullCmd
				}
			} else if st.ChangedCmd != "" && baseCommit != "" {
				effectiveCmd = strings.ReplaceAll(st.ChangedCmd, config.BaseCommitPlaceholder, baseCommit)
				isIncremental = true
			}
			steps[i] = execStep{
				label:         effectiveCmd,
				cmdLine:       effectiveCmd,
				fullRefCmd:    st.Cmd,
				fullCmd:       st.FullCmd,
				isIncremental: isIncremental,
				inputs:        st.Inputs,
				dir:           st.Dir,
				os:            st.OS,
				timeout:       st.Timeout,
			}
		}
	}

	var (
		cache           *verifyCache
		cacheInited     bool
		candidates      []string
		candidatesReady bool
		candidatesErr   error
	)
	getCache := func() *verifyCache {
		if !cacheInited {
			cacheInited = true
			cache = openVerifyCache(root)
		}
		return cache
	}
	getCandidates := func() ([]string, error) {
		if !candidatesReady {
			candidatesReady = true
			candidates, candidatesErr = gitutil.CandidateInputFiles(root)
		}
		return candidates, candidatesErr
	}

	for i, step := range steps {
		if !step.matchesOS(goos) {
			fmt.Fprintf(out, "==> [%d. %s] SKIPPED (os=%s, current=%s)\n", i+1, step.label, strings.Join(step.os, ","), goos)
			continue
		}
		var (
			inputsDigest string
			fullKey      string
			incKey       string
		)
		if len(step.inputs) > 0 {
			checkStart := time.Now()
			if cands, cerr := getCandidates(); cerr == nil {
				if digest, derr := computeInputsDigest(root, goos, step.dir, step.inputs, t, cands); derr == nil {
					inputsDigest = digest
					fullKey = buildFullCacheKey(step.fullRefCmd, inputsDigest)
					if step.isIncremental {
						incKey = buildIncCacheKey(step.cmdLine, baseCommit, inputsDigest)
					}
					if !full {
						c := getCache()
						var hit bool
						if step.isIncremental {
							hit = c.hasAny(fullKey, incKey)
						} else {
							hit = c.hasAny(fullKey)
						}
						if hit {
							fmt.Fprintf(out, "==> [%d. %s] CACHED (%s)\n", i+1, step.label, formatDuration(time.Since(checkStart)))
							continue
						}
					}
				}
			}
		}
		limit := step.timeout
		if limit <= 0 {
			limit = t.Timeout
		}
		fmt.Fprintf(out, "==> [%d. %s]\n", i+1, step.label)
		res, err := runStep(ctx, step, root, t, extraEnv, extraOrder, limit, out)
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
		if len(step.inputs) > 0 && inputsDigest != "" {
			c := getCache()
			if step.isIncremental {
				c.put(target, step.cmdLine, incKey)
			} else {
				keys := []string{fullKey}
				if full && step.fullCmd != "" && step.fullCmd != step.fullRefCmd {
					keys = append(keys, buildFullCacheKey(step.fullCmd, inputsDigest))
				}
				c.put(target, step.cmdLine, keys...)
			}
		}
		fmt.Fprintf(out, "==> [%d] OK (%s)\n", i+1, formatDuration(res.elapsed))
	}
	return 0, nil
}

// guardSummary 拼接本 target 启用的资源保护摘要（env 仅打印键名、不回显值；prepend_path 仅打印条数、不回显本机路径）。
func guardSummary(t config.VerifyTarget) string {
	var parts []string
	if t.Lock != "" {
		parts = append(parts, "lock="+t.Lock)
	}
	if t.LockTimeout > 0 {
		parts = append(parts, "lock_timeout="+t.LockTimeout.String())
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
	if len(t.PrependPath) > 0 {
		parts = append(parts, fmt.Sprintf("prepend_path=%d", len(t.PrependPath)))
	}
	if t.LocalOverride {
		parts = append(parts, "local="+config.LocalFileName)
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
// 无论超时还是收到中断信号，都会先终止整棵子进程树并完成 Wait 回收再返回，确保锁释放时无孤儿残留。
func runStep(ctx context.Context, step execStep, root string, target config.VerifyTarget, extraEnv map[string]string, extraOrder []string, limit time.Duration, out io.Writer) (stepResult, error) {
	start := time.Now()
	if ctx.Err() != nil {
		return stepResult{code: 1, elapsed: time.Since(start), signal: true}, nil
	}
	dir, err := stepDir(root, step.dir)
	if err != nil {
		return stepResult{}, err
	}
	prependDirs := resolvePrependPaths(root, target.PrependPath)
	var cmd *exec.Cmd
	if len(step.argv) > 0 {
		exe := step.argv[0]
		if found, ok := resolveExecutableInDirs(exe, prependDirs); ok {
			exe = found
		}
		cmd = exec.Command(exe, step.argv[1:]...)
	} else {
		cmd = buildCommandWithDirs(step.cmdLine, prependDirs)
	}
	cmd.Dir = dir
	if len(target.EnvOrder) > 0 || len(extraOrder) > 0 || len(prependDirs) > 0 {
		env := os.Environ()
		if len(extraOrder) > 0 {
			env = mergeEnv(env, extraEnv, extraOrder)
		}
		if len(target.EnvOrder) > 0 {
			env = mergeEnv(env, target.Env, target.EnvOrder)
		}
		if len(prependDirs) > 0 {
			env = prependPathEnv(env, prependDirs)
		}
		cmd.Env = env
	}
	configureProcess(cmd, target.LowPriority)
	cmd.Stdout = os.Stdout // 直接继承，不经管道、不缓冲
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return stepResult{}, err
	}
	terminate, cleanup := attachProcessGuard(cmd)
	defer cleanup()
	if target.LowPriority {
		applyLowPriority(cmd, out)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var timerC <-chan time.Time
	if limit > 0 {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		timerC = timer.C
	}

	var runErr error
	select {
	case runErr = <-done:
	case <-timerC:
		terminate()
		<-done
		return stepResult{code: TimeoutExitCode, elapsed: time.Since(start), timedOut: true, limit: limit}, nil
	case <-ctx.Done():
		terminate()
		<-done
		return stepResult{code: 1, elapsed: time.Since(start), signal: true}, nil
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

// resolvePrependPaths 将相对路径按仓库根解析为绝对目录路径。
func resolvePrependPaths(root string, dirs []string) []string {
	if len(dirs) == 0 {
		return nil
	}
	out := make([]string, 0, len(dirs))
	for _, raw := range dirs {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		native := filepath.FromSlash(p)
		if !filepath.IsAbs(native) {
			native = filepath.Join(root, native)
		} else {
			native = filepath.Clean(native)
		}
		out = append(out, native)
	}
	return out
}

// prependPathEnv 返回把 dirs 前置到 PATH 后的环境变量切片（不修改原切片；Windows 大小写不敏感匹配 PATH）。
func prependPathEnv(base []string, dirs []string) []string {
	if len(dirs) == 0 {
		return append([]string(nil), base...)
	}
	sep := string(os.PathListSeparator)
	prefix := strings.Join(dirs, sep)
	out := make([]string, 0, len(base)+1)
	found := false
	for _, entry := range base {
		k, v, hasEq := strings.Cut(entry, "=")
		isPath := k == "PATH"
		if runtime.GOOS == "windows" {
			isPath = strings.EqualFold(k, "PATH")
		}
		if hasEq && isPath && !found {
			if v == "" {
				out = append(out, k+"="+prefix)
			} else {
				out = append(out, k+"="+prefix+sep+v)
			}
			found = true
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, "PATH="+prefix)
	}
	return out
}

// resolveExecutableInDirs 在前置 PATH 目录中优先查找裸命令名对应的可执行文件。
func resolveExecutableInDirs(name string, dirs []string) (string, bool) {
	if len(dirs) == 0 || name == "" || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if runtime.GOOS == "windows" {
		exts := windowsPathExts()
		hasExt := filepath.Ext(name) != ""
		for _, dir := range dirs {
			if hasExt {
				cand := filepath.Join(dir, name)
				if isRegularFile(cand) {
					return cand, true
				}
			}
			for _, ext := range exts {
				cand := filepath.Join(dir, name+ext)
				if isRegularFile(cand) {
					return cand, true
				}
			}
		}
		return "", false
	}
	for _, dir := range dirs {
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0 {
			return cand, true
		}
	}
	return "", false
}

func windowsPathExts() []string {
	raw := os.Getenv("PATHEXT")
	if strings.TrimSpace(raw) == "" {
		raw = ".COM;.EXE;.BAT;.CMD"
	}
	var exts []string
	for _, e := range strings.Split(raw, ";") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			if !strings.HasPrefix(e, ".") {
				e = "." + e
			}
			exts = append(exts, e)
		}
	}
	return exts
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

var windowsCmdBuiltins = map[string]bool{
	"assoc": true, "call": true, "cd": true, "chdir": true, "cls": true,
	"copy": true, "date": true, "del": true, "dir": true, "echo": true,
	"erase": true, "exit": true, "for": true, "ftype": true, "if": true,
	"md": true, "mkdir": true, "mklink": true, "move": true, "popd": true,
	"pushd": true, "rd": true, "rem": true, "ren": true, "rename": true,
	"rmdir": true, "set": true, "start": true, "time": true, "title": true,
	"type": true, "ver": true, "vol": true,
}

func isWindowsCmdBuiltin(name string) bool {
	return windowsCmdBuiltins[strings.ToLower(strings.TrimSpace(name))]
}

// buildCommand 构造步骤进程：macOS/Linux 经 `sh -c`；
// Windows 对不含 shell 元字符的常规命令直接按参数启动（未命中可执行文件且属 cmd 内建命令时回落 `cmd /C`），否则经 `cmd /C`。
func buildCommand(cmdline string) *exec.Cmd {
	return buildCommandWithDirs(cmdline, nil)
}

func buildCommandWithDirs(cmdline string, prependDirs []string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		if !strings.ContainsAny(cmdline, "\n&|<>()^%!") {
			if args := splitWindowsArgs(cmdline); len(args) > 0 {
				if found, ok := resolveExecutableInDirs(args[0], prependDirs); ok {
					return exec.Command(found, args[1:]...)
				}
				cmd := exec.Command(args[0], args[1:]...)
				if cmd.Err != nil && errors.Is(cmd.Err, exec.ErrNotFound) && isWindowsCmdBuiltin(args[0]) {
					return exec.Command("cmd", "/C", cmdline)
				}
				return cmd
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

// formatArgv 把参数数组拼成适合日志打印的单行命令（含空白或空串的参数加引号）。
func formatArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.IndexFunc(a, unicode.IsSpace) >= 0 {
			parts[i] = strconv.Quote(a)
		} else {
			parts[i] = a
		}
	}
	return strings.Join(parts, " ")
}

// formatDuration 以秒（不足 1 秒时以毫秒）展示耗时，如 3s、350ms。
func formatDuration(d time.Duration) string {
	if d >= time.Second {
		return d.Truncate(time.Second).String()
	}
	return d.Truncate(time.Millisecond).String()
}
