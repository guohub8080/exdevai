package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil"
	"github.com/guohub8080/exdevai/internal/glob"
)

const (
	// VerifyCacheDirEnv 覆盖跨 worktree 步骤指纹缓存目录（缺省为 <git-common-dir>/exdevai）。
	VerifyCacheDirEnv = "EXDEVAI_VERIFY_CACHE_DIR"

	verifyCacheSchemaVersion = "exdevai-verify-cache-v1"
	verifyCacheFileName      = "verify-cache.json"
	verifyCacheLockName      = "verify-cache.lock"
	verifyCacheMaxEntries    = 512
	verifyCacheLockWait      = 2 * time.Second
)

type verifyCacheEntry struct {
	UpdatedAt int64  `json:"updated_at"`
	Target    string `json:"target,omitempty"`
	Cmd       string `json:"cmd,omitempty"`
}

type verifyCacheFile struct {
	Version int                         `json:"version"`
	Entries map[string]verifyCacheEntry `json:"entries"`
}

type verifyCache struct {
	dir      string
	filePath string
	lockPath string
}

// openVerifyCache 定位跨 worktree 共享缓存目录；不可用时返回 nil 静默降级为未命中。
func openVerifyCache(root string) *verifyCache {
	var dir string
	if env := strings.TrimSpace(os.Getenv(VerifyCacheDirEnv)); env != "" {
		dir = filepath.Clean(env)
	} else {
		commonDir, err := gitutil.GitCommonDir(root)
		if err != nil || strings.TrimSpace(commonDir) == "" {
			return nil
		}
		dir = filepath.Join(commonDir, "exdevai")
	}
	return &verifyCache{
		dir:      dir,
		filePath: filepath.Join(dir, verifyCacheFileName),
		lockPath: filepath.Join(dir, verifyCacheLockName),
	}
}

func (c *verifyCache) withLock(fn func() error) error {
	if c == nil {
		return nil
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(c.lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	ok, err := tryFileLock(f)
	if err != nil {
		return err
	}
	if !ok {
		deadline := time.Now().Add(verifyCacheLockWait)
		backoff := 5 * time.Millisecond
		for !ok {
			if time.Now().After(deadline) {
				return errors.New("verify cache lock busy")
			}
			time.Sleep(backoff)
			ok, err = tryFileLock(f)
			if err != nil {
				return err
			}
			if backoff < 50*time.Millisecond {
				backoff *= 2
				if backoff > 50*time.Millisecond {
					backoff = 50 * time.Millisecond
				}
			}
		}
	}
	defer func() { _ = unlockFile(f) }()
	return fn()
}

func (c *verifyCache) loadUnlocked() *verifyCacheFile {
	data, err := os.ReadFile(c.filePath)
	if err != nil || len(data) == 0 {
		return &verifyCacheFile{Version: 1, Entries: map[string]verifyCacheEntry{}}
	}
	var cf verifyCacheFile
	if err := json.Unmarshal(data, &cf); err != nil || cf.Version != 1 || cf.Entries == nil {
		return &verifyCacheFile{Version: 1, Entries: map[string]verifyCacheEntry{}}
	}
	return &cf
}

// hasAny 在共享缓存中查询是否存在任一给定键；任何读取或 JSON 损坏一律静默降级返回 false。
func (c *verifyCache) hasAny(keys ...string) bool {
	if c == nil || len(keys) == 0 {
		return false
	}
	if _, err := os.Stat(c.filePath); err != nil {
		return false
	}
	hit := false
	_ = c.withLock(func() error {
		cf := c.loadUnlocked()
		for _, k := range keys {
			if k != "" {
				if _, ok := cf.Entries[k]; ok {
					hit = true
					return nil
				}
			}
		}
		return nil
	})
	return hit
}

// put 将通过门禁的指纹键原子写入共享缓存，并按 UpdatedAt 保留最近 verifyCacheMaxEntries 条。
// 任何写盘或锁异常均静默忽略，绝不阻断门禁主流程。
func (c *verifyCache) put(target, cmd string, keys ...string) {
	if c == nil || len(keys) == 0 {
		return
	}
	_ = c.withLock(func() error {
		cf := c.loadUnlocked()
		now := time.Now().UnixNano()
		wrote := false
		for _, k := range keys {
			if k == "" {
				continue
			}
			cf.Entries[k] = verifyCacheEntry{
				UpdatedAt: now,
				Target:    target,
				Cmd:       cmd,
			}
			wrote = true
		}
		if !wrote {
			return nil
		}
		pruneVerifyCache(cf, verifyCacheMaxEntries)
		data, err := json.MarshalIndent(cf, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
		return atomicWriteCacheFile(c.dir, c.filePath, data)
	})
}

func pruneVerifyCache(cf *verifyCacheFile, limit int) {
	if len(cf.Entries) <= limit {
		return
	}
	type item struct {
		key       string
		updatedAt int64
	}
	items := make([]item, 0, len(cf.Entries))
	for k, v := range cf.Entries {
		items = append(items, item{key: k, updatedAt: v.UpdatedAt})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].updatedAt != items[j].updatedAt {
			return items[i].updatedAt > items[j].updatedAt
		}
		return items[i].key < items[j].key
	})
	for _, drop := range items[limit:] {
		delete(cf.Entries, drop.key)
	}
}

func atomicWriteCacheFile(dir, dst string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "verify-cache-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		if runtime.GOOS == "windows" {
			_ = os.Remove(dst)
			if err2 := os.Rename(tmpPath, dst); err2 == nil {
				cleanup = false
				return nil
			}
		}
		return err
	}
	cleanup = false
	return nil
}

func normalizeStepDir(dir string) string {
	s := strings.TrimSpace(glob.ToPOSIX(dir))
	if s == "" || s == "." || s == "./" {
		return ""
	}
	for strings.HasPrefix(s, "./") {
		s = s[2:]
	}
	return strings.TrimRight(s, "/")
}

// computeInputsDigest 计算单步的确定性 SHA-256 输入指纹：
// 覆盖 schema 版本、平台 GOOS/GOARCH、归一化 step.Dir、target Env/PrependPath、归一化 inputs 模式串
// 以及全部命中候选文件的状态与内容哈希（缺失/符号链接/普通文件流式 SHA-256）。
func computeInputsDigest(root, goos string, stepDir string, inputs []string, target config.VerifyTarget, candidates []string) (string, error) {
	compiled, err := glob.CompileAll(inputs)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	writeField := func(tag, val string) {
		_, _ = io.WriteString(h, tag)
		_, _ = io.WriteString(h, "=")
		_, _ = io.WriteString(h, val)
		_, _ = h.Write([]byte{0})
	}
	writeField("schema", verifyCacheSchemaVersion)
	writeField("goos", goos)
	writeField("goarch", runtime.GOARCH)
	writeField("dir", normalizeStepDir(stepDir))

	if len(target.Env) > 0 {
		envKeys := make([]string, 0, len(target.Env))
		for k := range target.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		writeField("env_count", strconv.Itoa(len(envKeys)))
		for _, k := range envKeys {
			writeField("env_k", k)
			writeField("env_v", target.Env[k])
		}
	} else {
		writeField("env_count", "0")
	}

	writeField("prepend_count", strconv.Itoa(len(target.PrependPath)))
	for _, p := range target.PrependPath {
		writeField("prepend", p)
	}

	writeField("inputs_count", strconv.Itoa(len(compiled)))
	for _, pat := range compiled {
		writeField("input", pat.String())
	}

	for _, rel := range candidates {
		if !glob.MatchAny(compiled, rel) {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(abs)
		if errors.Is(err, fs.ErrNotExist) {
			writeField("file", "M:"+rel)
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(abs)
			if err != nil {
				return "", err
			}
			writeField("file", "L:"+rel+"->"+linkTarget)
			continue
		}
		if info.IsDir() {
			writeField("file", "D:"+rel)
			continue
		}
		fileSHA, err := hashFileSHA256(abs)
		if err != nil {
			return "", err
		}
		writeField("file", "F:"+rel+":"+fileSHA)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func buildFullCacheKey(cmd, inputsDigest string) string {
	sum := sha256.Sum256([]byte("full\x00" + cmd + "\x00" + inputsDigest))
	return hex.EncodeToString(sum[:])
}

func buildIncCacheKey(effectiveCmd, baseCommit, inputsDigest string) string {
	sum := sha256.Sum256([]byte("inc\x00" + effectiveCmd + "\x00" + baseCommit + "\x00" + inputsDigest))
	return hex.EncodeToString(sum[:])
}
