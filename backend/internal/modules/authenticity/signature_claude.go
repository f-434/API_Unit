package authenticity

import (
	"fmt"
	"strings"

	"apiunit/internal/model"
)

// runClaudeSignature 校验 Claude 是否真的对 thinking block 的 signature
// 做验证，逻辑与 Gemini 思签重放一致：
//  1. 用需要推理的提示词让模型产生 thinking 块（含 signature）并调用
//     check_flight 拿到 tool_use；
//  2. 真实 thinking/signature 连同 tool_result 回放，要求 200 且使用工具结果；
//  3. 篡改 signature 回放，真实 Claude 应返回 400，忽略签名的中转通常仍返回 200。
func (r *modelRun) runClaudeSignature() {
	prompt := claudeSignatureRound1Prompt(r.challenge.Nonce)
	round1 := r.claudeSignatureRound1(prompt)
	res, parsed, prompt, thinkingMode, fallback := round1.res, round1.parsed, round1.prompt, round1.mode, round1.fallback
	r.observe(res)
	r.captureClaude(parsed, "sig.claude.turn1")

	tool, args, funcOK := claudeSignatureToolCall(parsed)
	sig := claudeThinkingSignature(parsed.Content)
	sigEvidence := fmt.Sprintf("signature_len=%d", len(sig))
	if fallback != "" {
		sigEvidence += "；" + fallback
	}
	sg3Reason := "thinking 块携带 signature"
	if strings.TrimSpace(sig) == "" {
		sg3Reason = "未返回 thinking 签名（模型可能不支持或中转剥离）"
	}
	sg3 := CheckReport{
		ID: "SG3", Group: GroupSignature, Name: "thinking 块携带 signature",
		Status: StatusPass, Weight: WeightCapability, Evidence: sigEvidence, Reason: sg3Reason, CaseID: "sig.claude.turn1",
	}
	if strings.TrimSpace(sig) == "" {
		// 模型不支持 thinking 或中转剥离签名时记 N/A，不判失败。
		sg3.Status = StatusNA
		sg3.Evidence = sg3Reason
	}
	sg3b := CheckReport{
		ID: "SG3b", Group: GroupSignature, Name: "thinking signature 格式合理",
		Status: StatusNA, Weight: WeightMetadata,
		Evidence: "无 signature", Reason: "未返回 thinking 签名，跳过格式校验", CaseID: "sig.claude.turn1",
	}
	if strings.TrimSpace(sig) != "" {
		sg3b.Status = signatureFormatStatus(sig)
		sg3b.Evidence = fmt.Sprintf("signature_len=%d", len(sig))
		sg3b.Reason = "签名格式合理（仅含合法 base64 字符且长度充足）"
		if sg3b.Status == StatusWarn {
			sg3b.Reason = "签名格式异常（长度过短或包含非法字符）"
		}
	}
	fallbackNote := ""
	if fallback != "" {
		fallbackNote = "；" + fallback
	}
	sg1Reason := fmt.Sprintf("第 1 轮请求成功（HTTP %d）%s", res.Status, fallbackNote)
	sg1Status := boolStatus(res.Err == nil && res.statusOK(), "第 1 轮请求失败", sg1Reason)
	if res.Err != nil {
		sg1Reason = "第 1 轮网络错误：" + res.Err.Error() + fallbackNote
	} else if !res.statusOK() {
		sg1Reason = fmt.Sprintf("第 1 轮请求失败（HTTP %d）%s", res.Status, fallbackNote)
	}
	sg2Reason := "模型调用了 check_flight(flight=AA100)"
	if !funcOK {
		sg2Reason = fmt.Sprintf("模型未产生 check_flight(AA100) 调用：name=%q args=%v", tool.Name, args)
	}
	checks := []CheckReport{
		{
			ID: "SG1", Group: GroupSignature, Name: "签名探针第 1 轮请求成功",
			Status: sg1Status, Weight: WeightHard, Evidence: httpEvidence(res) + fallbackNote, Reason: sg1Reason,
			CaseID: "sig.claude.turn1", DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "SG2", Group: GroupSignature, Name: "实际产生 check_flight(AA100) 调用",
			Status: boolStatus(funcOK, "未产生 check_flight(AA100) 调用", "check_flight(AA100)"),
			Weight: WeightCapability, Evidence: fmt.Sprintf("name=%q args=%v", tool.Name, args) + fallbackNote,
			Reason: sg2Reason, CaseID: "sig.claude.turn1",
		},
		sg3, sg3b,
	}
	if signatureUnsupported(res) {
		unsupported := "上游声明不支持 thinking / 工具调用: " + truncateText(strings.TrimSpace(string(res.Body)), 240)
		for i := range checks {
			checks[i].Status = StatusNA
			checks[i].Evidence = unsupported
			checks[i].Reason = unsupported
			checks[i].BlockedBy = ""
		}
		r.add(checks...)
		r.add(blockedValidReplayChecks("", "SG1", unsupported)...)
		r.add(blockedTamperReplayChecks(model.ProtocolClaude, "", "SG1", unsupported)...)
		r.record(res, "sig.claude.turn1", "思维签名：Claude 上游不支持", GroupSignature, "", checks...)
		return
	}
	if res.Err != nil || !res.statusOK() {
		reason := fmt.Sprintf("第 1 轮请求失败（%s），未取得可用响应，签名流程未执行", signatureReplayFailureKind(res))
		checks = blockedAfterTurn1Failure(checks, reason)
		r.add(checks...)
		r.add(blockedValidReplayChecks("", "SG1", reason)...)
		r.add(blockedTamperReplayChecks(model.ProtocolClaude, "", "SG1", reason)...)
		r.record(res, "sig.claude.turn1", "思维签名：Claude 第 1 轮", GroupSignature, "", checks...)
		return
	}
	r.add(checks...)
	r.record(res, "sig.claude.turn1", "思维签名：Claude 第 1 轮工具调用", GroupSignature, "", checks...)

	if !funcOK || strings.TrimSpace(sig) == "" {
		blocker := "SG2"
		reason := ""
		switch {
		case !funcOK && strings.TrimSpace(sig) == "":
			reason = "未产生 check_flight 工具调用且未返回 thinking 签名，无法执行签名回放"
		case !funcOK:
			reason = "已取得 thinking 签名但未产生 check_flight 工具调用，无法执行签名回放"
		default:
			blocker = "SG3"
			reason = "check_flight 工具调用成功但未返回 thinking 签名，无法执行签名回放"
		}
		r.add(blockedValidReplayChecks("", blocker, reason)...)
		r.add(blockedTamperReplayChecks(model.ProtocolClaude, "", blocker, reason)...)
		return
	}

	want := newSignatureToolResult()
	rawResult := want.rawJSON()
	assistant := cloneJSON(parsed.Content)
	// 真实 signature 回放（通道路由/瞬时错误有限重试）。
	var validRes httpResult
	var replayNotes []string
	for i := 0; i < 3; i++ {
		validRes = r.claudeSignatureReplay(prompt, assistant, tool, rawResult, thinkingMode)
		if !signatureValidReplayRetryable(validRes) {
			break
		}
		replayNotes = append(replayNotes, fmt.Sprintf("第 %d 次回放失败（%s）：%s",
			i+1, signatureReplayFailureKind(validRes), summarizeReplayError(validRes)))
	}
	replayNote := signatureReplayRetryNote(replayNotes)
	r.observe(validRes)
	r.captureClaude(parseClaude(validRes.Body), "sig.claude.turn2.valid")
	validChecks := evaluateValidReplay(validRes, r.lastText, "sig.claude.turn2.valid", want, replayNote)
	r.add(validChecks...)
	r.record(validRes, "sig.claude.turn2.valid", "思维签名：Claude 真实 signature 回放", GroupSignature, r.lastText, validChecks...)
	if validRes.Err != nil || !validRes.statusOK() {
		reason := fmt.Sprintf("真实签名回放未成功（%s），无法判断签名是否被校验，未执行篡改回放",
			signatureReplayFailureKind(validRes))
		if replayNote != "" {
			reason += "；" + replayNote
		}
		r.add(blockedTamperReplayChecks(model.ProtocolClaude, "", "SG4", reason)...)
		return
	}

	// 篡改 signature 回放。
	tampered := cloneJSON(parsed.Content)
	for _, item := range tampered {
		block, ok := item.(map[string]any)
		if !ok || getString(block, "type") != "thinking" {
			continue
		}
		if old := strings.TrimSpace(getString(block, "signature")); old != "" {
			block["signature"] = tamperOpaqueSignature(old)
		}
	}
	var tamperRes httpResult
	var tamperNotes []string
	for i := 0; i < 2; i++ {
		tamperRes = r.claudeSignatureReplay(prompt, tampered, tool, rawResult, thinkingMode)
		if !signatureTamperRetryable(tamperRes) {
			break
		}
		tamperNotes = append(tamperNotes, fmt.Sprintf("第 %d 次篡改回放失败（%s）：%s",
			i+1, signatureReplayFailureKind(tamperRes), summarizeReplayError(tamperRes)))
	}
	tamperNote := signatureReplayRetryNote(tamperNotes)
	r.observe(tamperRes)
	r.captureClaude(parseClaude(tamperRes.Body), "sig.claude.turn2.tamper")
	tamperChecks := evaluateTamperedReplay(tamperRes, model.ProtocolClaude, "sig.claude.turn2.tamper", tamperNote)
	r.add(tamperChecks...)
	r.record(tamperRes, "sig.claude.turn2.tamper", "思维签名：Claude 伪造 signature 回放", GroupSignature, "", tamperChecks...)
}

type claudeSigRound1 struct {
	res      httpResult
	parsed   claudeResult
	prompt   string
	mode     string
	fallback string
}

// claudeSignatureRound1 尝试拿到 thinking signature + check_flight 调用。
// 注意不能强制 tool_choice：在思考模型上强制工具调用会被上游跳过 thinking
// （thinking_tokens=0）。这里用需要推理的提示词 + auto，并在未拿到签名时
// 尝试下一种 thinking 参数（adaptive <-> enabled budget）。
func (r *modelRun) claudeSignatureRound1(initialPrompt string) claudeSigRound1 {
	modes := claudeSignatureThinkingModes(r.job.model)
	prompt := initialPrompt
	fallback := ""
	var best *claudeSigRound1
	var last claudeSigRound1
	for _, mode := range modes {
		messages := []any{map[string]any{"role": "user", "content": prompt}}
		res := r.postWithRetry(r.ctx, r.endpoint, r.headers,
			claudeSignatureBody(r.job.model, messages, "auto", mode), r.timeout())
		parsed := parseClaude(res.Body)
		last = claudeSigRound1{res: res, parsed: parsed, prompt: prompt, mode: mode, fallback: fallback}
		if res.Err != nil || !res.statusOK() {
			if claudeSignatureParamRejected(res) {
				fallback = appendFallback(fallback, fmt.Sprintf("thinking 模式 %s 被拒绝，已回退", claudeSigModeLabel(mode)))
				last.fallback = fallback
				continue
			}
			if best != nil {
				b := *best
				b.fallback = appendFallback(b.fallback, fmt.Sprintf("模式 %s 请求失败，已沿用前一次成功响应", claudeSigModeLabel(mode)))
				return b
			}
			return last
		}

		_, _, funcOK := claudeSignatureToolCall(parsed)
		sig := claudeThinkingSignature(parsed.Content)
		if sig != "" && !funcOK {
			// 已拿到 thinking 但模型没调工具：用强化提示在同一模式下重试一次。
			strongPrompt := prompt + " 必须立即调用 check_flight 工具查询航班 AA100 的状态，不要直接回答。"
			res2 := r.postWithRetry(r.ctx, r.endpoint, r.headers,
				claudeSignatureBody(r.job.model, []any{map[string]any{"role": "user", "content": strongPrompt}}, "auto", mode), r.timeout())
			parsed2 := parseClaude(res2.Body)
			if res2.Err == nil && res2.statusOK() {
				res, parsed, prompt = res2, parsed2, strongPrompt
				fallback = appendFallback(fallback, "未产生工具调用，已用强化提示重试一次")
				_, _, funcOK = claudeSignatureToolCall(parsed)
				sig = claudeThinkingSignature(parsed.Content)
			}
		}
		candidate := claudeSigRound1{res: res, parsed: parsed, prompt: prompt, mode: mode, fallback: fallback}
		if best == nil || claudeRound1Score(candidate) > claudeRound1Score(*best) {
			c := candidate
			best = &c
		}
		if sig != "" && funcOK {
			return candidate
		}
		if sig == "" {
			fallback = appendFallback(fallback, fmt.Sprintf("模式 %s 未返回 thinking，已尝试下一模式", claudeSigModeLabel(mode)))
		}
	}
	if best != nil {
		return *best
	}
	return last
}

func claudeRound1Score(c claudeSigRound1) int {
	if c.res.Err != nil || !c.res.statusOK() {
		return -1
	}
	_, _, funcOK := claudeSignatureToolCall(c.parsed)
	sig := claudeThinkingSignature(c.parsed.Content) != ""
	score := 1
	if funcOK {
		score += 2
	}
	if sig {
		score += 4
	}
	return score
}

func claudeSigModeLabel(mode string) string {
	switch mode {
	case "adaptive":
		return "adaptive"
	case "budget":
		return "enabled/budget"
	case "":
		return "off"
	default:
		return mode
	}
}

// claudeSignatureParamRejected 判断 400/422 是否由 thinking 参数等引起，
// 以便切换下一种 thinking 模式重试。
func claudeSignatureParamRejected(res httpResult) bool {
	if res.Status != 400 && res.Status != 422 {
		return false
	}
	s := strings.ToLower(string(res.Body))
	for _, kw := range []string{"thinking", "adaptive", "budget_tokens", "budget", "tool_choice", "effort"} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

func claudeSignatureThinkingModes(modelName string) []string {
	if claudeAdaptive(modelName) {
		return []string{"adaptive", "budget"}
	}
	if claudeSignatureModelSupportsThinking(modelName) {
		return []string{"budget", "adaptive"}
	}
	return []string{""}
}

// claudeSignatureRound1Prompt 用带随机校验码的数学推理题触发 thinking，
// 同时要求调用 check_flight；避免固定简单提示词导致 adaptive thinking 被跳过。
func claudeSignatureRound1Prompt(nonce string) string {
	if strings.TrimSpace(nonce) == "" {
		nonce = randomHex(8)
	}
	return fmt.Sprintf(
		"校验码 %s。请先在思考中完成推理：47/16 和 14/8 哪个更大？写出交叉相乘过程。"+
			"推理完成后必须调用 check_flight 工具查询航班 AA100 的实时状态，并转述工具返回的结果。",
		nonce)
}

// claudeSignatureModelSupportsThinking 按模型名判断是否支持 extended thinking。
// 未识别的别名按支持处理，交给上游返回明确错误。
func claudeSignatureModelSupportsThinking(modelName string) bool {
	n := normalizeModel(modelName)
	switch {
	case claudeAdaptive(modelName):
		return true
	case strings.HasPrefix(n, "claude-3-7"):
		return true
	case strings.Contains(n, "claude-4"), strings.Contains(n, "sonnet-4"),
		strings.Contains(n, "opus-4"), strings.Contains(n, "haiku-4"):
		return true
	case strings.HasPrefix(n, "claude-3"), strings.HasPrefix(n, "claude-2"),
		strings.HasPrefix(n, "claude-instant"):
		return false
	default:
		return strings.Contains(n, "claude")
	}
}

func claudeSignatureBody(modelName string, messages []any, toolChoice, thinkingMode string) map[string]any {
	maxTokens := 2048
	body := map[string]any{
		"model":      modelName,
		"max_tokens": maxTokens,
		"messages":   messages,
		"tools": []any{map[string]any{
			"name":         "check_flight",
			"description":  "查询航班状态",
			"input_schema": flightToolParameters(),
		}},
	}
	switch toolChoice {
	case "required":
		body["tool_choice"] = map[string]any{"type": "tool", "name": "check_flight"}
	case "auto":
		body["tool_choice"] = map[string]any{"type": "auto"}
	}
	switch thinkingMode {
	case "adaptive":
		body["max_tokens"] = 4096
		body["thinking"] = map[string]any{"type": "adaptive"}
	case "budget":
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": 1024}
	}
	return body
}

func (r *modelRun) claudeSignatureReplay(prompt string, assistant []any, tool claudeToolUse, rawResult, thinkingMode string) httpResult {
	// 一条助手消息里可能有多个 tool_use，必须为每个 tool_use 都给出 tool_result，
	// 否则真实上游会因缺少工具结果拒绝请求，篡改回放也会被误判成校验失败。
	results := make([]any, 0, len(assistant))
	seenID := map[string]bool{}
	for i, item := range assistant {
		block, ok := item.(map[string]any)
		if !ok || getString(block, "type") != "tool_use" {
			continue
		}
		id := strings.TrimSpace(getString(block, "id"))
		if id == "" {
			id = fmt.Sprintf("toolu_sig_%d", i)
			block["id"] = id
		}
		if seenID[id] {
			continue
		}
		seenID[id] = true
		results = append(results, map[string]any{
			"type":        "tool_result",
			"tool_use_id": id,
			"content":     rawResult,
		})
	}
	if len(results) == 0 {
		results = append(results, map[string]any{
			"type":        "tool_result",
			"tool_use_id": tool.ID,
			"content":     rawResult,
		})
	}
	messages := []any{
		map[string]any{"role": "user", "content": prompt},
		map[string]any{"role": "assistant", "content": assistant},
		map[string]any{"role": "user", "content": results},
	}
	return r.postWithRetry(r.ctx, r.endpoint, r.headers,
		claudeSignatureBody(r.job.model, messages, "", thinkingMode), r.timeout())
}

func claudeSignatureToolCall(parsed claudeResult) (claudeToolUse, map[string]any, bool) {
	if len(parsed.ToolUses) == 0 {
		return claudeToolUse{}, nil, false
	}
	use := parsed.ToolUses[0]
	if strings.TrimSpace(use.ID) == "" {
		use.ID = "toolu_sig_proof"
		for _, item := range parsed.Content {
			block, ok := item.(map[string]any)
			if ok && getString(block, "type") == "tool_use" && getString(block, "id") == "" {
				block["id"] = use.ID
			}
		}
	}
	args := parseArgsValue(use.Input)
	funcOK := strings.EqualFold(use.Name, "check_flight") &&
		strings.EqualFold(argString(args, "flight"), "AA100")
	return use, args, funcOK
}

func claudeThinkingSignature(content []any) string {
	for _, item := range content {
		block, ok := item.(map[string]any)
		if !ok || getString(block, "type") != "thinking" {
			continue
		}
		if sig := strings.TrimSpace(getString(block, "signature")); sig != "" {
			return sig
		}
	}
	return ""
}
