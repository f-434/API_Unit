package authenticity

import (
	"fmt"
	"strings"

	"apiunit/internal/model"
)

// runOpenAISignature 通过 Responses API 的 reasoning.encrypted_content 校验
// OpenAI 协议模型是否真正校验加密推理状态：
//  1. store=false + include=["reasoning.encrypted_content"] 强制调用 check_flight，
//     拿到 reasoning item 的 encrypted_content 与 function_call；
//  2. 原样回放 reasoning + function_call，并附 function_call_output，要求 200 且使用工具结果；
//  3. 篡改 encrypted_content 回放，真实上游应返回 400，忽略加密内容的网关通常仍返回 200。
func (r *modelRun) runOpenAISignature() {
	endpoint, err := resolveEndpoint(r.job.target, r.job.spec, model.ProtocolOpenAI, r.job.model, "responses")
	if err != nil {
		reason := "Responses 端点解析失败: " + err.Error()
		r.add(CheckReport{
			ID: "SG1", Group: GroupSignature, Name: "签名探针第 1 轮请求成功",
			Status: StatusFail, Weight: WeightHard, CaseID: "sig.openai.turn1",
			Evidence: reason, Reason: reason,
		})
		r.add(blockedValidReplayChecks("", "SG1", "第 1 轮请求未发出，未执行签名回放")...)
		r.add(blockedTamperReplayChecks(model.ProtocolOpenAI, "", "SG1", "第 1 轮请求未发出，未执行签名回放")...)
		return
	}
	headers := authHeaders(r.job.target, r.job.spec, model.ProtocolOpenAI, endpoint)
	prompt := flightSignaturePrompt
	input := []any{map[string]any{"role": "user", "content": prompt}}
	fallback := ""
	res := r.postWithRetry(r.ctx, endpoint, headers,
		openaiSignatureBody(r.job.model, input, "required"), r.timeout())
	parsed := parseResponses(res.Body)

	if res.Status == 400 && strings.Contains(strings.ToLower(string(res.Body)), "tool_choice") {
		fallback = appendFallback(fallback, "tool_choice 被拒绝，已回退 auto")
		res = r.postWithRetry(r.ctx, endpoint, headers,
			openaiSignatureBody(r.job.model, input, "auto"), r.timeout())
		parsed = parseResponses(res.Body)
	}
	if res.Err == nil && res.statusOK() && len(parsed.FunctionCalls) == 0 {
		retryPrompt := flightSignatureStrongPrompt
		fallback = appendFallback(fallback, "未产生工具调用，已用强化提示重试一次")
		prompt = retryPrompt
		input = []any{map[string]any{"role": "user", "content": prompt}}
		res = r.postWithRetry(r.ctx, endpoint, headers,
			openaiSignatureBody(r.job.model, input, "auto"), r.timeout())
		parsed = parseResponses(res.Body)
	}
	r.observe(res)
	r.captureResponses(parsed)

	call, args, funcOK := openaiSignatureFunctionCall(parsed)
	sig := openaiReasoningEncryptedContent(parsed)
	fallbackNote := ""
	if fallback != "" {
		fallbackNote = "；" + fallback
	}
	sigEvidence := fmt.Sprintf("encrypted_content_len=%d", len(sig)) + fallbackNote
	sg3Status := boolStatus(sig != "", "未返回 reasoning encrypted_content（模型可能不支持推理或中转剥离）", "存在 encrypted_content")
	sg3Reason := "reasoning item 携带 encrypted_content"
	if sig == "" {
		// 不支持推理/未返回加密推理状态的模型记 N/A，不判失败。
		sg3Status = StatusNA
		sg3Reason = "未返回 reasoning encrypted_content（模型可能不支持推理或中转剥离）"
	}
	sg3 := CheckReport{
		ID: "SG3", Group: GroupSignature, Name: "reasoning item 携带 encrypted_content",
		Status: sg3Status, Weight: WeightCapability, Evidence: sigEvidence, Reason: sg3Reason, CaseID: "sig.openai.turn1",
	}
	sg3b := CheckReport{
		ID: "SG3b", Group: GroupSignature, Name: "encrypted_content 格式合理",
		Status: StatusNA, Weight: WeightMetadata, Evidence: "无 encrypted_content",
		Reason: "未返回 encrypted_content，跳过格式校验", CaseID: "sig.openai.turn1",
	}
	if sig != "" {
		sg3b.Status = signatureFormatStatus(sig)
		sg3b.Evidence = fmt.Sprintf("encrypted_content_len=%d", len(sig))
		sg3b.Reason = "encrypted_content 格式合理（仅含合法 base64 字符且长度充足）"
		if sg3b.Status == StatusWarn {
			sg3b.Reason = "encrypted_content 格式异常（长度过短或包含非法字符）"
		}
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
		sg2Reason = fmt.Sprintf("模型未产生 check_flight(AA100) 调用：name=%q args=%v", call.Name, args)
	}
	checks := []CheckReport{
		{
			ID: "SG1", Group: GroupSignature, Name: "签名探针第 1 轮请求成功",
			Status: sg1Status, Weight: WeightHard, Evidence: httpEvidence(res) + fallbackNote, Reason: sg1Reason,
			CaseID: "sig.openai.turn1", DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "SG2", Group: GroupSignature, Name: "实际产生 check_flight(AA100) 调用",
			Status: boolStatus(funcOK, "未产生 check_flight(AA100) 调用", "check_flight(AA100)"),
			Weight: WeightCapability, Evidence: fmt.Sprintf("name=%q args=%v", call.Name, args) + fallbackNote,
			Reason: sg2Reason, CaseID: "sig.openai.turn1",
		},
		sg3, sg3b,
	}
	if openaiSignatureUnsupported(res) {
		unsupported := "上游不支持 Responses / reasoning 加密内容: " + truncateText(strings.TrimSpace(string(res.Body)), 240)
		for i := range checks {
			checks[i].Status = StatusNA
			checks[i].Evidence = unsupported
			checks[i].Reason = unsupported
			checks[i].BlockedBy = ""
		}
		r.add(checks...)
		r.add(blockedValidReplayChecks("", "SG1", unsupported)...)
		r.add(blockedTamperReplayChecks(model.ProtocolOpenAI, "", "SG1", unsupported)...)
		r.record(res, "sig.openai.turn1", "思维签名：OpenAI 上游不支持", GroupSignature, "", checks...)
		return
	}
	if res.Err != nil || !res.statusOK() {
		reason := fmt.Sprintf("第 1 轮请求失败（%s），未取得可用响应，签名流程未执行", signatureReplayFailureKind(res))
		checks = blockedAfterTurn1Failure(checks, reason)
		r.add(checks...)
		r.add(blockedValidReplayChecks("", "SG1", reason)...)
		r.add(blockedTamperReplayChecks(model.ProtocolOpenAI, "", "SG1", reason)...)
		r.record(res, "sig.openai.turn1", "思维签名：OpenAI 第 1 轮", GroupSignature, "", checks...)
		return
	}
	r.add(checks...)
	r.record(res, "sig.openai.turn1", "思维签名：OpenAI 第 1 轮工具调用", GroupSignature, "", checks...)

	if !funcOK || sig == "" {
		blocker := "SG2"
		reason := ""
		switch {
		case !funcOK && sig == "":
			reason = "未产生 check_flight 工具调用且未返回 encrypted_content，无法执行签名回放"
		case !funcOK:
			reason = "已取得 encrypted_content 但未产生 check_flight 工具调用，无法执行签名回放"
		default:
			blocker = "SG3"
			reason = "check_flight 工具调用成功但未返回 encrypted_content，无法执行签名回放"
		}
		r.add(blockedValidReplayChecks("", blocker, reason)...)
		r.add(blockedTamperReplayChecks(model.ProtocolOpenAI, "", blocker, reason)...)
		return
	}

	want := newSignatureToolResult()
	rawResult := want.rawJSON()
	var validRes httpResult
	var replayNotes []string
	for i := 0; i < 3; i++ {
		validRes = r.openaiSignatureReplay(endpoint, headers, prompt, parsed, rawResult, false)
		if !signatureValidReplayRetryable(validRes) {
			break
		}
		replayNotes = append(replayNotes, fmt.Sprintf("第 %d 次回放失败（%s）：%s",
			i+1, signatureReplayFailureKind(validRes), summarizeReplayError(validRes)))
	}
	replayNote := signatureReplayRetryNote(replayNotes)
	r.observe(validRes)
	r.captureResponses(parseResponses(validRes.Body))
	validChecks := evaluateValidReplay(validRes, r.lastText, "sig.openai.turn2.valid", want, replayNote)
	r.add(validChecks...)
	r.record(validRes, "sig.openai.turn2.valid", "思维签名：OpenAI 真实 encrypted_content 回放", GroupSignature, r.lastText, validChecks...)
	if validRes.Err != nil || !validRes.statusOK() {
		reason := fmt.Sprintf("真实签名回放未成功（%s），无法判断签名是否被校验，未执行篡改回放",
			signatureReplayFailureKind(validRes))
		if replayNote != "" {
			reason += "；" + replayNote
		}
		r.add(blockedTamperReplayChecks(model.ProtocolOpenAI, "", "SG4", reason)...)
		return
	}

	var tamperRes httpResult
	var tamperNotes []string
	for i := 0; i < 2; i++ {
		tamperRes = r.openaiSignatureReplay(endpoint, headers, prompt, parsed, rawResult, true)
		if !signatureTamperRetryable(tamperRes) {
			break
		}
		tamperNotes = append(tamperNotes, fmt.Sprintf("第 %d 次篡改回放失败（%s）：%s",
			i+1, signatureReplayFailureKind(tamperRes), summarizeReplayError(tamperRes)))
	}
	tamperNote := signatureReplayRetryNote(tamperNotes)
	r.observe(tamperRes)
	r.captureResponses(parseResponses(tamperRes.Body))
	tamperChecks := evaluateTamperedReplay(tamperRes, model.ProtocolOpenAI, "sig.openai.turn2.tamper", tamperNote)
	r.add(tamperChecks...)
	r.record(tamperRes, "sig.openai.turn2.tamper", "思维签名：OpenAI 篡改 encrypted_content 回放", GroupSignature, "", tamperChecks...)
}
func openaiSignatureBody(modelName string, input []any, toolChoice string) map[string]any {
	body := map[string]any{
		"model":   modelName,
		"input":   input,
		"store":   false,
		"include": []any{"reasoning.encrypted_content"},
		"tools": []any{map[string]any{
			"type":        "function",
			"name":        "check_flight",
			"description": "查询航班状态",
			"parameters":  flightToolParameters(),
		}},
		"max_output_tokens": 4096,
	}
	if toolChoice != "" {
		body["tool_choice"] = toolChoice
	}
	return body
}

func (r *modelRun) openaiSignatureReplay(endpoint string, headers map[string]string, prompt string, parsed responsesResult, rawResult string, tamper bool) httpResult {
	input := []any{map[string]any{"role": "user", "content": prompt}}
	callIDs := make([]string, 0, 1)
	for _, item := range getSlice(parsed.Raw, "output") {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ := getString(entry, "type")
		if typ != "reasoning" && typ != "function_call" {
			continue
		}
		entry = cloneJSON(entry)
		if typ == "function_call" {
			id := strings.TrimSpace(getString(entry, "call_id"))
			if id == "" {
				id = fmt.Sprintf("call_sig_%d", len(callIDs))
				entry["call_id"] = id
			}
			callIDs = append(callIDs, id)
		}
		if tamper && typ == "reasoning" {
			if ec := strings.TrimSpace(getString(entry, "encrypted_content")); ec != "" {
				entry["encrypted_content"] = tamperOpaqueSignature(ec)
			}
		}
		input = append(input, entry)
	}
	// 每个 function_call 都要有对应的 function_call_output，避免并行工具调用时
	// 真实回放因缺少结果被拒，进而把篡改回放误判成校验失败。
	if len(callIDs) == 0 {
		callIDs = append(callIDs, "call_sig_proof")
	}
	for _, id := range callIDs {
		input = append(input, map[string]any{
			"type":    "function_call_output",
			"call_id": id,
			"output":  rawResult,
		})
	}
	return r.postWithRetry(r.ctx, endpoint, headers,
		openaiSignatureBody(r.job.model, input, ""), r.timeout())
}

func openaiSignatureFunctionCall(parsed responsesResult) (responsesFunctionCall, map[string]any, bool) {
	if len(parsed.FunctionCalls) == 0 {
		return responsesFunctionCall{}, nil, false
	}
	call := parsed.FunctionCalls[0]
	for _, fc := range parsed.FunctionCalls {
		if strings.EqualFold(fc.Name, "check_flight") {
			call = fc
			break
		}
	}
	args := parseArgs(call.Arguments)
	funcOK := strings.EqualFold(call.Name, "check_flight") &&
		strings.EqualFold(argString(args, "flight"), "AA100")
	return call, args, funcOK
}

func openaiReasoningEncryptedContent(parsed responsesResult) string {
	for _, item := range parsed.ReasoningItems {
		if s := strings.TrimSpace(item.EncryptedContent); s != "" {
			return s
		}
	}
	return ""
}

// openaiSignatureUnsupported 识别端点不支持 Responses API、或模型不支持
// reasoning 加密内容/工具等无法完成探针的情况，统一记 N/A。
func openaiSignatureUnsupported(res httpResult) bool {
	if res.Err != nil {
		return false
	}
	if res.Status == 404 || res.Status == 405 || res.Status == 501 {
		return true
	}
	if res.Status != 400 && res.Status != 422 {
		return false
	}
	s := strings.ToLower(string(res.Body))
	if !strings.Contains(s, "encrypted_content") && !strings.Contains(s, "reasoning") &&
		!strings.Contains(s, "responses") && !strings.Contains(s, "include") &&
		!strings.Contains(s, "tool") && !strings.Contains(s, "function") {
		return false
	}
	for _, phrase := range []string{
		"not support", "unsupported", "does not support", "doesn't support",
		"不支持", "unknown parameter", "unrecognized request argument",
		"unknown field", "cannot find field", "is not available",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}
