package authenticity

import (
	"encoding/json"
	"fmt"
	"strings"

	"apiunit/internal/model"
)

// runOpenAISignature 通过 Responses API 的 reasoning.encrypted_content 校验
// OpenAI 协议模型是否真正校验加密推理状态：
//  1. store=false + include=["reasoning.encrypted_content"]，显式设置
//     reasoning.effort 并使用需要推理的提示词，让推理模型实际产生 reasoning item，
//     从而同时拿到 encrypted_content 与 check_flight 的 function_call；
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
	prompt := openaiSignatureRound1Prompt(r.challenge.Nonce)
	fallback := ""
	// 非推理模型不接受 reasoning 参数；推理模型显式指定 effort，避免上游
	// 把 reasoning 视为未配置而不生成 reasoning item（无 encrypted_content）。
	withReasoning := isOpenAIReasoningName(r.job.model)
	postRound1 := func(p, toolChoice string) httpResult {
		input := []any{map[string]any{"role": "user", "content": p}}
		return r.postWithRetry(r.ctx, endpoint, headers,
			openaiSignatureBody(r.job.model, input, toolChoice, withReasoning), r.timeout())
	}
	toolChoice := "required"
	res := postRound1(prompt, toolChoice)
	parsed := parseResponses(res.Body)

	// 兼容性回退放在循环中：先回退 tool_choice 后可能再次触发 reasoning 被拒，
	// 反之亦然，每次回退后都要重新检查两种拒绝条件。
	for compat := 0; compat < 3; compat++ {
		if withReasoning && openaiSignatureReasoningRejected(res) {
			withReasoning = false
			fallback = appendFallback(fallback, "reasoning.effort 被上游拒绝，已回退为不指定")
			res = postRound1(prompt, toolChoice)
			parsed = parseResponses(res.Body)
			continue
		}
		if openaiSignatureToolChoiceRejected(res, toolChoice) {
			toolChoice = "auto"
			fallback = appendFallback(fallback, "tool_choice 被拒绝，已回退 auto")
			res = postRound1(prompt, toolChoice)
			parsed = parseResponses(res.Body)
			continue
		}
		break
	}
	// 上游偶发不产出 reasoning item（reasoning_tokens=0 时没有 encrypted_content），
	// 在工具调用成功但缺少签名时强化提示并重试，避免把可测试的通道误记 N/A。
	toolRetries, reasoningRetries := 0, 0
	for attempt := 0; attempt < 4; attempt++ {
		if res.Err != nil || !res.statusOK() {
			break
		}
		_, _, funcOK := openaiSignatureFunctionCall(parsed)
		sig := openaiReasoningEncryptedContent(parsed)
		if funcOK && sig != "" {
			break
		}
		if strings.EqualFold(parsed.Status, "incomplete") {
			fallback = appendFallback(fallback, "响应被截断（status=incomplete），未继续重试")
			break
		}
		if !funcOK {
			if toolRetries > 0 {
				break
			}
			toolRetries++
			toolChoice = "auto"
			prompt = openaiSignatureStrongPrompt(r.challenge.Nonce)
			fallback = appendFallback(fallback, "未产生工具调用，已用强化提示重试一次")
			res = postRound1(prompt, toolChoice)
			parsed = parseResponses(res.Body)
			continue
		}
		if !withReasoning || reasoningRetries >= 2 {
			break
		}
		reasoningRetries++
		if reasoningRetries == 1 {
			prompt = openaiSignatureReasoningPrompt(r.challenge.Nonce)
			fallback = appendFallback(fallback, "未返回 reasoning encrypted_content，已用强化推理提示重试")
		} else {
			fallback = appendFallback(fallback, "仍未返回 reasoning encrypted_content，已再次重试")
		}
		res = postRound1(prompt, toolChoice)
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
	sigEvidence := fmt.Sprintf("encrypted_content_len=%d", len(sig))
	if withReasoning {
		sigEvidence += "；reasoning.effort=" + openaiSignatureReasoningEffort
	}
	sigEvidence += fallbackNote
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
		validRes = r.openaiSignatureReplay(endpoint, headers, prompt, parsed, rawResult, false, withReasoning)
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
		tamperRes = r.openaiSignatureReplay(endpoint, headers, prompt, parsed, rawResult, true, withReasoning)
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

// openaiSignatureReasoningEffort 是探针请求的推理强度。官方 Responses API
// 要求推理模型通过 reasoning.effort 指定思考强度；显式指定较高强度时，
// 推理模型才会在工具调用场景稳定产出 reasoning item 与 encrypted_content。
const openaiSignatureReasoningEffort = "high"

func openaiSignatureBody(modelName string, input []any, toolChoice string, withReasoning bool) map[string]any {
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
		"max_output_tokens": 8192,
	}
	if toolChoice != "" {
		body["tool_choice"] = toolChoice
	}
	if withReasoning {
		body["reasoning"] = map[string]any{"effort": openaiSignatureReasoningEffort}
	}
	return body
}

// openaiSignatureRound1Prompt 用带随机校验码的数学推理题触发 reasoning item，
// 同时要求调用 check_flight；简单提示词下模型可能不产生推理，导致拿不到 encrypted_content。
func openaiSignatureRound1Prompt(nonce string) string {
	if strings.TrimSpace(nonce) == "" {
		nonce = randomHex(8)
	}
	return fmt.Sprintf(
		"校验码 %s。请先在思考中完成推理：47/16 和 14/8 哪个更大？写出交叉相乘过程。"+
			"推理完成后必须调用 check_flight 工具查询航班 AA100 的实时状态，flight 参数必须填写 \"AA100\"，并转述工具返回的结果。",
		nonce)
}

func openaiSignatureReasoningPrompt(nonce string) string {
	return openaiSignatureRound1Prompt(nonce) +
		" 你必须先在思考中完成交叉相乘的推理计算，再调用 check_flight 工具；禁止跳过推理。"
}

func openaiSignatureStrongPrompt(nonce string) string {
	return openaiSignatureRound1Prompt(nonce) +
		" 必须立即调用 check_flight 工具，flight 参数必须填写 \"AA100\"，不要直接回答。"
}

// openaiSignatureToolChoiceRejected 判断 400/422 是否由强制工具调用被拒引起，
// 用于回退为 auto 后重试。
func openaiSignatureToolChoiceRejected(res httpResult, toolChoice string) bool {
	if toolChoice != "required" || res.Err != nil || (res.Status != 400 && res.Status != 422) {
		return false
	}
	s := strings.ToLower(string(res.Body))
	return strings.Contains(s, "tool_choice") || strings.Contains(s, "tool choice")
}

// openaiSignatureReasoningRejected 判断 400/422 是否由 reasoning/effort 参数
// 不被当前模型或通道接受引起，用于回退为不指定 reasoning 后重试。
// 只匹配指向 reasoning 参数本身的错误，避免把 tool_choice/include 相关错误
// 误判为 reasoning 参数被拒。
func openaiSignatureReasoningRejected(res httpResult) bool {
	if res.Err != nil || (res.Status != 400 && res.Status != 422) {
		return false
	}
	param, code, message, raw := openaiSignatureErrorFields(res.Body)
	if param != "" {
		if strings.Contains(param, "reasoning") {
			return true
		}
		// 结构化 param 指向其他字段时，不再按 message 关键词猜测。
		return false
	}
	s := message + " " + code + " " + raw
	if strings.Contains(s, "reasoning.effort") {
		return true
	}
	if strings.Contains(s, "tool_choice") || strings.Contains(s, "tool choice") ||
		strings.Contains(s, "encrypted_content") || strings.Contains(s, "include") {
		return false
	}
	if !strings.Contains(s, "reasoning") {
		return false
	}
	for _, phrase := range []string{
		"unknown parameter", "unrecognized", "unknown field", "cannot find field",
		"extra inputs", "unsupported", "not support", "does not support",
		"doesn't support", "invalid value", "invalid_value", "invalid parameter",
		"invalid_parameter", "not allowed", "不支持",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}

func openaiSignatureErrorFields(body []byte) (param, code, message, raw string) {
	raw = strings.ToLower(string(body))
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return "", "", "", raw
	}
	errObj := getMap(root, "error")
	if errObj == nil {
		errObj = root
	}
	return strings.ToLower(strings.TrimSpace(getString(errObj, "param"))),
		strings.ToLower(strings.TrimSpace(getString(errObj, "code"))),
		strings.ToLower(strings.TrimSpace(getString(errObj, "message"))),
		raw
}

func (r *modelRun) openaiSignatureReplay(endpoint string, headers map[string]string, prompt string, parsed responsesResult, rawResult string, tamper bool, withReasoning bool) httpResult {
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
		openaiSignatureBody(r.job.model, input, "", withReasoning), r.timeout())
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
