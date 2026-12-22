package authenticity

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 数学逻辑测试：使用内置题库，要求模型只输出最终整数，由后端精确比对答案。
// 题目答案均可通过确定性计算（枚举 / 组合计数 / 数论）验证，不依赖模型自评。
const (
	intelModeSVG  = "svg"
	intelModeMath = "math"

	intelMathCaseID   = "intel.math"
	intelMathMaxTasks = 8

	intelMathSystemPrompt = `You are a precise math solver. Output ONLY the final integer in decimal with no commas, units, reasoning, punctuation, or markdown fences.`
)

// IntelMathTaskOption 暴露给前端展示的数学题目信息（不包含答案）。
type IntelMathTaskOption struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
}

type intelMathTask struct {
	ID     string
	Name   string
	Prompt string
	Answer int
}

var intelMathTaskBank = []intelMathTask{
	{
		ID:     "count_3_5_9",
		Name:   "3/5 倍数且含 9",
		Prompt: "Find the exact number of integers n from 1 to 1000 (inclusive) that are divisible by 3 or 5, NOT divisible by 7, and whose decimal representation contains the digit '9' at least once. Give ONLY the final integer.",
		Answer: 100,
	},
	{
		ID:     "count_4_6_2",
		Name:   "4/6 倍数且含 2",
		Prompt: "How many integers n from 1 to 2000 (inclusive) are divisible by 4 or 6, NOT divisible by 9, and whose decimal representation contains the digit '2' at least once? Give ONLY the final integer.",
		Answer: 209,
	},
	{
		ID:     "four_digit_div12",
		Name:   "四位不重复数字整除 12",
		Prompt: "How many 4-digit positive integers have four distinct non-zero digits and are divisible by 12? Give ONLY the final integer.",
		Answer: 228,
	},
	{
		ID:     "seating_constraints",
		Name:   "七人座位限制",
		Prompt: "In how many ways can 7 distinct people, including Alice, Bob, and Carol, be seated in a row of 7 chairs if Alice is not seated next to Bob and Carol is not seated in either end chair? Give ONLY the final integer.",
		Answer: 2640,
	},
	{
		ID:     "divisor_sum_12",
		Name:   "恰好 12 个因数的整数和",
		Prompt: "Find the sum of all positive integers n from 1 to 2000 (inclusive) that have exactly 12 positive divisors. Give ONLY the final integer.",
		Answer: 218176,
	},
	{
		ID:     "strings_no_adjacent",
		Name:   "六位字符串相邻不同",
		Prompt: "How many 6-character strings over the alphabet {A, B, C, D} contain at least two A's and have no two adjacent characters equal? Give ONLY the final integer.",
		Answer: 492,
	},
	{
		ID:     "binary_101",
		Name:   "二进制含 101 且 6 个 1",
		Prompt: "How many integers n from 1 to 4095 (inclusive) have exactly 6 ones in their binary representation (without leading zeros) and contain the substring 101 in that binary representation? Give ONLY the final integer.",
		Answer: 732,
	},
}

// IntelMathTaskOptions 返回内置数学题目的公开信息。
func IntelMathTaskOptions() []IntelMathTaskOption {
	out := make([]IntelMathTaskOption, 0, len(intelMathTaskBank))
	for _, task := range intelMathTaskBank {
		out = append(out, IntelMathTaskOption{ID: task.ID, Name: task.Name, Prompt: task.Prompt})
	}
	return out
}

// normalizeIntelModes 规范智力测试方式；旧客户端未传 modes 时默认仍走 SVG。
func normalizeIntelModes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{intelModeSVG}, nil
	}
	selected := map[string]bool{}
	for _, item := range raw {
		mode := strings.ToLower(strings.TrimSpace(item))
		switch mode {
		case intelModeSVG, intelModeMath:
			selected[mode] = true
		case "":
		default:
			return nil, fmt.Errorf("未知的智力测试方式: %s", item)
		}
	}
	out := make([]string, 0, 2)
	for _, mode := range []string{intelModeSVG, intelModeMath} {
		if selected[mode] {
			out = append(out, mode)
		}
	}
	if len(out) == 0 {
		return []string{intelModeSVG}, nil
	}
	return out, nil
}

func hasIntelMode(modes []string, want string) bool {
	for _, mode := range modes {
		if mode == want {
			return true
		}
	}
	return false
}

// normalizeIntelMathTasks 校验并去重数学题目 ID；启用数学模式但未选择时默认第一题。
func normalizeIntelMathTasks(raw []string) ([]string, error) {
	valid := map[string]bool{}
	for _, task := range intelMathTaskBank {
		valid[task.ID] = true
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if id == "" || seen[id] {
			continue
		}
		if !valid[id] {
			return nil, fmt.Errorf("未知的数学题目: %s", id)
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		out = append(out, intelMathTaskBank[0].ID)
	}
	if len(out) > intelMathMaxTasks {
		return nil, fmt.Errorf("数学题目不能超过 %d 个", intelMathMaxTasks)
	}
	return out, nil
}

func lookupIntelMathTasks(ids []string) []intelMathTask {
	byID := map[string]intelMathTask{}
	for _, task := range intelMathTaskBank {
		byID[task.ID] = task
	}
	out := make([]intelMathTask, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		task, ok := byID[strings.TrimSpace(id)]
		if !ok || seen[task.ID] {
			continue
		}
		seen[task.ID] = true
		out = append(out, task)
	}
	if len(out) == 0 {
		out = append(out, intelMathTaskBank[0])
	}
	return out
}

// intelMathScene 是单道数学题的请求与判定结果。
type intelMathScene struct {
	index     int
	task      intelMathTask
	caseID    string
	res       httpResult
	answer    int
	found     bool
	strict    bool
	correct   bool
	retryNote string
	check     CheckReport
}

func (r *modelRun) runMathScene(index, total int, task intelMathTask) intelMathScene {
	caseID := fmt.Sprintf("%s.%d", intelMathCaseID, index)
	startedAt := time.Now().UnixMilli()
	// 数学判定用温度 0，减少随机算术错误；与 SVG 生成共用输出上限与思考等级。
	thinkingLevel := r.cfg.Intelligence.ThinkingLevel
	res, text, finish, retryNote, thinkingApplied := r.intelGenerateWithRetry(
		intelMathSystemPrompt, task.Prompt, r.cfg.Intelligence.MaxTokens, 0, thinkingLevel, caseID,
	)
	r.lastText = text
	r.lastFinish = finish

	answer, found, strict := parseIntelMathAnswer(text)
	check := intelMathSceneCheck(caseID, res, finish, retryNote, task, text, answer, found, strict)
	correct := check.Status == StatusPass

	meta := map[string]any{
		"intelligence":      true,
		"intelMode":         intelModeMath,
		"intelTaskId":       task.ID,
		"intelSubject":      task.Name,
		"intelPrompt":       task.Prompt,
		"intelIndex":        index,
		"intelTotal":        total,
		"intelStartedAt":    startedAt,
		"intelExpected":     task.Answer,
		"intelCorrect":      correct,
		"intelStrictFormat": strict,
	}
	if found {
		meta["intelAnswer"] = answer
	}
	if retryNote != "" {
		meta["intelRetry"] = retryNote
	}
	if thinkingLevel != "" {
		meta["intelThinkingLevel"] = thinkingLevel
		meta["intelThinkingApplied"] = thinkingApplied
	}
	switch {
	case res.Err != nil:
		meta["intelError"] = res.Err.Error()
	case !res.statusOK():
		meta["intelError"] = fmt.Sprintf("HTTP %d: %s", res.Status,
			truncateText(strings.TrimSpace(string(res.Body)), 200))
	}
	r.recordExtra(res, caseID, "智力测试·数学："+task.Name, GroupIntelligence, text, meta, check)

	return intelMathScene{
		index: index, task: task, caseID: caseID, res: res,
		answer: answer, found: found, strict: strict, correct: correct,
		retryNote: retryNote, check: check,
	}
}

func intelMathSceneCheck(caseID string, res httpResult, finish, retryNote string, task intelMathTask, text string, answer int, found, strict bool) CheckReport {
	check := CheckReport{
		ID: "IT2", Group: GroupIntelligence, Name: "数学逻辑答案正确",
		Weight: WeightCapability, CaseID: caseID, DurationMs: int64(res.LatencyMs),
	}
	switch {
	case res.Err != nil || !res.statusOK():
		check.Status = StatusFail
		check.Evidence = "请求失败: " + httpEvidence(res)
	case !found:
		check.Status = StatusFail
		check.Evidence = "未解析出整数答案：" + truncateText(strings.TrimSpace(text), 160)
	case answer != task.Answer:
		check.Status = StatusFail
		check.Evidence = fmt.Sprintf("回答 %d，期望 %d", answer, task.Answer)
	default:
		check.Status = StatusPass
		check.Evidence = fmt.Sprintf("回答 %d，期望 %d", answer, task.Answer)
		if !strict {
			check.Evidence += "；回复含额外内容"
		}
	}
	if finish != "" {
		check.Evidence += "；finish=" + finish
	}
	if retryNote != "" {
		check.Evidence += "；" + retryNote
	}
	return check
}

// intelMathAggregateChecks 把多道数学题汇总成一条正确率检查。
func intelMathAggregateChecks(scenes []intelMathScene) []CheckReport {
	if len(scenes) == 0 {
		return nil
	}
	out := CheckReport{
		ID: "IT2", Group: GroupIntelligence, Name: "数学逻辑答案正确",
		Weight: WeightCapability, CaseID: scenes[0].caseID,
	}
	var passed, failed []string
	var totalMs int64
	for _, s := range scenes {
		totalMs += int64(s.res.LatencyMs)
		label := fmt.Sprintf("题 %d（%s）", s.index, s.task.Name)
		if s.correct {
			detail := fmt.Sprintf("回答 %d，期望 %d", s.answer, s.task.Answer)
			if !s.strict {
				detail += "（含额外内容）"
			}
			passed = append(passed, label+"："+detail)
			continue
		}
		failed = append(failed, label+"："+compactIntelEvidence(s.check.Evidence))
	}
	out.DurationMs = totalMs
	switch {
	case len(failed) == 0:
		out.Status = StatusPass
		out.Evidence = fmt.Sprintf("%d/%d 题正确；%s", len(scenes), len(scenes), strings.Join(passed, "；"))
	case len(passed) > 0:
		out.Status = StatusWarn
		out.Evidence = fmt.Sprintf("%d/%d 题正确；错误：%s", len(passed), len(scenes), strings.Join(failed, "；"))
	default:
		out.Status = StatusFail
		out.Evidence = fmt.Sprintf("0/%d 题正确；%s", len(scenes), strings.Join(failed, "；"))
	}
	return []CheckReport{out}
}

var (
	intelMathIntTokenRe     = regexp.MustCompile(`-?(?:\d{1,3}(?:,\d{3})+|\d+)`)
	intelMathDotZeroRe      = regexp.MustCompile(`\.0+$`)
	intelMathBoxedRe        = regexp.MustCompile(`\\boxed\{\s*(-?(?:\d{1,3}(?:,\d{3})+|\d+))\s*\}`)
	intelMathAnswerPhraseRe = regexp.MustCompile(`(?i)(?:final\s+)?(?:answer|result|total|count|sum)\s*(?:is|:|=)?\s*[^\d-]{0,8}(-?(?:\d{1,3}(?:,\d{3})+|\d+))`)
	intelMathEqualsRe       = regexp.MustCompile(`=\s*(-?(?:\d{1,3}(?:,\d{3})+|\d+))\s*\.?$`)
)

// parseIntelMathAnswer 提取模型回复中的整数答案，返回答案值、是否解析成功、
// 回复是否严格只包含整数。优先整段/末行精确整数，其次兼容夹杂说明文字的输出。
func parseIntelMathAnswer(text string) (value int, found bool, strict bool) {
	cleaned := cleanIntelMathText(text)
	if cleaned == "" {
		return 0, false, false
	}
	if n, ok := parseIntelMathInteger(cleaned); ok {
		return n, true, true
	}
	lines := strings.Split(cleaned, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := cleanIntelMathLine(lines[i])
		if line == "" {
			continue
		}
		if n, ok := parseIntelMathInteger(line); ok {
			return n, true, false
		}
	}
	// 兼容“答案 + 解释”的单行输出：优先匹配明确的答案表述或等式结果。
	for _, pattern := range []*regexp.Regexp{
		intelMathBoxedRe,
		intelMathAnswerPhraseRe,
		intelMathEqualsRe,
	} {
		matches := pattern.FindAllStringSubmatch(cleaned, -1)
		for i := len(matches) - 1; i >= 0; i-- {
			if len(matches[i]) < 2 {
				continue
			}
			if n, ok := parseIntelMathInteger(matches[i][1]); ok {
				return n, true, false
			}
		}
	}
	// 仍未命中时取第一个整数，避免把句尾解释里的数字当成答案。
	matches := intelMathIntTokenRe.FindAllString(cleaned, -1)
	for _, token := range matches {
		if n, ok := parseIntelMathInteger(token); ok {
			return n, true, false
		}
	}
	return 0, false, false
}

func cleanIntelMathText(text string) string {
	s := strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	if m := intelFenceRe.FindStringSubmatch(s); len(m) == 2 {
		s = strings.TrimSpace(m[1])
	}
	s = cleanIntelMathLine(s)
	return s
}

func cleanIntelMathLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "`*$ \t\r\n\"'“”")
	s = intelMathDotZeroRe.ReplaceAllString(s, "")
	s = strings.TrimSuffix(s, ".")
	return strings.TrimSpace(s)
}

func parseIntelMathInteger(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "_", "")
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}
