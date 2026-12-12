package hooks

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guohub8080/exdevai/internal/config"
	"github.com/guohub8080/exdevai/internal/gitutil/gitutiltest"
)

type harness struct {
	repo        *gitutiltest.Repo
	cfg         config.Config
	out, errBuf bytes.Buffer
}

// newHarness 建一个满足治理检查的沙箱仓库。
func newHarness(t *testing.T) *harness {
	t.Helper()
	repo := gitutiltest.NewRepo(t)
	repo.Write(t, ".gitignore", "dev_temp/\n")
	repo.Commit(t, "seed", ".gitignore")
	return &harness{repo: repo, cfg: config.Default()}
}

func (h *harness) opts() Options {
	h.out.Reset()
	h.errBuf.Reset()
	return Options{Root: h.repo.Root, Repo: true, Cfg: &h.cfg, Out: &h.out, ErrW: &h.errBuf, Cwd: h.repo.Root}
}

// withInput 返回绑定了 stdin 的选项副本。
func withInput(o Options, stdin string) Options {
	o.In = strings.NewReader(stdin)
	return o
}

// jsonQuote 生成 JSON 字符串字面量。
func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// guard 以给定 JSON 运行 agent-guard，返回是否拦截与 stderr 文本。
func (h *harness) guard(t *testing.T, o Options, stdin string) (bool, string) {
	t.Helper()
	o.In = strings.NewReader(stdin)
	blocked, err := AgentGuard(o)
	if err != nil {
		t.Fatalf("AgentGuard 意外报错: %v\nstderr:\n%s", err, h.errBuf.String())
	}
	return blocked, h.errBuf.String()
}

func TestPreCommit(t *testing.T) {
	t.Run("治理检查不通过直接拦截", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Remove(t, ".gitignore") // dev_temp 守卫失败
		h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
		blocked, err := PreCommit(h.opts())
		if err != nil || !blocked {
			t.Fatalf("check 失败时应拦截: (%v, %v)", blocked, err)
		}
		if !strings.Contains(h.out.String(), "[FAIL] 根 .gitignore 不存在") || !strings.Contains(h.out.String(), "exdevai check 未通过") {
			t.Errorf("应先输出治理检查失败明细:\n%s", h.out.String())
		}
	})

	t.Run("无活跃工单时放行", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Write(t, "AGENTS.md", "x\n")
		h.repo.Add(t, "AGENTS.md")
		blocked, err := PreCommit(h.opts())
		if err != nil || blocked {
			t.Fatalf("无 IN_PROGRESS 工单应放行: (%v, %v)", blocked, err)
		}
		if !strings.Contains(h.out.String(), "跳过暂存区写锁校验") || !strings.Contains(h.out.String(), "exdevai check 通过 (5/5)") {
			t.Errorf("输出不符:\n%s", h.out.String())
		}
	})

	t.Run("内置局部硬约束不通过时拦截", func(t *testing.T) {
		h := newHarness(t)
		h.cfg.Guards.Rules = []string{"no-tmp-hardcode"}
		h.repo.Write(t, "tool.sh", "cp a /tmp/b\n")
		h.repo.Add(t, "tool.sh") // 已暂存即已跟踪：违规文件在提交前就被规则拦下
		blocked, err := PreCommit(h.opts())
		if err != nil || !blocked {
			t.Fatalf("规则不通过应拦截: (%v, %v)\n%s", blocked, err, h.out.String())
		}
		for _, want := range []string{"[FAIL] no-tmp-hardcode: tool.sh:1:", "exdevai check 未通过 (5/6 项通过)"} {
			if !strings.Contains(h.out.String(), want) {
				t.Errorf("输出缺少 %q:\n%s", want, h.out.String())
			}
		}
	})

	t.Run("rules_exclude 在 pre-commit 同样生效", func(t *testing.T) {
		h := newHarness(t)
		h.cfg.Guards.Rules = []string{"no-tmp-hardcode", "ts-no-nullish"}
		h.cfg.Guards.RulesExclude = []string{"dist/**", "spec/probes/**"}
		h.repo.Write(t, "dist/bundle.js", "const x = a ?? '/tmp/b';\n")
		h.repo.Write(t, "spec/probes/p.sh", "cp a /tmp/b\n")
		h.repo.Add(t, "dist/bundle.js", "spec/probes/p.sh")
		if blocked, err := PreCommit(h.opts()); err != nil || blocked {
			t.Fatalf("匹配 rules_exclude 的暂存文件应放行: (%v, %v)\n%s", blocked, err, h.out.String())
		}
		h.repo.Write(t, "src/app.ts", "export const x = a ?? 1;\n")
		h.repo.Add(t, "src/app.ts")
		if blocked, err := PreCommit(h.opts()); err != nil || !blocked || !strings.Contains(h.out.String(), "[FAIL] ts-no-nullish: src/app.ts:1:") {
			t.Fatalf("未排除的源码违规仍应拦截: (%v, %v)\n%s", blocked, err, h.out.String())
		}
	})

	t.Run("暂存区在写锁内通过", func(t *testing.T) {
		h := newHarness(t)
		ticket := h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**", "internal/**")
		h.repo.Write(t, "cmd/a.go", "a\n")
		h.repo.Write(t, "internal/x/b.go", "b\n")
		h.repo.Add(t, "cmd/a.go", "internal/x/b.go", ticket) // 工单自身可暂存
		h.repo.Write(t, "AGENTS.md", "未暂存的越界文件不参与 pre-commit 校验\n")
		h.repo.Write(t, "spec/README.md", "未暂存\n")
		blocked, err := PreCommit(h.opts())
		if err != nil || blocked {
			t.Fatalf("写锁内的暂存应通过: (%v, %v)\n%s\n%s", blocked, err, h.out.String(), h.errBuf.String())
		}
		if !strings.Contains(h.out.String(), "[OK] 暂存区写锁自检通过: 3 个已暂存路径（工单 w-001）") {
			t.Errorf("输出不符:\n%s", h.out.String())
		}
	})

	t.Run("暂存区越界被拦截", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
		h.repo.Write(t, "cmd/ok.go", "ok\n")
		h.repo.Write(t, "AGENTS.md", "x\n")
		h.repo.Write(t, "spec/README.md", "x\n")
		h.repo.Add(t, "cmd/ok.go", "AGENTS.md", "spec/README.md")
		blocked, err := PreCommit(h.opts())
		if err != nil || !blocked {
			t.Fatalf("越界应拦截: (%v, %v)", blocked, err)
		}
		stderr := h.errBuf.String()
		for _, want := range []string{"[BLOCKED] 暂存区含越界路径（不在工单 w-001 的 writable_paths 内）:", "- AGENTS.md", "- spec/README.md"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr 缺少 %q:\n%s", want, stderr)
			}
		}
		if strings.Contains(stderr, "- cmd/ok.go") {
			t.Errorf("写锁内路径不应被拦截:\n%s", stderr)
		}
	})

	t.Run("暂存的重命名两侧都校验", func(t *testing.T) {
		h := newHarness(t)
		h.repo.Write(t, "cmd/a.go", "a\n")
		h.repo.Write(t, "elsewhere/.keep", "")
		h.repo.Commit(t, "add", "cmd/a.go", "elsewhere/.keep")
		h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
		h.repo.Git(t, "mv", "cmd/a.go", "elsewhere/a.go")
		blocked, err := PreCommit(h.opts())
		if err != nil || !blocked || !strings.Contains(h.errBuf.String(), "- elsewhere/a.go") {
			t.Fatalf("重命名到写锁外应拦截: (%v, %v)\n%s", blocked, err, h.errBuf.String())
		}
	})

	t.Run("多张工单需显式指定", func(t *testing.T) {
		h := newHarness(t)
		relA := h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
		h.repo.Commit(t, "add ticket", relA)
		h.repo.Ticket(t, "w-002", "IN_PROGRESS", "docs/**")
		h.repo.Write(t, "AGENTS.md", "x\n")
		h.repo.Add(t, "AGENTS.md")
		if _, err := PreCommit(h.opts()); err == nil || !strings.Contains(err.Error(), "EXDEVAI_TICKET") {
			t.Fatalf("未指定时应报用法错误: %v", err)
		}
		o := h.opts()
		o.EnvTicket = relA
		if blocked, err := PreCommit(o); err != nil || !blocked {
			t.Fatalf("指定工单后越界应拦截: (%v, %v)", blocked, err)
		}
	})
}

func TestPrePush(t *testing.T) {
	h := newHarness(t)
	blocked, err := PrePush(h.opts())
	if err != nil || !blocked {
		t.Fatalf("默认应拦截 git push: (%v, %v)", blocked, err)
	}
	if got := h.errBuf.String(); got != pushBlockedMsg+"\n" || !strings.Contains(got, "[BLOCKED] 禁止 AI 执行 git push（人类推送请设置 EXDEVAI_ALLOW_PUSH=1 或加 --no-verify）") {
		t.Errorf("拦截消息不符 spec: %q", got)
	}

	o := h.opts()
	o.AllowPush = "1"
	if blocked, err := PrePush(o); err != nil || blocked {
		t.Fatalf("EXDEVAI_ALLOW_PUSH=1 应放行: (%v, %v)", blocked, err)
	}
	for _, v := range []string{"true", "0", "", " 1"} {
		o := h.opts()
		o.AllowPush = v
		if blocked, _ := PrePush(o); !blocked {
			t.Errorf("EXDEVAI_ALLOW_PUSH=%q 不应放行", v)
		}
	}

	h.cfg.Guards.BlockAIPush = false
	if blocked, err := PrePush(h.opts()); err != nil || blocked {
		t.Fatalf("guards.block_ai_push=false 应放行: (%v, %v)", blocked, err)
	}
}

func TestAgentGuardBadStdin(t *testing.T) {
	h := newHarness(t)
	for name, in := range map[string]string{
		"空输入":       "",
		"仅空白":       "  \n\t\n",
		"非 JSON":    "hello",
		"半截 JSON":   `{"tool_name": "Write",`,
		"JSON 标量":   `"just a string"`,
		"JSON null": `null`,
	} {
		o := h.opts()
		o.In = strings.NewReader(in)
		blocked, err := AgentGuard(o)
		if err == nil {
			t.Errorf("%s: 应报错（exit 2），实际 (%v, %v)", name, blocked, err)
		}
	}
}

func TestAgentGuardWriteLock(t *testing.T) {
	h := newHarness(t)
	h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**", "internal/**", "README.md")
	root := filepath.ToSlash(h.repo.Root)

	cases := []struct {
		name    string
		stdin   string
		blocked bool
	}{
		{"Claude Code Write 越界", `{"tool_name":"Write","tool_input":{"file_path":"AGENTS.md","content":"x"}}`, true},
		{"Edit 越界", `{"tool_name":"Edit","tool_input":{"file_path":"spec/README.md","old_string":"a","new_string":"b"}}`, true},
		{"path 键越界", `{"tool_name":"some_tool","tool_input":{"path":"go.mod"}}`, true},
		{"Path 键越界", `{"tool_name":"delete_file","tool_input":{"Path":"cmdx/a.go"}}`, true},
		{"target_file 写锁内放行", `{"tool_name":"replace_file_content","tool_input":{"target_file":"cmd/a.go","target_content":"x"}}`, false},
		{"TargetFile 键越界", `{"tool_name":"write_to_file","tool_input":{"TargetFile":"exdevai.toml"}}`, true},
		{"写锁内放行", `{"tool_name":"Write","tool_input":{"file_path":"cmd/exdevai/main.go"}}`, false},
		{"README.md 放行", `{"tool_name":"Write","tool_input":{"file_path":"README.md"}}`, false},
		{"工单自身放行", `{"tool_name":"Edit","tool_input":{"file_path":"handoffs/active/w-001.md"}}`, false},
		{"绝对路径在写锁内", `{"tool_name":"Write","tool_input":{"file_path":"` + root + `/internal/config/config.go"}}`, false},
		{"绝对路径越界", `{"tool_name":"Write","tool_input":{"file_path":"` + root + `/AGENTS.md"}}`, true},
		{"仓库外路径不约束", `{"tool_name":"Write","tool_input":{"file_path":"../outside/notes.md"}}`, false},
		{"仓库外绝对路径不约束", `{"tool_name":"Write","tool_input":{"file_path":"/etc/hosts"}}`, false},
		{"Windows 风格分隔符在写锁内", `{"tool_name":"Write","tool_input":{"file_path":"cmd\\exdevai\\main.go"}}`, false},
		{"Windows 风格分隔符越界", `{"tool_name":"Write","tool_input":{"file_path":"` + root + `\\spec\\README.md"}}`, true},
		{".. 逃逸仓库不约束", `{"tool_name":"Write","tool_input":{"file_path":"cmd/../../outside.md"}}`, false},
		{"Read 工具不校验写锁", `{"tool_name":"Read","tool_input":{"file_path":"AGENTS.md"}}`, false},
		{"Grep 工具不校验写锁", `{"tool_name":"Grep","tool_input":{"pattern":"x","path":"spec"}}`, false},
		{"只读工具别名", `{"tool":"read_file","input":{"path":"AGENTS.md"}}`, false},
		{"tool/input 别名", `{"tool":"write_to_file","input":{"target_file":"AGENTS.md"}}`, true},
		{"tool/arguments 别名", `{"tool":"Write","arguments":{"file_path":"AGENTS.md"}}`, true},
		{"tool 为对象", `{"tool":{"name":"Write","input":{"file_path":"AGENTS.md"}}}`, true},
		{"tool_input 为 JSON 字符串", `{"tool_name":"Write","tool_input":"{\"file_path\":\"AGENTS.md\"}"}`, true},
		{"tool_input 为数组", `{"tool_name":"Write","tool_input":[{"file_path":"cmd/a.go"},{"file_path":"AGENTS.md"}]}`, true},
		{"路径为数组", `{"tool_name":"multi_write","tool_input":{"path":["cmd/a.go","go.mod"]}}`, true},
		{"路径为空值", `{"tool_name":"Write","tool_input":{"file_path":""}}`, false},
		{"路径非字符串", `{"tool_name":"x","tool_input":{"path":123}}`, false},
		{"apply_patch 补丁越界", `{"tool_name":"apply_patch","tool_input":{"input":"*** Begin Patch\n*** Update File: cmd/a.go\n@@\n-a\n+b\n*** Add File: AGENTS.md\n+# x\n*** End Patch"}}`, true},
		{"apply_patch 补丁在写锁内", `{"tool_name":"apply_patch","tool_input":{"input":"*** Begin Patch\n*** Update File: cmd/a.go\n@@\n-a\n+b\n*** End Patch"}}`, false},
		{"事件数组任一越界", `[{"tool_name":"Write","tool_input":{"file_path":"cmd/a.go"}},{"tool_name":"Write","tool_input":{"file_path":"go.mod"}}]`, true},
		{"非拦截工具", `{"hook_event_name":"PreToolUse","tool_name":"WebFetch","tool_input":{"url":"https://example.com"}}`, false},
		{"Bash 无路径", `{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := h.opts()
			blocked, stderr := h.guard(t, o, c.stdin)
			if blocked != c.blocked {
				t.Fatalf("blocked = %v, 期望 %v\nstderr:\n%s", blocked, c.blocked, stderr)
			}
			if c.blocked {
				if !strings.Contains(stderr, "[BLOCKED] 路径越过工单写锁: ") || !strings.Contains(stderr, "工单 w-001 仅允许写入: cmd/**, internal/**, README.md") {
					t.Errorf("拦截消息不符:\n%s", stderr)
				}
				if strings.HasPrefix(c.name, "Claude") && !strings.Contains(stderr, "[BLOCKED] 路径越过工单写锁: AGENTS.md") {
					t.Errorf("应给出相对仓库根的越界路径:\n%s", stderr)
				}
			} else if stderr != "" {
				t.Errorf("放行时不应有 stderr 输出: %q", stderr)
			}
		})
	}
}

func TestAgentGuardWriteLockResolution(t *testing.T) {
	h := newHarness(t)
	root := filepath.ToSlash(h.repo.Root)
	ticket := h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
	writeAgents := `{"tool_name":"Write","tool_input":{"file_path":"AGENTS.md"}}`

	t.Run("相对路径基于 cwd", func(t *testing.T) {
		o := h.opts()
		o.Cwd = filepath.Join(h.repo.Root, "cmd", "exdevai")
		o.In = strings.NewReader(`{"tool_name":"Write","tool_input":{"file_path":"../a.go"}}`)
		if blocked, err := AgentGuard(o); err != nil || blocked {
			t.Fatalf("相对 cwd 的写锁内路径应放行: (%v, %v)", blocked, err)
		}
		o.In = strings.NewReader(`{"tool_name":"Write","tool_input":{"file_path":"../../AGENTS.md"}}`)
		if blocked, err := AgentGuard(o); err != nil || !blocked {
			t.Fatalf("相对 cwd 的越界路径应拦截: (%v, %v)", blocked, err)
		}
	})

	t.Run("事件自带的 cwd 作为解析基准", func(t *testing.T) {
		h.repo.Remove(t, ticket)
		ticket = h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
		o := h.opts()
		o.Cwd = "" // 未显式指定：以事件 JSON 的 cwd 为准
		inCmd := `{"cwd":` + jsonQuote(root+"/cmd/exdevai") + `,"tool_name":"Write","tool_input":{"file_path":"../a.go"}}`
		if blocked, err := AgentGuard(withInput(o, inCmd)); err != nil || blocked {
			t.Fatalf("相对事件 cwd 的写锁内路径应放行: (%v, %v)", blocked, err)
		}
		h.errBuf.Reset()
		inCmd = `{"cwd":` + jsonQuote(root+"/cmd/exdevai") + `,"tool_name":"Write","tool_input":{"file_path":"../../AGENTS.md"}}`
		if blocked, err := AgentGuard(withInput(o, inCmd)); err != nil || !blocked || !strings.Contains(h.errBuf.String(), "路径越过工单写锁: AGENTS.md") {
			t.Fatalf("相对事件 cwd 的越界路径应拦截: (%v, %v)\n%s", blocked, err, h.errBuf.String())
		}
	})

	t.Run("没有活跃工单则不设写锁", func(t *testing.T) {
		h.repo.Remove(t, ticket)
		if blocked, _ := h.guard(t, h.opts(), writeAgents); blocked {
			t.Error("没有 IN_PROGRESS 工单时不应拦截写文件")
		}
		// READY_FOR_REVIEW 的工单不再持有写锁
		h.repo.Ticket(t, "done-001", "READY_FOR_REVIEW", "cmd/**")
		if blocked, _ := h.guard(t, h.opts(), writeAgents); blocked {
			t.Error("READY_FOR_REVIEW 工单不应触发写锁")
		}
	})

	t.Run("环境变量指定工单", func(t *testing.T) {
		h.repo.Remove(t, "handoffs/active/done-001.md")
		h.repo.Ticket(t, "w-open", "OPEN", "docs/**")
		o := h.opts()
		o.EnvTicket = "w-open"
		if blocked, _ := h.guard(t, o, writeAgents); !blocked {
			t.Error("EXDEVAI_TICKET 指定的工单应生效")
		}
		if blocked, _ := h.guard(t, o, `{"tool_name":"Write","tool_input":{"file_path":"docs/a.md"}}`); blocked {
			t.Error("写锁内路径应放行")
		}
	})

	t.Run("多张 IN_PROGRESS 且未指定时报错", func(t *testing.T) {
		h.repo.Remove(t, "handoffs/active/w-open.md")
		h.repo.Ticket(t, "w-002", "IN_PROGRESS", "docs/**")
		h.repo.Ticket(t, "w-003", "IN_PROGRESS", "internal/**")
		o := h.opts()
		o.In = strings.NewReader(writeAgents)
		if _, err := AgentGuard(o); err == nil || !strings.Contains(err.Error(), "EXDEVAI_TICKET") {
			t.Fatalf("应报用法错误（exit 2）: %v", err)
		}
	})

	t.Run("非 Git 目录不做写锁检查", func(t *testing.T) {
		o := h.opts()
		o.Repo = false
		o.Root = t.TempDir()
		if blocked, _ := h.guard(t, o, writeAgents); blocked {
			t.Error("不在 Git 仓库内时不应因写锁拦截")
		}
	})
}

func TestAgentGuardCommands(t *testing.T) {
	h := newHarness(t)
	push := `{"tool_name":"Bash","tool_input":{"command":"git push origin main"}}`
	if blocked, stderr := h.guard(t, h.opts(), push); !blocked || !strings.Contains(stderr, pushBlockedMsg) || !strings.Contains(stderr, "命令: git push origin main") {
		t.Fatalf("git push 应被拦截:\n%s", stderr)
	}
	// 人类放行
	o := h.opts()
	o.AllowPush = "1"
	if blocked, _ := h.guard(t, o, push); blocked {
		t.Error("EXDEVAI_ALLOW_PUSH=1 应放行 git push")
	}
	// 关闭守卫
	h.cfg.Guards.BlockAIPush = false
	if blocked, _ := h.guard(t, h.opts(), push); blocked {
		t.Error("guards.block_ai_push=false 应放行")
	}
	h.cfg.Guards.BlockAIPush = true

	tmp := `{"tool_name":"Bash","tool_input":{"command":"go test ./... 2>/tmp/test.log"}}`
	if blocked, stderr := h.guard(t, h.opts(), tmp); !blocked || !strings.Contains(stderr, tmpBlockedMsg) {
		t.Fatalf("向 /tmp 写入应被拦截:\n%s", stderr)
	}
	h.cfg.Guards.BlockTmpPaths = false
	if blocked, _ := h.guard(t, h.opts(), tmp); blocked {
		t.Error("guards.block_tmp_paths=false 应放行")
	}
	h.cfg.Guards.BlockTmpPaths = true

	cases := []struct {
		name    string
		stdin   string
		blocked bool
	}{
		{"普通命令放行", `{"tool_name":"Bash","tool_input":{"command":"go vet ./... && go test ./..."}}`, false},
		{"读取 /tmp 放行", `{"tool_name":"Bash","tool_input":{"command":"cat /tmp/x.log"}}`, false},
		{"引号内的 git push 放行", `{"tool_name":"Bash","tool_input":{"command":"git commit -m \"block git push\""}}`, false},
		{"CommandLine 键", `{"tool_name":"run_command_command","tool_input":{"CommandLine":"git push"}}`, true},
		{"cmd 键", `{"tool_name":"x","tool_input":{"cmd":"rm -rf /tmp/x"}}`, true},
		{"command 为数组", `{"tool_name":"shell","tool_input":{"command":["git","push"]}}`, true},
		{"input 直接是命令", `{"tool":"shell","input":"git worktree add /tmp/wt"}`, true},
		{"sh -c 包裹", `{"tool_name":"Bash","tool_input":{"command":"sh -c \"git push\""}}`, true},
		{"空的 tool_input", `{"tool_name":"Bash","tool_input":{}}`, false},
		{"tool_input 为空字符串", `{"tool_name":"Bash","tool_input":""}`, false},
		{"缺少 tool_input", `{"tool_name":"Bash"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := h.opts()
			blocked, stderr := h.guard(t, o, c.stdin)
			if blocked != c.blocked {
				t.Fatalf("blocked = %v, 期望 %v\nstderr:\n%s", blocked, c.blocked, stderr)
			}
			if c.blocked && !strings.Contains(stderr, "[BLOCKED]") {
				t.Errorf("拦截应输出 [BLOCKED]:\n%s", stderr)
			}
		})
	}

	// 命令与路径同时越界：两类拦截信息都输出
	o = h.opts()
	o.In = strings.NewReader(`{"tool_name":"x","tool_input":{"command":"git push","path":"AGENTS.md"}}`)
	h.repo.Ticket(t, "w-001", "IN_PROGRESS", "cmd/**")
	blocked, err := AgentGuard(o)
	stderr := h.errBuf.String()
	if err != nil || !blocked || !strings.Contains(stderr, pushBlockedMsg) || !strings.Contains(stderr, "路径越过工单写锁: AGENTS.md") {
		t.Fatalf("应同时拦截命令与路径: (%v, %v)\n%s", blocked, err, stderr)
	}
}
