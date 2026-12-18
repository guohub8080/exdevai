package governance

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/guohub8080/exdevai/internal/frontmatter"
	"github.com/guohub8080/exdevai/internal/gitutil"
)

// matrixHeader 是验收矩阵的表头列名（单元格以其为前缀即匹配，允许 "运行环境（由 verify 打印）" 这类带注释的表头）。
var matrixHeader = []string{"平台", "运行环境", "验收 commit", "门禁结果", "结论"}

var (
	orderHeading        = regexp.MustCompile(`^##\s+1\.\s+ORDER`)
	receiptHeading      = regexp.MustCompile(`^##\s+2\.\s+RECEIPT`)
	sectionHeading      = regexp.MustCompile(`^#{1,2}\s`)
	separatorCell       = regexp.MustCompile(`^:?-{3,}:?$`)
	uncheckedCheckboxRe = regexp.MustCompile(`^\s*[-*+]\s+\[\s\](?:\s+(.*))?$`)
	deliveryCommitRe    = regexp.MustCompile(`^\s*[-*]\s*(?:\*\*)?交付提交(?:\*\*)?\s*[：:]\s*(.*)$`)
	rcPlaceholderRe     = regexp.MustCompile(`(?i)\brc\s*=\s*\?`)
)

// ReadyIssue 描述 READY_FOR_REVIEW 工单的一项交付缺陷，供 exdevai check 与 handoff doctor 共用。
type ReadyIssue struct {
	Code    string // UNCHECKED_ORDER | RECEIPT_INCOMPLETE | INVALID_COMMIT
	Message string
}

// checkMatrix 校验所有 READY_FOR_REVIEW 活跃工单的交付完备性与验收矩阵一致性（含 any 平台与 ORDER 未勾选任务项）。
func checkMatrix(o Options, docs []*ticketDoc) bool {
	ok, checked := true, 0
	for _, d := range docs {
		if d.isTemplate || d.T.Status != frontmatter.StatusReadyForReview {
			continue
		}
		checked++
		commit, issues := ValidateReadyForReview(o.Root, d.T)
		if len(issues) > 0 {
			ok = false
			for _, iss := range issues {
				fmt.Fprintf(o.Out, "[FAIL] 工单 %s: %s\n", d.Rel, iss.Message)
			}
			if len(d.T.RequiredPlatforms()) > 0 {
				fmt.Fprintf(o.Out, "[FAIL] 工单 %s: 跨平台验收未完成，全部平台通过前请保持 status: PARTIAL_VERIFIED\n", d.Rel)
			} else {
				fmt.Fprintf(o.Out, "[FAIL] 工单 %s: 交付验收未完成，补齐验证与 RECEIPT 前请保持 status: IN_PROGRESS（或 PARTIAL_VERIFIED）\n", d.Rel)
			}
			continue
		}
		platLabel := "any"
		if req := d.T.RequiredPlatforms(); len(req) > 0 {
			platLabel = strings.Join(req, ", ")
		}
		fmt.Fprintf(o.Out, "[INFO] 工单 %s: 必验平台 [%s] 均为 PASS，验收 commit %s 一致\n", d.Rel, platLabel, commit)
	}
	if checked == 0 {
		fmt.Fprintln(o.Out, "[INFO] 无待校验的跨平台验收矩阵（仅校验 READY_FOR_REVIEW 工单）")
	}
	return ok
}

// ValidateReadyForReview 对 READY_FOR_REVIEW 工单执行防假交卷校验：
//   - ORDER 段不得含未勾选的 `- [ ]` 任务项（忽略围栏代码块）；
//   - RECEIPT 段不得残留模板占位符（`rc=?`、`<sha>`、`<os>/<arch>`、`PENDING`）；
//   - 若声明了「交付提交」，其 SHA 须合法且真实存在于 Git 仓库；
//   - 验收矩阵须完整 PASS（包含 platforms_required 为 any 的工单），且验收 commit 一致并真实存在于 Git 仓库。
func ValidateReadyForReview(root string, t *frontmatter.Ticket) (commit string, issues []ReadyIssue) {
	if t == nil || t.Meta == nil {
		return "", nil
	}
	body := t.Meta.Body()
	isRepo := false
	if root != "" {
		if ok, err := gitutil.IsRepo(root); err == nil && ok {
			isRepo = true
		}
	}

	// 1. 检查 ORDER 中是否存在未勾选的 Markdown 任务清单 `- [ ]`
	if orderSec, ok := sectionText(body, orderHeading); ok {
		if n, first := countUncheckedTasks(orderSec); n > 0 {
			if first != "" {
				issues = append(issues, ReadyIssue{
					Code:    "UNCHECKED_ORDER",
					Message: fmt.Sprintf("ORDER 含 %d 项未勾选验收项（首个: %q）", n, first),
				})
			} else {
				issues = append(issues, ReadyIssue{
					Code:    "UNCHECKED_ORDER",
					Message: fmt.Sprintf("ORDER 含 %d 项未勾选验收项", n),
				})
			}
		}
	}

	// 2. 提取 RECEIPT 段并检查模板占位符与交付提交行
	section, ok := receiptText(body)
	if !ok {
		issues = append(issues, ReadyIssue{
			Code:    "RECEIPT_INCOMPLETE",
			Message: `正文缺少 "## 2. RECEIPT" 段，无法解析验收矩阵`,
		})
		return "", issues
	}
	issues = append(issues, checkReceiptMeta(root, isRepo, section)...)

	// 3. 解析并校验验收矩阵（明确平台列表与 any 平台均受检）
	rows, err := parseMatrix(section)
	if err != nil {
		issues = append(issues, ReadyIssue{Code: "RECEIPT_INCOMPLETE", Message: err.Error()})
		return "", issues
	}

	commits := map[string]bool{}
	validateRow := func(platLabel string, r []string) {
		if verdict := strings.TrimSpace(r[4]); !strings.EqualFold(verdict, "PASS") {
			issues = append(issues, ReadyIssue{
				Code:    "RECEIPT_INCOMPLETE",
				Message: fmt.Sprintf("平台 %s 的结论为 %q（要求 PASS）", platLabel, verdict),
			})
			return
		}
		if env := strings.Trim(strings.TrimSpace(r[1]), "`"); isAnglePlaceholder(env) {
			issues = append(issues, ReadyIssue{
				Code:    "RECEIPT_INCOMPLETE",
				Message: fmt.Sprintf("平台 %s 的运行环境仍为模板占位符 %q", platLabel, strings.TrimSpace(r[1])),
			})
		}
		if gate := strings.Trim(strings.TrimSpace(r[3]), "`"); gate == "" || isPlaceholderToken(gate) || rcPlaceholderRe.MatchString(gate) {
			issues = append(issues, ReadyIssue{
				Code:    "RECEIPT_INCOMPLETE",
				Message: fmt.Sprintf("平台 %s 的门禁结果为空或仍为占位符 %q", platLabel, strings.TrimSpace(r[3])),
			})
		}
		c := strings.Trim(strings.TrimSpace(r[2]), "`")
		if c == "" || isAnglePlaceholder(c) {
			issues = append(issues, ReadyIssue{
				Code:    "RECEIPT_INCOMPLETE",
				Message: fmt.Sprintf("平台 %s 的验收 commit 为空", platLabel),
			})
			return
		}
		if !gitutil.IsValidSHA(c) {
			issues = append(issues, ReadyIssue{
				Code:    "INVALID_COMMIT",
				Message: fmt.Sprintf("平台 %s 的验收 commit %q 不是合法 Git SHA", platLabel, c),
			})
			return
		}
		if isRepo {
			if exists, cerr := gitutil.CommitExists(root, c); cerr == nil && !exists {
				issues = append(issues, ReadyIssue{
					Code:    "INVALID_COMMIT",
					Message: fmt.Sprintf("平台 %s 的验收 commit %s 在当前 Git 仓库中不存在", platLabel, c),
				})
				return
			}
		}
		commits[c] = true
	}

	req := t.RequiredPlatforms()
	if len(req) > 0 {
		for _, p := range req {
			found := false
			for _, r := range rows {
				if !strings.EqualFold(strings.TrimSpace(r[0]), strings.TrimSpace(p)) {
					continue
				}
				found = true
				validateRow(p, r)
			}
			if !found {
				issues = append(issues, ReadyIssue{
					Code:    "RECEIPT_INCOMPLETE",
					Message: fmt.Sprintf("缺少平台 %s 的验收行", p),
				})
			}
		}
	} else {
		if len(rows) == 0 {
			issues = append(issues, ReadyIssue{
				Code:    "RECEIPT_INCOMPLETE",
				Message: "验收矩阵缺少验收数据行",
			})
		}
		for _, r := range rows {
			platLabel := strings.TrimSpace(r[0])
			if platLabel == "" {
				platLabel = "any"
			}
			validateRow(platLabel, r)
		}
	}

	distinct := make([]string, 0, len(commits))
	for c := range commits {
		distinct = append(distinct, c)
	}
	sort.Strings(distinct)
	if len(distinct) > 1 {
		issues = append(issues, ReadyIssue{
			Code:    "RECEIPT_INCOMPLETE",
			Message: fmt.Sprintf("各平台验收 commit 不一致: %s", strings.Join(distinct, " / ")),
		})
	}
	if len(issues) > 0 || len(distinct) == 0 {
		return "", issues
	}
	return distinct[0], nil
}

// checkReceiptMeta 检查 RECEIPT 段非表格行中的模板占位符（rc=?）与「交付提交」SHA 真实性。
func checkReceiptMeta(root string, isRepo bool, section string) []ReadyIssue {
	var issues []ReadyIssue
	inFence := false
	reportedRC := false
	for _, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if isFenceToggle(trimmed) {
			inFence = !inFence
			continue
		}
		if inFence || strings.HasPrefix(trimmed, "|") {
			continue
		}
		if !reportedRC && rcPlaceholderRe.MatchString(line) {
			reportedRC = true
			issues = append(issues, ReadyIssue{
				Code:    "RECEIPT_INCOMPLETE",
				Message: "RECEIPT 含未填写的门禁占位符 rc=?",
			})
		}
		if m := deliveryCommitRe.FindStringSubmatch(line); m != nil {
			raw := strings.TrimSpace(m[1])
			if raw == "" || isPlaceholderToken(strings.Trim(raw, "`")) {
				issues = append(issues, ReadyIssue{
					Code:    "RECEIPT_INCOMPLETE",
					Message: "RECEIPT 的「交付提交」为空或仍为模板占位符",
				})
				continue
			}
			tokens := extractCommitTokens(raw)
			if len(tokens) == 0 {
				issues = append(issues, ReadyIssue{
					Code:    "RECEIPT_INCOMPLETE",
					Message: "RECEIPT 的「交付提交」为空或仍为模板占位符",
				})
				continue
			}
			for _, tok := range tokens {
				if isPlaceholderToken(tok) {
					issues = append(issues, ReadyIssue{
						Code:    "RECEIPT_INCOMPLETE",
						Message: fmt.Sprintf("RECEIPT 的「交付提交」含占位符 %q", tok),
					})
					continue
				}
				if !gitutil.IsValidSHA(tok) {
					issues = append(issues, ReadyIssue{
						Code:    "INVALID_COMMIT",
						Message: fmt.Sprintf("RECEIPT 的「交付提交」含非法 commit SHA %q", tok),
					})
					continue
				}
				if isRepo {
					if exists, err := gitutil.CommitExists(root, tok); err == nil && !exists {
						issues = append(issues, ReadyIssue{
							Code:    "INVALID_COMMIT",
							Message: fmt.Sprintf("RECEIPT 的「交付提交」%s 在当前 Git 仓库中不存在", tok),
						})
					}
				}
			}
		}
	}
	return issues
}

// extractCommitTokens 从「交付提交」取值中提取一个或多个提交 SHA（支持逗号/斜杠/顿号分隔与后附括号说明）。
func extractCommitTokens(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == '/' || r == ';'
	})
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		// 截断附注，如 "`abc1234`（核心改动）" 或 "abc1234 (feat)"
		if idx := strings.IndexAny(p, " \t(（"); idx > 0 {
			p = p[:idx]
		}
		p = strings.Trim(strings.TrimSpace(p), "`")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func countUncheckedTasks(section string) (count int, first string) {
	inFence := false
	for _, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if isFenceToggle(trimmed) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := uncheckedCheckboxRe.FindStringSubmatch(line); m != nil {
			count++
			if first == "" {
				first = strings.TrimSpace(m[1])
			}
		}
	}
	return count, first
}

func isFenceToggle(trimmed string) bool {
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

func isAnglePlaceholder(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") && len(s) >= 2
}

func isPlaceholderToken(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || isAnglePlaceholder(s) {
		return true
	}
	switch strings.ToUpper(s) {
	case "PENDING", "TBD", "TODO", "N/A", "NONE", "-":
		return true
	}
	return false
}

// receiptText 提取 `## 2. RECEIPT` 段：从该标题之后到下一个一级/二级标题或文末为止。
func receiptText(body string) (string, bool) {
	return sectionText(body, receiptHeading)
}

func sectionText(body string, heading *regexp.Regexp) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	start := -1
	for i, l := range lines {
		if m := heading.FindStringIndex(l); m != nil && (m[1] == len(l) || !isASCIILetter(l[m[1]])) {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	end := len(lines)
	for j := start + 1; j < len(lines); j++ {
		if sectionHeading.MatchString(lines[j]) {
			end = j
			break
		}
	}
	return strings.Join(lines[start+1:end], "\n"), true
}

func isASCIILetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// parseMatrix 解析 Markdown 表格，返回表头之后的数据行（每行 5 个单元格）。
func parseMatrix(section string) ([][]string, error) {
	lines := strings.Split(section, "\n")
	for i := 0; i+1 < len(lines); i++ {
		head := splitRow(lines[i])
		if len(head) != len(matrixHeader) || !headerMatches(head) {
			continue
		}
		sep := splitRow(lines[i+1])
		if len(sep) != len(matrixHeader) || !isSeparatorRow(sep) {
			return nil, fmt.Errorf("验收矩阵表头之后缺少 |---|---|---|---|---| 分隔行")
		}
		var rows [][]string
		for j := i + 2; j < len(lines); j++ {
			if !strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				break
			}
			cells := splitRow(lines[j])
			if len(cells) != len(matrixHeader) {
				return nil, fmt.Errorf("验收矩阵第 %d 行有 %d 列，期望 %d 列", j-i-1, len(cells), len(matrixHeader))
			}
			rows = append(rows, cells)
		}
		return rows, nil
	}
	return nil, fmt.Errorf("RECEIPT 中未找到验收矩阵表格（表头须为 | 平台 | 运行环境 | 验收 commit | 门禁结果 | 结论 |）")
}

// splitRow 把 Markdown 表格行拆成单元格（支持 \| 转义）。
func splitRow(line string) []string {
	line = strings.ReplaceAll(strings.TrimSpace(line), `\|`, "\x00")
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	cells := strings.Split(line, "|")
	for i, c := range cells {
		cells[i] = strings.ReplaceAll(strings.TrimSpace(c), "\x00", "|")
	}
	return cells
}

func headerMatches(cells []string) bool {
	for i, want := range matrixHeader {
		if !strings.HasPrefix(strings.Trim(cells[i], "`"), want) {
			return false
		}
	}
	return true
}

func isSeparatorRow(cells []string) bool {
	for _, c := range cells {
		if !separatorCell.MatchString(c) {
			return false
		}
	}
	return true
}
