package governance

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/guohub8080/exdevai/internal/frontmatter"
)

// matrixHeader 是验收矩阵的表头列名（单元格以其为前缀即匹配，允许 "运行环境（由 verify 打印）" 这类带注释的表头）。
var matrixHeader = []string{"平台", "运行环境", "验收 commit", "门禁结果", "结论"}

var (
	receiptHeading = regexp.MustCompile(`^##\s+2\.\s+RECEIPT`)
	sectionHeading = regexp.MustCompile(`^#{1,2}\s`)
	separatorCell  = regexp.MustCompile(`^:?-{3,}:?$`)
)

// checkMatrix 校验跨平台验收矩阵一致性：仅对 status == READY_FOR_REVIEW 且必验平台非 any 的工单生效。
func checkMatrix(o Options, docs []*ticketDoc) bool {
	ok, checked := true, 0
	for _, d := range docs {
		if d.T.Status != frontmatter.StatusReadyForReview {
			continue
		}
		req := d.T.RequiredPlatforms()
		if len(req) == 0 {
			continue
		}
		checked++
		commit, fails := verifyMatrix(d.T.Meta.Body(), req)
		if len(fails) > 0 {
			ok = false
			for _, f := range fails {
				fmt.Fprintf(o.Out, "[FAIL] 工单 %s: %s\n", d.Rel, f)
			}
			fmt.Fprintf(o.Out, "[FAIL] 工单 %s: 跨平台验收未完成，全部平台通过前请保持 status: PARTIAL_VERIFIED\n", d.Rel)
			continue
		}
		fmt.Fprintf(o.Out, "[INFO] 工单 %s: 必验平台 [%s] 均为 PASS，验收 commit %s 一致\n", d.Rel, strings.Join(req, ", "), commit)
	}
	if checked == 0 {
		fmt.Fprintln(o.Out, "[INFO] 无待校验的跨平台验收矩阵（仅校验 READY_FOR_REVIEW 且必验平台非 any 的工单）")
	}
	return ok
}

// verifyMatrix 解析 RECEIPT 中的验收矩阵并校验：每个必验平台都有一行、结论为 PASS、
// 验收 commit 非空且全部一致。通过时返回该 commit；否则返回全部失败原因。
func verifyMatrix(body string, required []string) (commit string, fails []string) {
	section, ok := receiptText(body)
	if !ok {
		return "", []string{`正文缺少 "## 2. RECEIPT" 段，无法解析验收矩阵`}
	}
	rows, err := parseMatrix(section)
	if err != nil {
		return "", []string{err.Error()}
	}
	commits := map[string]bool{}
	for _, p := range required {
		found := false
		for _, r := range rows {
			if !strings.EqualFold(strings.TrimSpace(r[0]), strings.TrimSpace(p)) {
				continue
			}
			found = true
			if verdict := strings.TrimSpace(r[4]); !strings.EqualFold(verdict, "PASS") {
				fails = append(fails, fmt.Sprintf("平台 %s 的结论为 %q（要求 PASS）", p, verdict))
				continue
			}
			c := strings.Trim(strings.TrimSpace(r[2]), "`")
			if c == "" || (strings.HasPrefix(c, "<") && strings.HasSuffix(c, ">")) {
				fails = append(fails, fmt.Sprintf("平台 %s 的验收 commit 为空", p))
				continue
			}
			commits[c] = true
		}
		if !found {
			fails = append(fails, fmt.Sprintf("缺少平台 %s 的验收行", p))
		}
	}
	distinct := make([]string, 0, len(commits))
	for c := range commits {
		distinct = append(distinct, c)
	}
	sort.Strings(distinct)
	if len(distinct) > 1 {
		fails = append(fails, fmt.Sprintf("各平台验收 commit 不一致: %s", strings.Join(distinct, " / ")))
	}
	if len(fails) > 0 {
		return "", fails
	}
	return distinct[0], nil
}

// receiptText 提取 `## 2. RECEIPT` 段：从该标题之后到下一个一级/二级标题或文末为止。
func receiptText(body string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	start := -1
	for i, l := range lines {
		if m := receiptHeading.FindStringIndex(l); m != nil && (m[1] == len(l) || !isASCIILetter(l[m[1]])) {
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
