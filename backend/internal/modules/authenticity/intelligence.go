package authenticity

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"apiunit/internal/model"
)

// 智力测试：让模型生成一段“骑自行车”的 SVG 2D 动画，用可渲染的 HTML
// 作为能力证据。模型输出常见的两类问题在这里统一处理：
//
//  1. 回复被截断（finish_reason=length / MAX_TOKENS）——先识别，再自动用
//     更高的输出上限重试一次，仍不完整则明确失败；
//  2. 回复夹杂解释文字或 Markdown 围栏——从原文中提取完整的 HTML/SVG
//     文档，纯净度单独作为元数据检查，避免“转 SVG 失败”。
const (
	intelDefaultSubject = "一名宇航员"
	intelMaxTokensCap   = 32768
	intelCaseID         = "intel.svg"

	intelSystemPrompt = `你是前端图形生成器，只输出代码。必须遵守：
1. 只输出一个完整 HTML 文档：从 <!DOCTYPE html> 开始，到 </html> 结束；
2. 图形全部使用内联 SVG 绘制，禁止引用外部图片、字体、脚本或样式表；
3. 2D 动画必须用 SVG SMIL（<animate>/<animateTransform>）或内联 CSS（@keyframes），禁止使用 <script>；
4. 不要输出 Markdown 代码围栏，不要输出解释、前言或后记。`

	// 预览用的 CSP：允许内联样式与 data: 图片，禁止脚本和任何外部网络请求。
	intelCSPMeta = `<meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data: blob:; style-src 'unsafe-inline'; font-src data:;">`
)

var (
	intelFenceRe           = regexp.MustCompile("(?s)(?:```|~~~)[A-Za-z0-9_+.-]*[ \\t]*\\r?\\n(.*?)(?:```|~~~)")
	intelScriptRe          = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	intelSelfCloseScriptRe = regexp.MustCompile(`(?is)<script\b[^>]*/>`)
	intelHeadRe            = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	intelHTMLTagRe         = regexp.MustCompile(`(?i)<html\b[^>]*>`)
	intelDoctypeRe         = regexp.MustCompile(`(?i)^\s*<!doctype[^>]*>`)
)

// intelDoc 是从模型原文中提取出来的可预览文档。
type intelDoc struct {
	Found     bool
	Complete  bool
	Kind      string // document | svg
	Fenced    bool   // 原文带 Markdown 代码围栏
	Preamble  bool   // 文档前有解释文字
	Postamble bool   // 文档后有解释文字
	HTML      string // 已清洗、可直接放入沙箱 iframe 的完整文档
	Bytes     int
}

// intelScene 是单个场景的生成结果；每个场景独立记录一条 item，便于预览
// 时按场景并排展示请求时间、提示词和动画。
type intelScene struct {
	index     int
	subject   string
	caseID    string
	res       httpResult
	retryNote string
	doc       intelDoc
	checks    []CheckReport
}

func (r *modelRun) runIntelligence() {
	modes := r.cfg.Intelligence.Modes
	if len(modes) == 0 {
		modes = []string{intelModeSVG}
	}
	runSVG := hasIntelMode(modes, intelModeSVG)
	runMath := hasIntelMode(modes, intelModeMath)

	var prompts []string
	if runSVG {
		prompts = intelligencePrompts(r.cfg.Intelligence)
	}
	var mathTasks []intelMathTask
	if runMath {
		mathTasks = lookupIntelMathTasks(r.cfg.Intelligence.MathTasks)
	}
	total := len(prompts) + len(mathTasks)

	index := 0
	scenes := make([]intelScene, 0, len(prompts))
	for _, subject := range prompts {
		index++
		r.stage(fmt.Sprintf("智力测试 %d/%d：%s", index, total, subject))
		scenes = append(scenes, r.runIntelligenceScene(index, total, subject))
	}
	mathScenes := make([]intelMathScene, 0, len(mathTasks))
	for _, task := range mathTasks {
		index++
		r.stage(fmt.Sprintf("智力测试 %d/%d：数学 · %s", index, total, task.Name))
		mathScenes = append(mathScenes, r.runMathScene(index, total, task))
	}
	if runSVG {
		r.add(intelAggregateChecks(scenes)...)
	}
	if runMath {
		r.add(intelMathAggregateChecks(mathScenes)...)
	}
}

func (r *modelRun) runIntelligenceScene(index, total int, subject string) intelScene {
	prompt := intelligencePrompt(subject)
	caseID := fmt.Sprintf("%s.%d", intelCaseID, index)
	startedAt := time.Now().UnixMilli()

	thinkingLevel := r.cfg.Intelligence.ThinkingLevel
	res, text, finish, retryNote, thinkingApplied := r.intelGenerateWithRetry(
		intelSystemPrompt, prompt, r.cfg.Intelligence.MaxTokens, *r.cfg.Intelligence.Temperature, thinkingLevel, caseID,
	)
	r.lastText = text
	r.lastFinish = finish

	doc := extractIntelDocument(text)
	checks := intelSceneChecks(caseID, res, finish, doc, retryNote)

	meta := map[string]any{
		"intelligence":   true,
		"intelMode":      intelModeSVG,
		"intelSubject":   subject,
		"intelPrompt":    prompt,
		"intelIndex":     index,
		"intelTotal":     total,
		"intelStartedAt": startedAt,
		"intelKind":      doc.Kind,
		"intelComplete":  doc.Complete,
		"intelBytes":     doc.Bytes,
	}
	if retryNote != "" {
		meta["intelRetry"] = retryNote
	}
	if thinkingLevel != "" {
		meta["intelThinkingLevel"] = thinkingLevel
		meta["intelThinkingApplied"] = thinkingApplied
	}
	if doc.HTML != "" {
		meta["intelHtml"] = doc.HTML
	}
	switch {
	case res.Err != nil:
		meta["intelError"] = res.Err.Error()
	case !res.statusOK():
		meta["intelError"] = fmt.Sprintf("HTTP %d: %s", res.Status,
			truncateText(strings.TrimSpace(string(res.Body)), 200))
	}
	r.recordExtra(res, caseID, "智力测试："+subject, GroupIntelligence, text, meta, checks...)

	return intelScene{
		index: index, subject: subject, caseID: caseID,
		res: res, retryNote: retryNote, doc: doc, checks: checks,
	}
}

// intelligencePrompts 返回去重后的场景列表，兼容旧版单场景 Prompt 字段。
func intelligencePrompts(cfg IntelligenceConfig) []string {
	raw := cfg.Prompts
	if len(raw) == 0 && strings.TrimSpace(cfg.Prompt) != "" {
		raw = []string{cfg.Prompt}
	}
	if len(raw) == 0 {
		raw = []string{intelDefaultSubject}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		out = []string{intelDefaultSubject}
	}
	return out
}

// intelGenerateWithRetry 在输出被截断时用更高的输出上限重试一次，
// 并返回本次采用的结果、重试说明与实际是否应用了思考等级。
func (r *modelRun) intelGenerateWithRetry(systemPrompt, prompt string, maxTokens int, temperature float64, thinkingLevel, caseID string) (httpResult, string, string, string, bool) {
	res, text, finish, note, applied, usedMax, hitCeiling := r.intelGenerateSafe(systemPrompt, prompt, maxTokens, temperature, thinkingLevel, caseID)
	retryNote := note
	if finishTruncated(finish) && !hitCeiling && usedMax > 0 && usedMax < intelMaxTokensCap {
		retryMax := usedMax * 2
		if retryMax > intelMaxTokensCap {
			retryMax = intelMaxTokensCap
		}
		// 思考参数已被拒绝并回退过时，重试不再重复发送同一被拒参数。
		retryLevel := thinkingLevel
		if retryLevel != "" && !applied {
			retryLevel = ""
		}
		retryRes, retryText, retryFinish, retryFallback, retryApplied, retryUsedMax, _ := r.intelGenerateSafe(
			systemPrompt, prompt, retryMax, temperature, retryLevel, caseID,
		)
		// 只在重试确实拿到不更短的输出时替换，避免第二次返回空内容把
		// 第一次的可预览片段覆盖掉。
		if retryRes.Err == nil && retryRes.statusOK() && len(retryText) >= len(text) {
			res, text, finish, applied = retryRes, retryText, retryFinish, retryApplied
			truncNote := fmt.Sprintf("首次输出在 %d 上限被截断，已自动用 %d 重试", usedMax, retryUsedMax)
			if retryFallback != "" {
				truncNote += "；" + retryFallback
			}
			retryNote = appendFallback(note, truncNote)
		}
	}
	return res, text, finish, retryNote, applied
}

// intelGenerateSafe 在输出上限被上游拒绝时逐级回退。部分旧模型
// （例如早期 Claude）单次输出上限只有 8K/4K，直接把默认的 16K 发过去
// 会得到 400；回退后仍能完成生成。思考参数被上游拒绝时退回不指定等级。
// 返回值：响应/正文/结束原因/说明/是否应用思考等级/实际请求上限/是否触发过上限回退。
func (r *modelRun) intelGenerateSafe(systemPrompt, prompt string, maxTokens int, temperature float64, thinkingLevel, caseID string) (httpResult, string, string, string, bool, int, bool) {
	attemptMax := maxTokens
	res, text, finish, applied, usedMax := r.intelGenerate(systemPrompt, prompt, attemptMax, temperature, thinkingLevel, caseID)
	hitCeiling := false
	for _, fallback := range []int{8192, 4096} {
		if res.Status != 400 || !tokenLimitRejected(res.Body) {
			break
		}
		if fallback >= attemptMax {
			continue
		}
		attemptMax = fallback
		hitCeiling = true
		res, text, finish, applied, usedMax = r.intelGenerate(systemPrompt, prompt, attemptMax, temperature, thinkingLevel, caseID)
	}
	note := ""
	if thinkingLevel != "" && applied && (res.Status == 400 || res.Status == 422) && intelThinkingParamRejected(res.Body) {
		// 回退时使用调用方原始/已验证的 attemptMax，避免把思考模式自动抬高的
		// max_tokens 带入非思考重试。
		fallbackRes, fallbackText, fallbackFinish, fallbackApplied, fallbackMax := r.intelGenerate(
			systemPrompt, prompt, attemptMax, temperature, "", caseID,
		)
		if fallbackRes.Err == nil && fallbackRes.statusOK() {
			note = fmt.Sprintf("思考等级 %s 被上游拒绝，已回退为不指定", thinkingLevel)
			res, text, finish, applied, usedMax = fallbackRes, fallbackText, fallbackFinish, fallbackApplied, fallbackMax
		}
	}
	if thinkingLevel != "" && !applied && note == "" && res.Err == nil && res.statusOK() {
		note = fmt.Sprintf("当前模型不支持思考等级 %s，本次未发送思考参数", thinkingLevel)
	}
	return res, text, finish, note, applied, usedMax, hitCeiling
}

// tokenLimitRejected 判断 400 是否由输出上限过大引起。
func tokenLimitRejected(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, name := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens", "maxoutputtokens"} {
		if strings.Contains(s, name) {
			return true
		}
	}
	return false
}

// intelGenerate 按协议发送一次生成请求，并返回响应、正文、结束原因、
// 本次请求是否实际写入了思考等级参数，以及请求体实际使用的输出上限。
func (r *modelRun) intelGenerate(systemPrompt, prompt string, maxTokens int, temperature float64, thinkingLevel, caseID string) (httpResult, string, string, bool, int) {
	switch r.protocolName {
	case model.ProtocolClaude:
		cfg := ChallengeConfig{MaxTokens: maxTokens, Temperature: &temperature}
		messages := []any{map[string]any{"role": "user", "content": prompt}}
		body := claudeBody(r.job.model, messages, systemPrompt, cfg, false, false, false)
		applied := applyClaudeIntelThinking(body, r.job.model, thinkingLevel, maxTokens)
		usedMax := maxTokens
		if v, ok := body["max_tokens"].(int); ok && v > 0 {
			usedMax = v
		}
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
		r.observe(res)
		parsed := parseClaude(res.Body)
		r.captureClaude(parsed, caseID)
		return res, parsed.Text, parsed.StopReason, applied, usedMax
	case model.ProtocolGemini:
		body := intelGeminiBodyWithThinking(r.job.model, systemPrompt, prompt, maxTokens, temperature, thinkingLevel)
		applied := false
		if gen, ok := body["generationConfig"].(map[string]any); ok {
			_, applied = gen["thinkingConfig"]
		}
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
		r.observe(res)
		parsed := parseGemini(res.Body)
		r.captureGemini(parsed)
		return res, parsed.Text, parsed.FinishReason, applied, maxTokens
	default:
		cfg := ChallengeConfig{MaxTokens: maxTokens, Temperature: &temperature}
		messages := []any{
			map[string]any{"role": "system", "content": systemPrompt},
			map[string]any{"role": "user", "content": prompt},
		}
		body := openAIChatBody(r.job.model, messages, cfg, false, false, false)
		applied := applyOpenAIIntelThinking(body, r.job.model, thinkingLevel)
		usedMax := maxTokens
		if v, ok := body["max_completion_tokens"].(int); ok && v > 0 {
			usedMax = v
		} else if v, ok := body["max_tokens"].(int); ok && v > 0 {
			usedMax = v
		}
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
		r.observe(res)
		parsed := parseOpenAIChat(res.Body)
		r.captureOpenAI(parsed)
		return res, parsed.Content, parsed.FinishReason, applied, usedMax
	}
}

func intelGeminiBody(modelName, system, prompt string, maxTokens int, temperature float64) map[string]any {
	return intelGeminiBodyWithThinking(modelName, system, prompt, maxTokens, temperature, "")
}

func intelGeminiBodyWithThinking(modelName, system, prompt string, maxTokens int, temperature float64, thinkingLevel string) map[string]any {
	gen := map[string]any{"maxOutputTokens": maxTokens}
	if geminiSupportsTemperature(modelName) {
		gen["temperature"] = temperature
	}
	applyGeminiIntelThinking(gen, modelName, thinkingLevel)
	return map[string]any{
		"systemInstruction": map[string]any{
			"parts": []any{map[string]any{"text": system}},
		},
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": prompt}}},
		},
		"generationConfig": gen,
	}
}

// intelSceneChecks 只保留一个机械检查：输出能否解析成可预览的 HTML/SVG。
// 动画质量、主题是否贴切等判断交给使用者对照预览完成。
func intelSceneChecks(caseID string, res httpResult, finish string, doc intelDoc, retryNote string) []CheckReport {
	status := StatusPass
	var evidence string
	switch {
	case res.Err != nil || !res.statusOK():
		status = StatusFail
		evidence = "请求失败: " + httpEvidence(res)
	case !doc.Found:
		status = StatusFail
		evidence = "未解析出 HTML/SVG"
		if finish != "" {
			evidence += "；finish=" + finish
		}
		if retryNote != "" {
			evidence += "；" + retryNote
		}
	default:
		evidence = fmt.Sprintf("%s 已解析，%d 字节", doc.Kind, doc.Bytes)
		if !doc.Complete {
			evidence += "；结构不完整，已尽量修复预览"
		}
		if doc.Fenced || doc.Preamble || doc.Postamble {
			evidence += "；已剥离围栏/前后说明"
		}
		if finish != "" {
			evidence += "；finish=" + finish
		}
		if retryNote != "" {
			evidence += "；" + retryNote
		}
	}
	return []CheckReport{{
		ID: "IT1", Group: GroupIntelligence, Name: "生成结果可解析",
		Status: status, Weight: WeightCapability, Evidence: evidence,
		CaseID: caseID, DurationMs: int64(res.LatencyMs),
	}}
}

// intelAggregateChecks 把多个场景汇总成一条“可解析”检查：
// 全部场景可解析为通过，部分可解析为警告，全部失败为失败。
// 具体哪张图更好看由使用者点“并排预览”自行判断。
func intelAggregateChecks(scenes []intelScene) []CheckReport {
	if len(scenes) == 0 {
		return nil
	}
	out := CheckReport{
		ID: "IT1", Group: GroupIntelligence, Name: "生成结果可解析",
		Weight: WeightCapability, CaseID: scenes[0].caseID,
	}
	var parsed, failed []string
	pass := 0
	var totalMs int64
	for _, s := range scenes {
		totalMs += int64(s.res.LatencyMs)
		c := intelCheckByID(s.checks, "IT1")
		label := fmt.Sprintf("场景 %d（%s）", s.index, s.subject)
		if c.Status == StatusPass || c.Status == StatusWarn {
			pass++
			detail := fmt.Sprintf("%s，%d 字节", s.doc.Kind, s.doc.Bytes)
			if !s.doc.Complete {
				detail += "（结构不完整，已尽量修复预览）"
			}
			if s.retryNote != "" {
				detail += "；" + s.retryNote
			}
			parsed = append(parsed, label+"："+detail)
			continue
		}
		failed = append(failed, label+"："+compactIntelEvidence(c.Evidence))
	}
	out.DurationMs = totalMs
	switch {
	case pass == len(scenes):
		out.Status = StatusPass
		out.Evidence = fmt.Sprintf("%d/%d 场景可解析；%s", pass, len(scenes), strings.Join(parsed, "；"))
	case pass > 0:
		out.Status = StatusWarn
		out.Evidence = fmt.Sprintf("%d/%d 场景可解析；失败：%s", pass, len(scenes), strings.Join(failed, "；"))
	default:
		out.Status = StatusFail
		out.Evidence = fmt.Sprintf("0/%d 场景可解析；%s", len(scenes), strings.Join(failed, "；"))
	}
	return []CheckReport{out}
}

func intelCheckByID(checks []CheckReport, id string) CheckReport {
	for _, c := range checks {
		if c.ID == id {
			return c
		}
	}
	return CheckReport{ID: id, Status: StatusNA}
}

func compactIntelEvidence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	return truncateText(s, 220)
}

func intelligencePrompt(subject string) string {
	s := strings.TrimSpace(subject)
	if s == "" {
		s = intelDefaultSubject
	}
	return fmt.Sprintf("生成一个完整的 HTML 文件：用内联 SVG 绘制「%s骑自行车」的 2D 动画。需要体现车轮旋转、身体或腿部随踏板循环运动。只输出 HTML 代码，不要任何解释。", s)
}

func finishTruncated(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens", "max_tokens_reached", "token_limit":
		return true
	}
	return false
}

// extractIntelDocument 从模型原文中提取完整文档：
//   - 优先遍历 Markdown 围栏，选取其中最长的、包含 <html>/<svg> 的代码块；
//   - 其次找 <!DOCTYPE html>/<html> 到 </html> 的完整文档；
//   - 最后把单独的 <svg> 片段包装成 HTML 文档；
//   - 缺少闭合标签时尽量在最后一个 </svg> 处截断，保证预览可渲染。
func extractIntelDocument(text string) intelDoc {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return intelDoc{}
	}
	fenced := false
	if body, ok := pickIntelFence(raw); ok {
		raw = body
		fenced = true
	}
	lower := strings.ToLower(raw)

	start := -1
	for _, marker := range []string{"<!doctype html", "<html"} {
		if i := strings.Index(lower, marker); i >= 0 && (start < 0 || i < start) {
			start = i
		}
	}
	// 只有 DOCTYPE 或 <html> 开头才按完整文档处理；如果只有 DOCTYPE 而实际
	// 是裸 <svg>，继续走片段包装，避免把“有闭合 SVG 的输出”误判为截断。
	hasHTMLTag := strings.Contains(lower, "<html")
	if start >= 0 && hasHTMLTag {
		const closeHTML = "</html>"
		end := strings.LastIndex(lower, closeHTML)
		preamble := strings.TrimSpace(raw[:start]) != ""
		if end >= start {
			docRaw := strings.TrimSpace(raw[start : end+len(closeHTML)])
			postamble := strings.TrimSpace(raw[end+len(closeHTML):]) != ""
			lowerDoc := strings.ToLower(docRaw)
			// </html> 存在但内部 <svg> 没闭合，同样视为结构不完整。
			balanced := !strings.Contains(lowerDoc, "<svg") || strings.Contains(lowerDoc, "</svg>")
			if !balanced {
				// 预览时补闭合标签；报告仍标记为不完整。
				if i := strings.LastIndex(lowerDoc, "</body>"); i >= 0 {
					docRaw = docRaw[:i] + "</svg>" + docRaw[i:]
				} else {
					docRaw += "</svg>"
				}
			}
			html := sanitizeIntelHTML(docRaw)
			return intelDoc{
				Found: true, Complete: balanced, Kind: "document", Fenced: fenced,
				Preamble: preamble, Postamble: postamble, HTML: html, Bytes: len(html),
			}
		}
		// 没有 </html>：在最后一个 </svg> 处截断，避免把尾部解释文字带进预览。
		cut := len(raw)
		if i := strings.LastIndex(lower, "</svg>"); i >= start {
			cut = i + len("</svg>")
		}
		docRaw := strings.TrimSpace(raw[start:cut])
		lowerDoc := strings.ToLower(docRaw)
		if strings.Contains(lowerDoc, "<svg") && !strings.Contains(lowerDoc, "</svg>") {
			docRaw += "\n</svg>"
		}
		if !strings.Contains(lowerDoc, "</body>") {
			docRaw += "\n</body>"
		}
		docRaw += "\n</html>"
		html := sanitizeIntelHTML(docRaw)
		return intelDoc{
			Found: true, Complete: false, Kind: "document", Fenced: fenced,
			Preamble: preamble, Postamble: cut < len(raw), HTML: html, Bytes: len(html),
		}
	}

	svgStart := strings.Index(lower, "<svg")
	if svgStart < 0 {
		return intelDoc{}
	}
	// 裸 SVG 片段可能把 CSS 动画放在前面的 <style> 里，一并保留。
	fragStart := svgStart
	if styleStart := strings.LastIndex(lower[:svgStart], "<style"); styleStart >= 0 {
		if styleEnd := strings.Index(lower[styleStart:svgStart], "</style>"); styleEnd >= 0 {
			fragStart = styleStart
		}
	}
	const closeSVG = "</svg>"
	svgEnd := strings.LastIndex(lower, closeSVG)
	complete := svgEnd > svgStart
	cut := len(raw)
	if complete {
		cut = svgEnd + len(closeSVG)
	}
	fragment := strings.TrimSpace(raw[fragStart:cut])
	if fragment == "" {
		return intelDoc{}
	}
	if !complete {
		// 浏览器对残缺 SVG 也能渲染，补一个闭合标签让预览更稳定。
		fragment += closeSVG
	}
	fragment = stripIntelScripts(fragment)
	html := wrapIntelSVG(fragment)
	preamble := strings.TrimSpace(raw[:fragStart])
	if strings.HasPrefix(strings.ToLower(preamble), "<!doctype") {
		preamble = ""
	}
	return intelDoc{
		Found: true, Complete: complete, Kind: "svg", Fenced: fenced,
		Preamble:  preamble != "",
		Postamble: complete && strings.TrimSpace(raw[cut:]) != "",
		HTML:      html, Bytes: len(html),
	}
}

func pickIntelFence(raw string) (string, bool) {
	best := ""
	for _, m := range intelFenceRe.FindAllStringSubmatch(raw, -1) {
		cand := strings.TrimSpace(m[1])
		lower := strings.ToLower(cand)
		if !strings.Contains(lower, "<svg") && !strings.Contains(lower, "<html") {
			continue
		}
		if len(cand) > len(best) {
			best = cand
		}
	}
	return best, best != ""
}

func stripIntelScripts(doc string) string {
	doc = intelScriptRe.ReplaceAllString(doc, "")
	return intelSelfCloseScriptRe.ReplaceAllString(doc, "")
}

// sanitizeIntelHTML 移除脚本并注入 CSP。真正的隔离由前端沙箱 iframe 完成；
// 这里的处理是纵深防御，同时把预览限制在无网络、无脚本的环境中。
func sanitizeIntelHTML(doc string) string {
	return injectIntelCSP(stripIntelScripts(doc))
}

func injectIntelCSP(doc string) string {
	if loc := intelHeadRe.FindStringIndex(doc); loc != nil {
		return doc[:loc[1]] + intelCSPMeta + doc[loc[1]:]
	}
	if loc := intelHTMLTagRe.FindStringIndex(doc); loc != nil {
		return doc[:loc[1]] + "<head>" + intelCSPMeta + "</head>" + doc[loc[1]:]
	}
	// 没有 <html>/<head>（例如只有 DOCTYPE + SVG）：去掉 DOCTYPE 后包一层
	// 带 CSP 的完整文档，避免把 meta 放到 DOCTYPE 之前。
	body := doc
	if loc := intelDoctypeRe.FindStringIndex(doc); loc != nil {
		body = doc[loc[1]:]
	}
	return "<!DOCTYPE html><html><head>" + intelCSPMeta + "</head><body>" + body + "</body></html>"
}

func wrapIntelSVG(svg string) string {
	return `<!DOCTYPE html><html><head>` + intelCSPMeta +
		`<style>html,body{margin:0;height:100%;display:grid;place-items:center;background:#fff}svg{max-width:100%;max-height:96vh}</style></head><body>` +
		svg + `</body></html>`
}
