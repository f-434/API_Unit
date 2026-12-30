package authenticity

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"apiunit/internal/model"
	"apiunit/internal/tokenmeta"
	"apiunit/internal/tokens"
)

const defaultIntegrityPromptID = "p_builtin_model_identity"

// legacyFixedReplyPatterns 是旧版本内置的通用问候话术规则。模型对 "hi"
// 等问候提示词回复 "Hi! How can I help you?" 属于正常行为，不是固定回复，
// 因此不再作为默认规则，并在归一化旧配置时清理。
func legacyFixedReplyPatterns() []string {
	return []string{
		`(?i)^\s*(hello|hi|hey)\b.{0,60}\b(help|assist)\b`,
		`(?i)^\s*(你好|您好).{0,30}(帮助|协助|帮您)`,
	}
}

// DefaultIntegrityConfig 返回经过归一化的完整性检测默认配置；API 会把
// 它返回给前端作为表单初始值。
func DefaultIntegrityConfig() IntegrityConfig {
	limit := 20.0
	return IntegrityConfig{
		PromptIDs:                     []string{defaultIntegrityPromptID},
		AnomalyThresholdPct:           10,
		FileSamples:                   3,
		LongContextTokens:             30000,
		ThinkingSamples:               1,
		SignatureCharsPerThoughtToken: &limit,
		MaxOutputTokens:               0,
		FixedReplyPatterns:            []string{},
	}
}

func normalizeIntegrityConfig(c *IntegrityConfig, enabled bool) error {
	c.FileURI = strings.TrimSpace(c.FileURI)
	if len(c.FileURI) > 500 {
		return fmt.Errorf("完整性检测 fileUri 不能超过 500 个字符")
	}
	if c.AnomalyThresholdPct <= 0 {
		c.AnomalyThresholdPct = 10
	}
	if c.AnomalyThresholdPct > 100 {
		return fmt.Errorf("完整性检测异常阈值不能超过 100%%")
	}
	if c.FileSamples <= 0 {
		c.FileSamples = 3
	}
	if c.FileSamples > 20 {
		return fmt.Errorf("完整性检测 fileData 采样次数不能超过 20")
	}
	if c.LongContextTokens <= 0 {
		c.LongContextTokens = 30000
	}
	if c.LongContextTokens < 1000 || c.LongContextTokens > 200000 {
		return fmt.Errorf("完整性检测长上下文 Token 目标需在 1000 到 200000 之间")
	}
	if c.ThinkingSamples <= 0 {
		c.ThinkingSamples = 1
	}
	if c.ThinkingSamples > 10 {
		return fmt.Errorf("完整性检测思考采样次数不能超过 10")
	}
	if c.SignatureCharsPerThoughtToken == nil {
		limit := 20.0
		c.SignatureCharsPerThoughtToken = &limit
	}
	if *c.SignatureCharsPerThoughtToken > 1000 {
		return fmt.Errorf("完整性检测签名比例阈值不能超过 1000")
	}
	if c.MaxOutputTokens < 0 {
		return fmt.Errorf("完整性检测输出上限不能为负数（0 表示不限制）")
	}
	legacyPatterns := map[string]bool{}
	for _, pat := range legacyFixedReplyPatterns() {
		legacyPatterns[pat] = true
	}
	c.fixedReplyRes = c.fixedReplyRes[:0]
	cleanPatterns := make([]string, 0, len(c.FixedReplyPatterns))
	for _, raw := range c.FixedReplyPatterns {
		pat := strings.TrimSpace(raw)
		if pat == "" || legacyPatterns[pat] {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return fmt.Errorf("完整性检测固定回复正则无效: %w", err)
		}
		cleanPatterns = append(cleanPatterns, pat)
		c.fixedReplyRes = append(c.fixedReplyRes, re)
	}
	if len(cleanPatterns) > 50 {
		return fmt.Errorf("完整性检测固定回复规则不能超过 50 条")
	}
	c.FixedReplyPatterns = cleanPatterns
	seen := map[string]bool{}
	ids := make([]string, 0, len(c.PromptIDs))
	for _, raw := range c.PromptIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 && enabled {
		ids = []string{defaultIntegrityPromptID}
	}
	if len(ids) > 20 {
		return fmt.Errorf("完整性检测提示词不能超过 20 个")
	}
	c.PromptIDs = ids
	return nil
}

type integritySample struct {
	res      httpResult
	parsed   geminiResult
	caseID   string
	caseName string
	usage    usageInfo
	text     string
}

func (r *modelRun) runIntegrity() {
	if r.protocolName != model.ProtocolGemini {
		r.add(CheckReport{
			ID: "IN0", Group: GroupIntegrity, Name: "输入/响应完整性（仅 Gemini）",
			Status: StatusNA, Weight: WeightSoft, Evidence: "当前目标不是 Gemini 协议，跳过完整性检测",
		})
		return
	}
	var samples []integritySample
	r.integrityFileData(&samples)
	promptResults, tokenCheck := r.integrityPromptChecks(&samples)
	ptStatus, ptEvidence, ptCaseID := r.integrityPassthrough(promptResults, &samples)
	status := mergeCheckStatus(tokenCheck.Status, ptStatus)
	evidenceParts := []string{}
	if tokenCheck.Evidence != "" {
		evidenceParts = append(evidenceParts, "Token 对账："+tokenCheck.Evidence)
	}
	if ptEvidence != "" {
		evidenceParts = append(evidenceParts, "透传与固定回复："+ptEvidence)
	}
	caseID := tokenCheck.CaseID
	if tokenCheck.Status != StatusFail && ptStatus == StatusFail && ptCaseID != "" {
		caseID = ptCaseID
	}
	if caseID == "" {
		caseID = ptCaseID
	}
	r.add(CheckReport{
		ID: "IN2", Group: GroupIntegrity, Name: "提示词透传与 Token 对账（提示词库 / 校准基准）",
		Status: status, Weight: WeightHard,
		Evidence: truncateText(strings.Join(evidenceParts, "；"), 3200), CaseID: caseID,
	})
	r.integrityLongContext(&samples)
	r.integrityEmpty200(samples)
}

// ---------- IN1: invalid gs:// fileData ----------

func (r *modelRun) integrityFileData(samples *[]integritySample) {
	cfg := &r.cfg.Integrity
	failCount, passCount, warnCount := 0, 0, 0
	firstFailCase := ""
	var details []string
	for i := 0; i < cfg.FileSamples; i++ {
		uri := strings.TrimSpace(cfg.FileURI)
		if uri == "" {
			uri = "gs://apiunit-nonexistent-" + randomHex(10) + "/nonexistent.jpg"
		} else {
			uri = strings.ReplaceAll(uri, "{nonce}", randomHex(10))
		}
		body := geminiBody(r.job.model, []any{map[string]any{
			"role": "user",
			"parts": []any{
				map[string]any{"fileData": map[string]any{"mimeType": "image/jpeg", "fileUri": uri}},
				map[string]any{"text": "Describe this image."},
			},
		}}, RequestConfig{MaxTokens: cfg.MaxOutputTokens})
		caseID := fmt.Sprintf("integrity.gs.%d", i+1)
		caseName := fmt.Sprintf("完整性：非法 fileData #%d", i+1)
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
		parsed := parseGemini(res.Body)
		sample := integritySample{res: res, parsed: parsed, caseID: caseID, caseName: caseName, usage: parsed.Usage, text: parsed.Text}
		*samples = append(*samples, sample)

		status, evidence := classifyFileDataSample(res, parsed)
		switch status {
		case StatusFail:
			failCount++
			if firstFailCase == "" {
				firstFailCase = caseID
			}
		case StatusPass:
			passCount++
		default:
			warnCount++
		}
		details = append(details, fmt.Sprintf("#%d %s", i+1, evidence))
		r.recordIntegrityItem(res, parsed, caseID, caseName, parsed.Text, CheckReport{
			ID: "IN1", Group: GroupIntegrity, Name: "非法 gs:// fileData 应返回错误",
			Status: status, Weight: WeightHard, Evidence: evidence, CaseID: caseID,
		})
	}
	status := StatusWarn
	evidence := strings.Join(details, "；")
	if failCount > 0 {
		status = StatusFail
	} else if passCount > 0 && warnCount == 0 {
		status = StatusPass
	} else if passCount > 0 {
		status = StatusWarn
	}
	if len(evidence) == 0 {
		evidence = "未执行"
	}
	caseID := firstFailCase
	if caseID == "" {
		caseID = "integrity.gs.1"
	}
	r.add(CheckReport{
		ID: "IN1", Group: GroupIntegrity, Name: "非法 gs:// fileData 应返回错误",
		Status: status, Weight: WeightHard, Evidence: truncateText(evidence, 1200), CaseID: caseID,
	})
}

func classifyFileDataSample(res httpResult, parsed geminiResult) (string, string) {
	if res.Err != nil {
		return StatusWarn, "网络错误: " + res.Err.Error()
	}
	if res.statusOK() {
		modalities := geminiPromptModalities(res.Body)
		if modalities != "" {
			modalities = "，promptTokensDetails[" + modalities + "]"
		}
		order := jsonTopLevelKeyOrder(res.Body)
		if order != "" {
			order = "，字段顺序[" + order + "]"
		}
		text := strings.TrimSpace(parsed.Text)
		if len([]rune(text)) > 80 {
			text = string([]rune(text)[:80]) + "…"
		}
		return StatusFail, fmt.Sprintf("HTTP %d 返回成功（虚构 gs 地址未被拒绝），text=%q%s%s", res.Status, text, modalities, order)
	}
	if res.Status == 401 || res.Status == 403 || res.Status == 429 || res.Status == 404 || res.Status >= 500 {
		return StatusWarn, fmt.Sprintf("HTTP %d（非预期的参数校验错误）", res.Status)
	}
	if res.Status >= 400 && res.Status < 500 {
		return StatusPass, fmt.Sprintf("HTTP %d 按预期拒绝", res.Status)
	}
	return StatusWarn, fmt.Sprintf("HTTP %d", res.Status)
}

func geminiPromptModalities(raw []byte) string {
	var v struct {
		UsageMetadata struct {
			PromptTokensDetails []struct {
				Modality   string `json:"modality"`
				TokenCount int    `json:"tokenCount"`
			} `json:"promptTokensDetails"`
			PromptTokensDetailsAlt []struct {
				Modality   string `json:"modality"`
				TokenCount int    `json:"token_count"`
			} `json:"prompt_tokens_details"`
		} `json:"usageMetadata"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	parts := make([]string, 0, 4)
	for _, d := range v.UsageMetadata.PromptTokensDetails {
		if d.Modality != "" || d.TokenCount > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", d.Modality, d.TokenCount))
		}
	}
	for _, d := range v.UsageMetadata.PromptTokensDetailsAlt {
		if d.Modality != "" || d.TokenCount > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", d.Modality, d.TokenCount))
		}
	}
	return strings.Join(parts, " ")
}

func jsonTopLevelKeyOrder(raw []byte) string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ""
	}
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			break
		}
		if ks, ok := k.(string); ok {
			keys = append(keys, ks)
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			break
		}
	}
	return strings.Join(keys, ",")
}

// ---------- IN2: prompt passthrough, fixed reply and token reconciliation ----------

func mergeCheckStatus(a, b string) string {
	if a == StatusFail || b == StatusFail {
		return StatusFail
	}
	if a == StatusWarn || b == StatusWarn {
		return StatusWarn
	}
	if a == StatusPass || b == StatusPass {
		return StatusPass
	}
	return StatusNA
}

type integrityPromptResult struct {
	prompt     model.Prompt
	res        httpResult
	parsed     geminiResult
	status     string
	evidence   string
	caseID     string
	normText   string
	text       string
	baseline   string
	upstream   int
	tokenCheck string
}

func (r *modelRun) integrityPromptChecks(samples *[]integritySample) ([]integrityPromptResult, CheckReport) {
	results := make([]integrityPromptResult, 0, len(r.integrityPrompts))
	for _, p := range r.integrityPrompts {
		body := geminiBody(r.job.model, []any{map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": p.Content}},
		}}, RequestConfig{MaxTokens: r.cfg.Integrity.MaxOutputTokens})
		caseID := "integrity.prompt." + p.ID
		caseName := "完整性：提示词 Token 对账 · " + p.Name
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
		parsed := parseGemini(res.Body)
		baseline, baselinePath, hasBaseline := r.resolveIntegrityBaseline(p)
		result := integrityPromptResult{
			prompt: p, res: res, parsed: parsed, caseID: caseID,
			text: parsed.Text, normText: normalizeReply(parsed.Text),
			baseline: baselinePath, upstream: parsed.Usage.Prompt,
		}
		*samples = append(*samples, integritySample{
			res: res, parsed: parsed, caseID: caseID, caseName: caseName,
			usage: parsed.Usage, text: parsed.Text,
		})
		result.tokenCheck, result.status, result.evidence = r.comparePromptTokens(result, baseline, hasBaseline)
		status := result.status
		if result.tokenCheck != "missing_baseline" && (status == "" || status == StatusNA) {
			status = StatusWarn
		}
		result.status = status
		evidence := result.evidence
		results = append(results, result)

		checkStatus := status
		checkEvidence := evidence
		if res.Err != nil && !strings.Contains(checkEvidence, "网络错误") {
			checkEvidence += "；网络错误: " + res.Err.Error()
		} else if res.Err == nil && !res.statusOK() && !strings.Contains(checkEvidence, fmt.Sprintf("HTTP %d", res.Status)) {
			checkEvidence += fmt.Sprintf("；HTTP %d：%s", res.Status, truncateText(strings.TrimSpace(string(res.Body)), 240))
		}
		r.recordIntegrityItem(res, parsed, caseID, caseName, parsed.Text, CheckReport{
			ID: "IN2", Group: GroupIntegrity, Name: "提示词 Token 对账",
			Status: checkStatus, Weight: WeightSoft, Evidence: truncateText(checkEvidence, 1200), CaseID: caseID,
		})
	}

	// 汇总 IN2。未维护校准基准的提示词记为 NA 并跳过，不计入告警/失败。
	hasFail, hasPass, hasWarn := false, false, false
	var parts []string
	for _, p := range results {
		parts = append(parts, p.evidence)
		switch p.status {
		case StatusFail:
			hasFail = true
		case StatusPass:
			hasPass = true
		case StatusNA:
		default:
			hasWarn = true
		}
	}
	status := StatusNA
	evidence := strings.Join(parts, "；")
	if len(results) == 0 {
		evidence = "未配置提示词库提示词"
	}
	if hasFail {
		status = StatusFail
	} else if hasPass && !hasWarn {
		status = StatusPass
	} else if hasPass {
		status = StatusWarn
	} else if hasWarn {
		status = StatusWarn
	}
	caseID := ""
	for _, p := range results {
		if p.status == StatusFail {
			caseID = p.caseID
			break
		}
	}
	if caseID == "" && len(results) > 0 {
		caseID = results[0].caseID
	}
	if caseID == "" {
		caseID = "integrity.prompt.1"
	}
	return results, CheckReport{
		ID: "IN2", Group: GroupIntegrity, Name: "提示词 Token 对账（提示词库 / 校准基准）",
		Status: status, Weight: WeightHard, Evidence: truncateText(evidence, 2000), CaseID: caseID,
	}
}

func (r *modelRun) resolveIntegrityBaseline(p model.Prompt) (int, string, bool) {
	if r.store == nil {
		return 0, "", false
	}
	tax := tokenmeta.Load(r.store)
	if n, path, ok := tokenmeta.ResolveForModelWithTaxonomy(p, r.job.target.TokenFamily, r.job.model, tax); ok && n > 0 {
		return n, path, true
	}
	return 0, "", false
}

func (r *modelRun) comparePromptTokens(result integrityPromptResult, baseline int, hasBaseline bool) (check string, status string, evidence string) {
	threshold := r.cfg.Integrity.AnomalyThresholdPct
	baseText := fmt.Sprintf("%s：上游 promptTokenCount=%d", result.prompt.Name, result.upstream)
	if order := jsonTopLevelKeyOrder(result.res.Body); order != "" {
		baseText += fmt.Sprintf("，字段顺序[%s]", order)
	}
	if result.res.Err != nil {
		return "error", StatusNA, baseText + "，请求网络错误: " + result.res.Err.Error()
	}
	if !result.res.statusOK() {
		return "error", StatusNA, fmt.Sprintf("%s：HTTP %d，未取得可比较响应", result.prompt.Name, result.res.Status)
	}
	if !result.parsed.Usage.Reported || result.upstream <= 0 {
		return "missing_usage", StatusNA, baseText + "（响应未上报可用 prompt usage）"
	}
	if !hasBaseline || baseline <= 0 {
		return "missing_baseline", StatusNA, baseText + "（未维护手工校准基准，已跳过对账）"
	}
	delta := float64(result.upstream-baseline) / float64(baseline) * 100
	abs := math.Abs(delta)
	source := "manual"
	if result.baseline != "" {
		source = fmt.Sprintf("manual(%s)", result.baseline)
	}
	if abs > threshold {
		direction := "多计"
		if delta < 0 {
			direction = "少计"
		}
		return "fail", StatusFail, fmt.Sprintf("%s，校准基准=%d（%s），偏差=%.1f%%（%s，阈值 %.1f%%）", baseText, baseline, source, delta, direction, threshold)
	}
	return "pass", StatusPass, fmt.Sprintf("%s，校准基准=%d（%s），偏差=%.1f%%（阈值 %.1f%%）", baseText, baseline, source, delta, threshold)
}

func (r *modelRun) integrityPassthrough(results []integrityPromptResult, samples *[]integritySample) (string, string, string) {
	nonce := strings.ToUpper(randomHex(16))
	noncePrompt := "Reply with only this exact code and nothing else: " + nonce
	body := geminiBody(r.job.model, []any{map[string]any{
		"role":  "user",
		"parts": []any{map[string]any{"text": noncePrompt}},
	}}, RequestConfig{MaxTokens: r.cfg.Integrity.MaxOutputTokens})
	caseID := "integrity.nonce"
	caseName := "完整性：动态 nonce 回显"
	res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
	parsed := parseGemini(res.Body)
	*samples = append(*samples, integritySample{
		res: res, parsed: parsed, caseID: caseID, caseName: caseName,
		usage: parsed.Usage, text: parsed.Text,
	})
	nonceOK := strings.Contains(strings.ToUpper(parsed.Text), nonce)
	nonceStatus := StatusFail
	nonceEvidence := fmt.Sprintf("nonce=%s，回复=%q", nonce, truncateText(strings.TrimSpace(parsed.Text), 160))
	if res.Err != nil {
		nonceStatus = StatusWarn
		nonceEvidence = "网络错误: " + res.Err.Error()
	} else if !res.statusOK() {
		nonceStatus = StatusWarn
		nonceEvidence = fmt.Sprintf("HTTP %d：%s", res.Status, truncateText(strings.TrimSpace(string(res.Body)), 200))
	} else if nonceOK {
		nonceStatus = StatusPass
		nonceEvidence += "（命中）"
	}
	r.recordIntegrityItem(res, parsed, caseID, caseName, parsed.Text, CheckReport{
		ID: "IN2", Group: GroupIntegrity, Name: "提示词透传与固定回复检测",
		Status: nonceStatus, Weight: WeightSoft, Evidence: nonceEvidence, CaseID: caseID,
	})

	// 跨提示词固定回复检测：不同提示词归一化后完全一致。
	byText := map[string][]string{}
	for _, p := range results {
		if p.status == "" || p.res.Err != nil || !p.res.statusOK() {
			continue
		}
		if p.normText == "" {
			continue
		}
		byText[p.normText] = append(byText[p.normText], p.prompt.Name)
	}
	if res.statusOK() {
		norm := normalizeReply(parsed.Text)
		if norm != "" {
			byText[norm] = append(byText[norm], "nonce 探针")
		}
	}
	var dupParts []string
	for text, names := range byText {
		if len(names) > 1 {
			dupParts = append(dupParts, fmt.Sprintf("%s 返回相同内容 %q", strings.Join(names, "、"), truncateText(text, 120)))
		}
	}
	// 固定话术规则：使用配置中的正则列表（默认是通用问候话术），不写死单一文案。
	var fixedParts []string
	var replyPreviews []string
	for _, p := range results {
		if p.res.Err != nil || !p.res.statusOK() {
			continue
		}
		preview := truncateText(strings.TrimSpace(p.text), 80)
		if preview != "" {
			replyPreviews = append(replyPreviews, fmt.Sprintf("%s=%q", p.prompt.Name, preview))
		}
		if pat := r.matchFixedReply(p.text); pat != "" {
			fixedParts = append(fixedParts, fmt.Sprintf("%s 命中固定话术规则 /%s/：%q", p.prompt.Name, pat, preview))
		}
	}
	if res.statusOK() {
		preview := truncateText(strings.TrimSpace(parsed.Text), 80)
		if preview != "" {
			replyPreviews = append(replyPreviews, fmt.Sprintf("nonce 探针=%q", preview))
		}
		if pat := r.matchFixedReply(parsed.Text); pat != "" {
			fixedParts = append(fixedParts, fmt.Sprintf("nonce 探针命中固定话术规则 /%s/：%q", pat, preview))
		}
	}

	status := StatusWarn
	var evidenceParts []string
	evidenceParts = append(evidenceParts, "nonce: "+nonceEvidence)
	if len(results) == 0 {
		evidenceParts = append(evidenceParts, "未配置提示词库提示词")
	}
	if len(replyPreviews) > 0 {
		evidenceParts = append(evidenceParts, "回复预览: "+strings.Join(replyPreviews, "；"))
	}
	if len(fixedParts) > 0 {
		status = StatusFail
		evidenceParts = append(evidenceParts, "固定话术: "+strings.Join(fixedParts, "；"))
	} else if len(dupParts) > 0 {
		status = StatusFail
		evidenceParts = append(evidenceParts, "跨提示词相同回复: "+strings.Join(dupParts, "；"))
	} else if nonceStatus == StatusPass {
		status = StatusPass
		evidenceParts = append(evidenceParts, "未命中固定话术规则，不同提示词未出现相同固定回复")
	} else if nonceStatus == StatusFail {
		status = StatusFail
		evidenceParts = append(evidenceParts, "动态 nonce 未回显，提示词可能未透传或被固定回复替换")
	}
	return status, strings.Join(evidenceParts, "；"), caseID
}

func normalizeReply(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

func (r *modelRun) matchFixedReply(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	for i, re := range r.cfg.Integrity.fixedReplyRes {
		if re.MatchString(trimmed) {
			if i < len(r.cfg.Integrity.FixedReplyPatterns) {
				return r.cfg.Integrity.FixedReplyPatterns[i]
			}
			return re.String()
		}
	}
	return ""
}

// ---------- IN5 / IN6: long-context thinking and signature heuristic ----------

type integrityThoughtObservation struct {
	caseID      string
	thoughtToks int
	thoughtText int
	maxSigLen   int
	signatures  int
	promptToks  int
}

func (r *modelRun) integrityLongContext(samples *[]integritySample) {
	cfg := &r.cfg.Integrity
	if !geminiSupportsThinking(r.job.model) {
		r.add(CheckReport{
			ID: "IN5", Group: GroupIntegrity, Name: "长上下文思考未被剥离",
			Status: StatusNA, Weight: WeightSoft, Evidence: "当前模型未声称 thinking 能力",
		})
		r.add(CheckReport{
			ID: "IN6", Group: GroupIntegrity, Name: "thoughtSignature 比例合理",
			Status: StatusNA, Weight: WeightSoft, Evidence: "当前模型未声称 thinking 能力",
		})
		return
	}
	longPrompt := r.buildLongContextPrompt(cfg.LongContextTokens)
	body := geminiBody(r.job.model, []any{map[string]any{
		"role":  "user",
		"parts": []any{map[string]any{"text": longPrompt}},
	}}, RequestConfig{MaxTokens: cfg.MaxOutputTokens})
	if gen, ok := body["generationConfig"].(map[string]any); ok {
		gen["thinkingConfig"] = map[string]any{"includeThoughts": true}
	} else {
		body["generationConfig"] = map[string]any{"thinkingConfig": map[string]any{"includeThoughts": true}}
	}
	successCount, zeroCount, shortCount := 0, 0, 0
	minExpectedPrompt := float64(cfg.LongContextTokens) * (1 - cfg.AnomalyThresholdPct/100)
	var obs []integrityThoughtObservation
	var evidenceParts []string
	for i := 0; i < cfg.ThinkingSamples; i++ {
		caseID := fmt.Sprintf("integrity.long.%d", i+1)
		caseName := fmt.Sprintf("完整性：长上下文思考 #%d", i+1)
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
		parsed := parseGemini(res.Body)
		*samples = append(*samples, integritySample{
			res: res, parsed: parsed, caseID: caseID, caseName: caseName,
			usage: parsed.Usage, text: parsed.Text,
		})
		thoughtText, sigLens := geminiThoughtDetails(res.Body)
		maxSig := 0
		for _, n := range sigLens {
			if n > maxSig {
				maxSig = n
			}
		}
		sampleOK := res.Err == nil && res.statusOK() && parsed.Usage.Reported
		sampleStatus := StatusPass
		sampleEvidence := fmt.Sprintf("HTTP %d prompt=%d thoughts=%d thoughtParts=%d sigs=%d", res.Status, parsed.Usage.Prompt, parsed.Usage.Reasoning, parsed.ThoughtParts, len(parsed.ThoughtSignatures))
		if res.Err != nil || !res.statusOK() {
			sampleStatus = StatusWarn
			sampleEvidence = fmt.Sprintf("请求失败: HTTP %d", res.Status)
			if res.Err != nil {
				sampleEvidence = "网络错误: " + res.Err.Error()
			}
		} else if sampleOK && parsed.Usage.Prompt > 0 && float64(parsed.Usage.Prompt) < minExpectedPrompt {
			shortCount++
			sampleStatus = StatusWarn
			sampleEvidence += fmt.Sprintf("（输入 %d 明显低于目标 %d，可能被截断）", parsed.Usage.Prompt, cfg.LongContextTokens)
		} else if sampleOK && parsed.Usage.Prompt >= cfg.LongContextTokens && parsed.Usage.Reasoning == 0 {
			zeroCount++
			sampleStatus = StatusWarn
			sampleEvidence += "（零思考）"
		}
		if sampleOK && parsed.Usage.Reasoning > 0 && maxSig > 0 {
			obs = append(obs, integrityThoughtObservation{
				caseID: caseID, thoughtToks: parsed.Usage.Reasoning,
				thoughtText: len([]rune(thoughtText)), maxSigLen: maxSig,
				signatures: len(parsed.ThoughtSignatures), promptToks: parsed.Usage.Prompt,
			})
		}
		if sampleOK {
			successCount++
		}
		evidenceParts = append(evidenceParts, sampleEvidence)
		r.recordIntegrityItem(res, parsed, caseID, caseName, parsed.Text, CheckReport{
			ID: "IN5", Group: GroupIntegrity, Name: "长上下文思考未被剥离",
			Status: sampleStatus, Weight: WeightCapability, Evidence: sampleEvidence, CaseID: caseID,
		})
	}

	status := StatusWarn
	evidence := strings.Join(evidenceParts, "；")
	if successCount == 0 {
		status = StatusNA
		evidence = "没有取得可用于判断的成功响应；" + evidence
	} else if shortCount > 0 {
		status = StatusFail
		evidence = fmt.Sprintf("%d/%d 次长上下文输入明显低于目标 %d tokens（容差 %.1f%%），疑似被网关截断；%s",
			shortCount, successCount, cfg.LongContextTokens, cfg.AnomalyThresholdPct, evidence)
	} else if zeroCount == 0 {
		status = StatusPass
	} else {
		rate := float64(zeroCount) / float64(successCount) * 100
		if rate > cfg.AnomalyThresholdPct {
			status = StatusFail
		}
		evidence = fmt.Sprintf("%d/%d 次长上下文请求出现零思考（%.1f%%，阈值 %.1f%%）；%s",
			zeroCount, successCount, rate, cfg.AnomalyThresholdPct, evidence)
	}
	caseID := "integrity.long.1"
	if len(obs) > 0 {
		caseID = obs[0].caseID
	}
	r.add(CheckReport{
		ID: "IN5", Group: GroupIntegrity, Name: "长上下文思考未被剥离",
		Status: status, Weight: WeightCapability, Evidence: truncateText(evidence, 1600), CaseID: caseID,
	})

	// IN6: signature ratio heuristic, warning only.
	limit := 0.0
	if cfg.SignatureCharsPerThoughtToken != nil {
		limit = *cfg.SignatureCharsPerThoughtToken
	}
	if limit <= 0 {
		r.add(CheckReport{
			ID: "IN6", Group: GroupIntegrity, Name: "thoughtSignature 比例合理",
			Status: StatusNA, Weight: WeightSoft, Evidence: "签名比例启发式已关闭",
		})
		return
	}
	if len(obs) == 0 {
		r.add(CheckReport{
			ID: "IN6", Group: GroupIntegrity, Name: "thoughtSignature 比例合理",
			Status: StatusNA, Weight: WeightSoft, Evidence: "未观察到带 thoughtSignature 的思考响应",
		})
		return
	}
	warnCount := 0
	var obsParts []string
	for _, o := range obs {
		if o.thoughtToks <= 0 || o.maxSigLen <= 0 {
			continue
		}
		ratio := float64(o.maxSigLen) / float64(o.thoughtToks)
		obsParts = append(obsParts, fmt.Sprintf("sig_len=%d thoughts=%d ⇄%.1f 字符/token thoughtChars=%d", o.maxSigLen, o.thoughtToks, ratio, o.thoughtText))
		if ratio > limit {
			warnCount++
		}
	}
	if len(obsParts) == 0 {
		r.add(CheckReport{
			ID: "IN6", Group: GroupIntegrity, Name: "thoughtSignature 比例合理",
			Status: StatusNA, Weight: WeightSoft, Evidence: "未取得可计算的签名与思考 Token",
		})
		return
	}
	st := StatusPass
	if warnCount > 0 {
		st = StatusWarn
	}
	r.add(CheckReport{
		ID: "IN6", Group: GroupIntegrity, Name: "thoughtSignature 比例合理",
		Status: st, Weight: WeightSoft,
		Evidence: truncateText(fmt.Sprintf("阈值 %.1f 字符/思考 token，超过 %d/%d 次；%s", limit, warnCount, len(obs), strings.Join(obsParts, "；")), 1600),
		CaseID:   obs[0].caseID,
	})
}

func (r *modelRun) buildLongContextPrompt(targetTokens int) string {
	const base = "Enterprise architecture guidance covers distributed tracing, idempotent API design, circuit breakers, exponential backoff, zero-downtime migrations, observability metrics, and cache routing considerations. "
	header := "The following numbered sections contain deterministic reference material for long-context evaluation. Read them and answer the question at the end.\n\n"
	footer := "\n\nQuestion: Based on the reference material above, identify the main operational risks in at most 3 short sentences and give one mitigation."
	perRepeat := 0
	if counter := r.sess.Counter(); counter != nil {
		perRepeat = counter.CountText(r.job.model, base, tokens.StrategyAuto).Tokens
	}
	if perRepeat <= 0 {
		perRepeat = 30
	}
	target := targetTokens
	if target < 1 {
		target = 1
	}
	repeats := (target + perRepeat - 1) / perRepeat
	if repeats < 1 {
		repeats = 1
	}
	if repeats > 5000 {
		repeats = 5000
	}
	var b strings.Builder
	b.WriteString(header)
	for i := 1; i <= repeats; i++ {
		fmt.Fprintf(&b, "[Section %04d] %s\n", i, base)
	}
	b.WriteString(footer)
	return b.String()
}

func geminiThoughtDetails(raw []byte) (thoughtText string, signatureLens []int) {
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text             string `json:"text"`
					Thought          bool   `json:"thought"`
					ThoughtSignature string `json:"thoughtSignature"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return "", nil
	}
	var b strings.Builder
	for _, c := range resp.Candidates {
		for _, p := range c.Content.Parts {
			if p.Thought && p.Text != "" {
				b.WriteString(p.Text)
			}
			if p.ThoughtSignature != "" {
				signatureLens = append(signatureLens, len(p.ThoughtSignature))
			}
		}
	}
	return b.String(), signatureLens
}

// ---------- IN4: empty HTTP 200 ----------

func (r *modelRun) integrityEmpty200(samples []integritySample) {
	if len(samples) == 0 {
		r.add(CheckReport{
			ID: "IN4", Group: GroupIntegrity, Name: "无空包 200 响应",
			Status: StatusNA, Weight: WeightHard, Evidence: "没有完整性探测样本",
		})
		return
	}
	emptyCount := 0
	var emptyParts []string
	firstCase := ""
	for _, s := range samples {
		if !isEmpty200Sample(s) {
			continue
		}
		emptyCount++
		if firstCase == "" {
			firstCase = s.caseID
		}
		emptyParts = append(emptyParts, fmt.Sprintf("%s HTTP %d latency=%.0fms prompt=%d completion=%d", s.caseID, s.res.Status, s.res.LatencyMs, s.usage.Prompt, s.usage.Completion))
	}
	status := StatusPass
	evidence := fmt.Sprintf("%d 个完整性探测样本均非空包 200", len(samples))
	if emptyCount > 0 {
		status = StatusFail
		evidence = fmt.Sprintf("%d/%d 个样本出现空包 200：%s", emptyCount, len(samples), strings.Join(emptyParts, "；"))
	}
	if firstCase == "" {
		firstCase = samples[0].caseID
	}
	r.add(CheckReport{
		ID: "IN4", Group: GroupIntegrity, Name: "无空包 200 响应",
		Status: status, Weight: WeightHard, Evidence: truncateText(evidence, 1600), CaseID: firstCase,
	})
}

func isEmpty200Sample(s integritySample) bool {
	if s.res.Err != nil || s.res.Status < 200 || s.res.Status >= 300 {
		return false
	}
	if strings.TrimSpace(s.parsed.Text) != "" || len(s.parsed.FunctionCalls) > 0 ||
		len(s.parsed.ExecutableCode) > 0 || len(s.parsed.CodeExecutionResults) > 0 {
		return false
	}
	u := s.parsed.Usage
	if !u.Reported {
		return true
	}
	return u.Prompt == 0 && u.Completion == 0 && u.Reasoning == 0 && u.Cached == 0
}

// recordIntegrityItem 记录完整性探测的请求/响应，避免覆盖主流程的 last*
// 状态（身份、一致性等检查可能依赖它们）。
func (r *modelRun) recordIntegrityItem(res httpResult, parsed geminiResult, caseID, caseName, output string, check CheckReport) model.Item {
	savedModel := r.lastModel
	savedID := r.lastID
	savedFinish := r.lastFinish
	savedText := r.lastText
	savedUsage := r.lastUsage
	savedThoughtSigs := r.lastThoughtSigs
	savedThoughtParts := r.lastThoughtParts
	savedCaseID := r.lastCaseID

	r.lastModel = parsed.ModelVersion
	r.lastID = parsed.ResponseID
	r.lastFinish = parsed.FinishReason
	r.lastText = parsed.Text
	if parsed.Usage.Reported {
		r.lastUsage = parsed.Usage
	} else {
		r.lastUsage = usageInfo{}
	}
	r.lastThoughtSigs = parsed.ThoughtSignatures
	r.lastThoughtParts = parsed.ThoughtParts
	if check.Group == "" {
		check.Group = GroupIntegrity
	}
	if check.GroupName == "" {
		check.GroupName = groupName(check.Group)
	}
	if check.CaseID == "" {
		check.CaseID = caseID
	}
	if check.Weight == "" {
		check.Weight = WeightSoft
	}
	it := r.record(res, caseID, caseName, GroupIntegrity, output, check)

	r.lastModel = savedModel
	r.lastID = savedID
	r.lastFinish = savedFinish
	r.lastText = savedText
	r.lastUsage = savedUsage
	r.lastThoughtSigs = savedThoughtSigs
	r.lastThoughtParts = savedThoughtParts
	r.lastCaseID = savedCaseID
	return it
}
