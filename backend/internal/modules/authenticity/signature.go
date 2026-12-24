package authenticity

import (
	"fmt"
	"strings"

	"apiunit/internal/model"
)

// runGeminiSignature verifies that a Gemini thought signature is not merely
// present but enforced by the upstream:
//
//  1. ask the model to call a function (prefer forcing toolConfig ANY) and
//     capture the functionCall part with its thoughtSignature;
//  2. replay the same call with the real signature + a functionResponse. A
//     real endpoint accepts it and uses the tool result;
//  3. replay with a deliberately corrupted signature (same length/charset). A
//     real Gemini endpoint returns 4xx because the signature cannot be
//     validated. A relay that ignores signatures typically returns 200.
//
// 如果第 1 轮模型没有产生 functionCall（例如直接文本拒绝回答），后续步骤会
// 明确标记为“未执行/被阻塞”，而不是把 text part 上的签名当成校验失败。
func (r *modelRun) runGeminiSignature() {
	first, res1 := r.geminiSignatureFirst()
	r.observe(res1)
	// 签名校验只需要一个真实的 check_flight 工具调用；参数值可能因模型理解
	// 差异变化（例如把 flight 填成“AA100 的状态”），不应因此阻断签名回放，
	// 回放会原样使用模型实际产出的参数。
	funcOK := first.HasFunctionCall && strings.EqualFold(first.Name, "check_flight")
	partSig := first.PartSignature
	replaySig := first.Signature
	diag := first.diagnostic()

	fallbackNote := ""
	if first.Fallback != "" {
		fallbackNote = "；" + first.Fallback
	}
	sg1Evidence := httpEvidence(res1) + fallbackNote
	sg1Reason := fmt.Sprintf("第 1 轮请求成功（HTTP %d）%s", res1.Status, fallbackNote)
	sg1Status := boolStatus(res1.Err == nil && res1.statusOK(), "第 1 轮请求失败", sg1Reason)
	if res1.Err != nil {
		sg1Reason = "第 1 轮网络错误：" + res1.Err.Error() + fallbackNote
	} else if !res1.statusOK() {
		sg1Reason = fmt.Sprintf("第 1 轮请求失败（HTTP %d）%s", res1.Status, fallbackNote)
	}

	sg2Evidence := fmt.Sprintf("name=%q args=%v", first.Name, first.Args) + fallbackNote
	if !first.HasFunctionCall && first.Diagnostics.ReplyPreview != "" {
		sg2Evidence += "；reply=" + first.Diagnostics.ReplyPreview
	}
	sg2Reason := fmt.Sprintf("模型调用了 check_flight（args=%v）", first.Args)
	if !funcOK {
		if !first.HasFunctionCall {
			sg2Reason = "模型未调用任何工具，返回纯文本回答"
			if first.Diagnostics.ReplyPreview != "" {
				sg2Reason += "：" + truncateText(first.Diagnostics.ReplyPreview, 120)
			}
		} else {
			sg2Reason = fmt.Sprintf("模型调用的不是 check_flight：name=%q args=%v", first.Name, first.Args)
		}
	}

	sg3Reason := fmt.Sprintf("functionCall 携带 thoughtSignature（长度 %d）", len(partSig))
	sg3Evidence := fmt.Sprintf("functionCall_signature_len=%d", len(partSig))
	sg3Status := boolStatus(strings.TrimSpace(partSig) != "", "functionCall 没有 thoughtSignature", "存在 thoughtSignature")
	if !first.HasFunctionCall {
		sg3Status = StatusNA
		sg3Reason = "未产生 functionCall，无法检查工具调用签名；" + diag
		sg3Evidence = "未产生 functionCall；" + diag
	} else if strings.TrimSpace(partSig) == "" {
		sg3Reason = "functionCall part 未携带 thoughtSignature；" + diag
		sg3Evidence += "；" + diag
	}

	sg3bReason := "签名格式合理（仅含合法 base64 字符且长度充足）"
	if partSig == "" {
		sg3bReason = "没有 functionCall thoughtSignature，跳过格式校验"
	}
	sg3bStatus := signatureFormatStatus(partSig)
	if partSig != "" && sg3bStatus == StatusWarn {
		sg3bReason = "签名格式异常（长度过短或包含非法字符）"
	}
	sg3bBlocker := ""
	if partSig == "" {
		if !first.HasFunctionCall {
			sg3bBlocker = "SG2"
		} else {
			sg3bBlocker = "SG3"
		}
	}

	sg3Blocker := ""
	if !first.HasFunctionCall {
		sg3Blocker = "SG2"
	}
	checks := []CheckReport{
		{
			ID: "SG1", Group: GroupSignature, Name: "签名探针第 1 轮请求成功",
			Status: sg1Status, Weight: WeightHard, Evidence: sg1Evidence, Reason: sg1Reason,
			CaseID: "sig.gemini.turn1", DurationMs: int64(res1.LatencyMs),
		},
		{
			ID: "SG2", Group: GroupSignature, Name: "实际产生 check_flight 工具调用",
			Status: boolStatus(funcOK, "未产生 check_flight 调用", "check_flight"),
			Weight: WeightCapability, Evidence: sg2Evidence, Reason: sg2Reason, CaseID: "sig.gemini.turn1",
		},
		{
			ID: "SG3", Group: GroupSignature, Name: "functionCall 携带 thoughtSignature",
			Status: sg3Status, Weight: WeightCapability, Evidence: sg3Evidence, Reason: sg3Reason,
			CaseID: "sig.gemini.turn1", BlockedBy: sg3Blocker,
		},
		{
			ID: "SG3b", Group: GroupSignature, Name: "thoughtSignature 格式合理",
			Status: sg3bStatus, Weight: WeightMetadata,
			Evidence: fmt.Sprintf("signature_len=%d", len(partSig)), Reason: sg3bReason,
			CaseID: "sig.gemini.turn1", BlockedBy: sg3bBlocker,
		},
	}
	if signatureUnsupported(res1) {
		unsupported := "上游声明不支持 function calling / includeThoughts: " + truncateText(strings.TrimSpace(string(res1.Body)), 240)
		for i := range checks {
			checks[i].Status = StatusNA
			checks[i].Evidence = unsupported
			checks[i].Reason = unsupported
			checks[i].BlockedBy = ""
		}
		r.add(checks...)
		r.add(blockedValidReplayChecks("", "SG1", unsupported)...)
		r.add(blockedTamperReplayChecks(model.ProtocolGemini, "", "SG1", unsupported)...)
		r.record(res1, "sig.gemini.turn1", "思维签名：第 1 轮", GroupSignature, "", checks...)
		return
	}
	if res1.Err != nil || !res1.statusOK() {
		reason := fmt.Sprintf("第 1 轮请求失败（%s），未取得可用响应，签名流程未执行", signatureReplayFailureKind(res1))
		checks = blockedAfterTurn1Failure(checks, reason)
		r.add(checks...)
		r.add(blockedValidReplayChecks("", "SG1", reason)...)
		r.add(blockedTamperReplayChecks(model.ProtocolGemini, "", "SG1", reason)...)
		r.record(res1, "sig.gemini.turn1", "思维签名：第 1 轮", GroupSignature, "", checks...)
		return
	}
	r.add(checks...)
	r.record(res1, "sig.gemini.turn1", "思维签名：第 1 轮工具调用", GroupSignature, "", checks...)

	if !funcOK || strings.TrimSpace(replaySig) == "" {
		blocker := "SG2"
		reason := ""
		switch {
		case !funcOK && !first.HasFunctionCall:
			reason = "模型未调用 check_flight 工具，未取得可校验的 functionCall 签名，无法执行签名回放"
			if first.Diagnostics.FirstTextSignature != "" {
				reason += fmt.Sprintf("；响应文本 part 虽有 thoughtSignature（长度 %d），但官方严格校验只针对当前轮 functionCall，不能用于签名回放校验", len(first.Diagnostics.FirstTextSignature))
			}
		case !funcOK:
			reason = fmt.Sprintf("模型调用的不是 check_flight（name=%q args=%v），无法执行签名回放", first.Name, first.Args)
		default:
			blocker = "SG3"
			reason = "check_flight functionCall 未携带可用 thoughtSignature，无法执行签名回放"
			if diag != "" {
				reason += "；" + diag
			}
		}
		r.add(blockedValidReplayChecks("", blocker, reason)...)
		r.add(blockedTamperReplayChecks(model.ProtocolGemini, "", blocker, reason)...)
		return
	}

	want := newSignatureToolResult()

	// Valid replay: the upstream must accept the real signature and consume the
	// functionResponse. 中转可能把请求路由到不同通道，400/404/5xx 可能是
	// 签名上下文或请求字段兼容问题；有限重试并尝试去掉 functionCall.id。
	variants := []geminiReplayVariant{
		{KeepFunctionCallID: true},
		{KeepFunctionCallID: false},
		{KeepFunctionCallID: true},
	}
	var validRes httpResult
	usedVariant := variants[0]
	var replayNotes []string
	for i, variant := range variants {
		usedVariant = variant
		validRes = r.geminiSignatureReplay(first, false, variant, want)
		if !signatureValidReplayRetryable(validRes) {
			break
		}
		replayNotes = append(replayNotes, fmt.Sprintf("第 %d 次回放失败（%s）：%s",
			i+1, signatureReplayFailureKind(validRes), summarizeReplayError(validRes)))
	}
	replayNote := signatureReplayRetryNote(replayNotes)
	r.observe(validRes)
	validParsed := parseGemini(validRes.Body)
	r.captureGemini(validParsed)
	validChecks := evaluateValidReplay(validRes, r.lastText, "sig.gemini.turn2.valid", want, replayNote)
	r.add(validChecks...)
	r.record(validRes, "sig.gemini.turn2.valid", "思维签名：真实 signature 回放", GroupSignature, r.lastText, validChecks...)
	if validRes.Err != nil || !validRes.statusOK() {
		reason := fmt.Sprintf("真实签名回放未成功（%s），无法判断签名是否被校验，未执行篡改回放",
			signatureReplayFailureKind(validRes))
		if replayNote != "" {
			reason += "；" + replayNote
		}
		r.add(blockedTamperReplayChecks(model.ProtocolGemini, "", "SG4", reason)...)
		return
	}

	// Tampered replay: a genuine Gemini validates the signature and rejects it.
	var tamperRes httpResult
	var tamperNotes []string
	for i := 0; i < 2; i++ {
		tamperRes = r.geminiSignatureReplay(first, true, usedVariant, want)
		if !signatureTamperRetryable(tamperRes) {
			break
		}
		tamperNotes = append(tamperNotes, fmt.Sprintf("第 %d 次篡改回放失败（%s）：%s",
			i+1, signatureReplayFailureKind(tamperRes), summarizeReplayError(tamperRes)))
	}
	tamperNote := signatureReplayRetryNote(tamperNotes)
	r.observe(tamperRes)
	tamperChecks := evaluateTamperedReplay(tamperRes, model.ProtocolGemini, "sig.gemini.turn2.tamper", tamperNote)
	r.add(tamperChecks...)
	r.record(tamperRes, "sig.gemini.turn2.tamper", "思维签名：伪造 signature 回放", GroupSignature, "", tamperChecks...)
}

type geminiSigDiagnostics struct {
	TotalSignatures        int
	FunctionCallSignatures int
	TextSignatures         int
	ThoughtSignatures      int
	FirstTextSignature     string
	ReplyPreview           string
}

type signatureCall struct {
	Name            string
	Args            map[string]any
	Signature       string // 实际用于回放的签名（functionCall 缺失时可用同响应 sibling thought 签名）
	PartSignature   string // functionCall part 本身携带的签名，用于 SG3 判定
	HasFunctionCall bool
	Prompt          string
	ModelParts      []any
	Fallback        string
	Diagnostics     geminiSigDiagnostics
}

func (c signatureCall) diagnostic() string {
	d := c.Diagnostics
	parts := []string{fmt.Sprintf("签名载体统计：functionCall=%d text=%d thought=%d",
		d.FunctionCallSignatures, d.TextSignatures, d.ThoughtSignatures)}
	if d.FirstTextSignature != "" {
		parts = append(parts, fmt.Sprintf("文本 part 携带 thoughtSignature（len=%d，非 functionCall 签名，不作为强制校验依据）", len(d.FirstTextSignature)))
	}
	if d.ReplyPreview != "" {
		parts = append(parts, "reply="+d.ReplyPreview)
	}
	return strings.Join(parts, "；")
}

func (r *modelRun) geminiSignatureFirst() (signatureCall, httpResult) {
	prompt := geminiSignaturePrompt
	forced := true
	fallback := ""
	res := r.geminiSignaturePost(prompt, true)
	if geminiToolConfigRejected(res) {
		forced = false
		fallback = appendFallback(fallback, "toolConfig 强制工具调用被拒绝，已回退 AUTO")
		res = r.geminiSignaturePost(prompt, false)
	}
	if signatureTurn1Retryable(res) {
		firstFail := res
		res2 := r.geminiSignaturePost(prompt, forced)
		switch {
		case res2.Err == nil && res2.statusOK():
			fallback = appendFallback(fallback, fmt.Sprintf("第 1 轮遇到瞬时上游错误（%s），已重试成功", signatureReplayFailureKind(firstFail)))
			res = res2
		case signatureTurn1Retryable(res2):
			fallback = appendFallback(fallback, fmt.Sprintf("第 1 轮遇到瞬时上游错误（%s），重试仍失败：%s",
				signatureReplayFailureKind(firstFail), signatureReplayFailureKind(res2)))
		default:
			fallback = appendFallback(fallback, fmt.Sprintf("第 1 轮遇到瞬时上游错误（%s），重试后返回 %s，以该响应为准",
				signatureReplayFailureKind(firstFail), signatureReplayFailureKind(res2)))
			res = res2
		}
	}
	parsed := parseGemini(res.Body)
	r.captureGemini(parsed)
	call := geminiCallFromParsed(parsed, prompt, fallback)

	// 模型未调用 check_flight（例如直接文本回答或调用了其他工具）时，用强化提示重试一次。
	hasCheckFlight := call.HasFunctionCall && strings.EqualFold(call.Name, "check_flight")
	if res.Err == nil && res.statusOK() && !hasCheckFlight && !signatureUnsupported(res) {
		res2 := r.geminiSignaturePost(flightSignatureStrongPrompt, forced)
		parsed2 := parseGemini(res2.Body)
		if res2.Err == nil && res2.statusOK() {
			fallback = appendFallback(fallback, "未产生工具调用，已用强化提示重试一次")
			res, parsed = res2, parsed2
			r.captureGemini(parsed)
			call = geminiCallFromParsed(parsed, flightSignatureStrongPrompt, fallback)
		} else {
			call.Fallback = appendFallback(fallback, "未产生工具调用，强化提示重试失败，保留首次响应")
		}
	}
	return call, res
}

func geminiCallFromParsed(parsed geminiResult, prompt, fallback string) signatureCall {
	call := signatureCall{Prompt: prompt, Fallback: fallback}
	if call.Prompt == "" {
		call.Prompt = geminiSignaturePrompt
	}
	content := getMap(firstMap(getSlice(parsed.Raw, "candidates")), "content")
	parts := getSlice(content, "parts")
	call.ModelParts = cloneJSON(parts)
	for _, item := range parts {
		part, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sig := strings.TrimSpace(getString(part, "thoughtSignature"))
		if sig != "" {
			call.Diagnostics.TotalSignatures++
			if getMap(part, "functionCall") != nil {
				call.Diagnostics.FunctionCallSignatures++
			} else if thought, _ := part["thought"].(bool); thought {
				call.Diagnostics.ThoughtSignatures++
			} else if getString(part, "text") != "" {
				call.Diagnostics.TextSignatures++
				if call.Diagnostics.FirstTextSignature == "" {
					call.Diagnostics.FirstTextSignature = sig
				}
			}
		}
	}
	call.Diagnostics.ReplyPreview = truncateText(parsed.Text, 160)
	if len(parsed.FunctionCalls) == 0 {
		return call
	}
	call.HasFunctionCall = true
	selected := parsed.FunctionCalls[0]
	for _, fc := range parsed.FunctionCalls {
		if strings.EqualFold(fc.Name, "check_flight") {
			selected = fc
			break
		}
	}
	call.Name = selected.Name
	call.Args = parseArgsValue(selected.Args)
	partSig := strings.TrimSpace(selected.Signature)
	call.PartSignature = partSig
	call.Signature = partSig
	if call.Signature == "" && len(parsed.ThoughtSignatures) > 0 {
		// Some Gemini versions attach the signature to a sibling thought part.
		// Fall back to that signature only for replay; SG3 reports the exact
		// functionCall part separately.
		call.Signature = strings.TrimSpace(parsed.ThoughtSignatures[0])
	}
	return call
}

func (r *modelRun) geminiSignaturePost(prompt string, forceTool bool) httpResult {
	contents := []any{map[string]any{
		"role":  "user",
		"parts": []any{map[string]any{"text": prompt}},
	}}
	return r.postWithRetry(r.ctx, r.endpoint, r.headers, geminiSignatureBody(contents, forceTool), r.timeout())
}

type geminiReplayVariant struct {
	KeepFunctionCallID bool
}

// geminiSignatureReplay 只回放原始带签名的 functionCall part 与 functionResponse，
// 丢弃未签名的 thought/text 摘要 part（非强制项，且不同上游对它们的兼容性
// 不一致）；functionResponse 不携带 id，避免部分通道返回 invalid argument。
func (r *modelRun) geminiSignatureReplay(call signatureCall, tamper bool, variant geminiReplayVariant, want signatureToolResult) httpResult {
	parts := make([]any, 0, 1)
	for _, item := range call.ModelParts {
		part, ok := item.(map[string]any)
		if !ok || getMap(part, "functionCall") == nil {
			continue
		}
		cloned := cloneJSON(part)
		if cloned == nil {
			continue
		}
		if !variant.KeepFunctionCallID {
			if fc := getMap(cloned, "functionCall"); fc != nil {
				delete(fc, "id")
			}
		}
		parts = append(parts, cloned)
	}
	if len(parts) == 0 {
		fc := map[string]any{"name": call.Name, "args": map[string]any{"flight": "AA100"}}
		if call.Args != nil {
			fc["args"] = call.Args
		}
		if !variant.KeepFunctionCallID {
			delete(fc, "id")
		}
		parts = []any{map[string]any{"functionCall": fc, "thoughtSignature": call.Signature}}
	}
	sigPart := -1
	for i, item := range parts {
		part, _ := item.(map[string]any)
		if part == nil {
			continue
		}
		if strings.TrimSpace(getString(part, "thoughtSignature")) != "" && sigPart < 0 {
			sigPart = i
		}
	}
	if sigPart < 0 && call.Signature != "" && len(parts) > 0 {
		if part, ok := parts[0].(map[string]any); ok {
			part["thoughtSignature"] = call.Signature
			sigPart = 0
		}
	}
	if tamper && sigPart >= 0 {
		if part, ok := parts[sigPart].(map[string]any); ok {
			old := strings.TrimSpace(getString(part, "thoughtSignature"))
			if old == "" {
				old = call.Signature
			}
			part["thoughtSignature"] = tamperOpaqueSignature(old)
		}
	}

	responses := make([]any, 0, len(parts))
	for _, item := range parts {
		part, _ := item.(map[string]any)
		if part == nil {
			continue
		}
		fc := getMap(part, "functionCall")
		if fc == nil {
			continue
		}
		name := getString(fc, "name")
		if name == "" {
			name = "check_flight"
		}
		responses = append(responses, map[string]any{
			"functionResponse": map[string]any{"name": name, "response": want.mapValue()},
		})
	}
	if len(responses) == 0 {
		responses = append(responses, map[string]any{
			"functionResponse": map[string]any{"name": "check_flight", "response": want.mapValue()},
		})
	}
	prompt := call.Prompt
	if prompt == "" {
		prompt = geminiSignaturePrompt
	}
	contents := []any{
		map[string]any{"role": "user", "parts": []any{map[string]any{"text": prompt}}},
		map[string]any{"role": "model", "parts": parts},
		map[string]any{"role": "user", "parts": responses},
	}
	return r.postWithRetry(r.ctx, r.endpoint, r.headers, geminiSignatureBody(contents, false), r.timeout())
}

func geminiSignatureBody(contents []any, forceTool bool) map[string]any {
	body := map[string]any{
		"contents": contents,
		"tools": []any{map[string]any{
			"functionDeclarations": []any{map[string]any{
				"name":        "check_flight",
				"description": "查询航班状态",
				"parameters": map[string]any{
					"type":       "OBJECT",
					"properties": map[string]any{"flight": map[string]any{"type": "STRING"}},
					"required":   []string{"flight"},
				},
			}},
		}},
		"generationConfig": map[string]any{
			"thinkingConfig": map[string]any{"includeThoughts": true},
		},
	}
	if forceTool {
		body["toolConfig"] = map[string]any{
			"functionCallingConfig": map[string]any{
				"mode":                 "ANY",
				"allowedFunctionNames": []string{"check_flight"},
			},
		}
	}
	return body
}

// geminiToolConfigRejected 判断 400/422 是否因为上游不识别 toolConfig
// 强制调用字段，从而可以回退到 AUTO。
func geminiToolConfigRejected(res httpResult) bool {
	if res.Err != nil || (res.Status != 400 && res.Status != 422) {
		return false
	}
	s := strings.ToLower(string(res.Body))
	if !strings.Contains(s, "toolconfig") && !strings.Contains(s, "tool_config") &&
		!strings.Contains(s, "functioncallingconfig") && !strings.Contains(s, "allowedfunctionnames") &&
		!strings.Contains(s, "function_calling_config") {
		return false
	}
	for _, phrase := range []string{
		"unknown", "unexpected", "invalid", "unsupported", "not support", "cannot find",
		"does not support", "不支持",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}

func signatureUnsupported(res httpResult) bool {
	if res.Status != 400 && res.Status != 422 {
		return false
	}
	s := strings.ToLower(string(res.Body))
	if !strings.Contains(s, "thinking") && !strings.Contains(s, "thought") &&
		!strings.Contains(s, "function") && !strings.Contains(s, "tool") {
		return false
	}
	for _, phrase := range []string{"not support", "unsupported", "does not support", "不支持", "unknown field", "cannot find field"} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}

func signatureFormatStatus(sig string) string {
	s := strings.TrimSpace(sig)
	if s == "" {
		return StatusNA
	}
	if len(s) < 32 {
		return StatusWarn
	}
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '+' || r == '/' || r == '=' || r == '-' || r == '_':
		default:
			return StatusWarn
		}
	}
	return StatusPass
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if v, ok := args[key]; ok {
		return fmt.Sprintf("%v", v)
	}
	return ""
}
