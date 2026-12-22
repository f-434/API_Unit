package authenticity

import (
	"fmt"
	"strings"
	"time"

	"apiunit/internal/model"
)

const (
	builtinToolDefaultPrompt   = "Use the built-in code execution tool to calculate the sum of squares of integers from 1 through 987. Output only the integer."
	builtinToolDefaultExpected = "320988850"
	builtinToolDefaultMaxToken = 2048
	builtinToolDefaultTimeout  = 300000
	builtinToolCaseID          = "builtin.code"
	builtinToolName            = "内置工具调用：代码执行"
	// Claude 内置代码执行沙箱偶尔在 HTTP 200 响应里返回
	// bash_code_execution_tool_result_error(too_many_requests)，
	// 此时执行输出为空，重试整个请求通常可以恢复。
	builtinClaudeCodeToolRetries = 2
)

// claudeBuiltinToolVersions 按官方文档从新到旧排列；均不需要 beta header。
var claudeBuiltinToolVersions = []string{
	"code_execution_20260521",
	"code_execution_20260120",
	"code_execution_20250825",
}

// DefaultBuiltinToolConfig 返回内置工具调用的默认参数，供前端与定时任务复用。
func DefaultBuiltinToolConfig() BuiltinToolConfig {
	level := intelThinkLow
	return BuiltinToolConfig{
		Prompt:        builtinToolDefaultPrompt,
		Expected:      builtinToolDefaultExpected,
		MaxTokens:     builtinToolDefaultMaxToken,
		ThinkingLevel: &level,
		TimeoutMs:     builtinToolDefaultTimeout,
	}
}

func normalizeBuiltinToolConfig(c *BuiltinToolConfig) error {
	rawPrompt := strings.TrimSpace(c.Prompt)
	rawExpected := strings.TrimSpace(c.Expected)
	if rawPrompt == "" {
		rawPrompt = builtinToolDefaultPrompt
	}
	if rawExpected == "" {
		rawExpected = builtinToolDefaultExpected
	}
	if len([]rune(rawPrompt)) > 4000 {
		return fmt.Errorf("内置工具调用提示词不能超过 4000 个字符")
	}
	if len([]rune(rawExpected)) > 200 {
		return fmt.Errorf("内置工具调用期望结果不能超过 200 个字符")
	}
	c.Prompt = rawPrompt
	c.Expected = rawExpected
	if c.MaxTokens <= 0 {
		c.MaxTokens = builtinToolDefaultMaxToken
	}
	if c.MaxTokens < 256 || c.MaxTokens > 8192 {
		return fmt.Errorf("内置工具调用输出上限必须在 256-8192 之间")
	}
	if c.ThinkingLevel == nil {
		level := intelThinkLow
		c.ThinkingLevel = &level
	} else {
		level, err := normalizeIntelThinkingLevel(*c.ThinkingLevel)
		if err != nil {
			return fmt.Errorf("内置工具调用思考等级只能是 low / medium / high / max，或留空使用模型默认")
		}
		c.ThinkingLevel = &level
	}
	if c.TimeoutMs <= 0 {
		c.TimeoutMs = builtinToolDefaultTimeout
	}
	if c.TimeoutMs < 1000 || c.TimeoutMs > 900000 {
		return fmt.Errorf("内置工具调用超时必须在 1-900 秒之间")
	}
	return nil
}

func builtinThinkingLevel(cfg BuiltinToolConfig) string {
	if cfg.ThinkingLevel == nil {
		return intelThinkLow
	}
	return strings.TrimSpace(*cfg.ThinkingLevel)
}

func (r *modelRun) builtinToolTimeout() time.Duration {
	d := time.Duration(r.cfg.BuiltinTool.TimeoutMs) * time.Millisecond
	if d <= 0 {
		d = 5 * time.Minute
	}
	return d
}

func (r *modelRun) runBuiltinTool() {
	switch r.protocolName {
	case model.ProtocolClaude:
		r.builtinClaudeCode()
	case model.ProtocolGemini:
		r.builtinGeminiCode()
	default:
		r.builtinOpenAICode()
	}
}

func (r *modelRun) builtinGeminiCode() {
	cfg := r.cfg.BuiltinTool
	gen := map[string]any{"maxOutputTokens": cfg.MaxTokens}
	applyGeminiIntelThinking(gen, r.job.model, builtinThinkingLevel(cfg))
	body := map[string]any{
		"contents": []any{map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": cfg.Prompt}},
		}},
		"tools":            []any{map[string]any{"codeExecution": map[string]any{}}},
		"generationConfig": gen,
	}
	notes := []string{}
	res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.builtinToolTimeout())
	if res.Err == nil && (res.Status == 400 || res.Status == 422) && intelThinkingParamRejected(res.Body) {
		if _, ok := gen["thinkingConfig"]; ok {
			delete(gen, "thinkingConfig")
			notes = append(notes, "思考参数被拒绝，已回退为不指定")
			res = r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.builtinToolTimeout())
		}
	}
	r.observe(res)
	parsed := parseGemini(res.Body)
	r.captureGemini(parsed)
	if skip, reason := builtinUnsupportedReason(res, r.protocolName); skip {
		r.builtinSkipped(res, "内置工具调用：Gemini codeExecution", reason)
		return
	}
	if failed, reason := builtinUpstreamFailure(res); failed {
		r.builtinFailedProbe(res, "内置工具调用：Gemini codeExecution", reason)
		return
	}
	outputs := make([]string, 0, len(parsed.CodeExecutionResults))
	outcomes := make([]string, 0, len(parsed.CodeExecutionResults))
	for _, result := range parsed.CodeExecutionResults {
		if result.Output != "" {
			outputs = append(outputs, result.Output)
		}
		outcomes = append(outcomes, result.Outcome)
	}
	toolInvoked := len(parsed.ExecutableCode) > 0 || len(parsed.CodeExecutionResults) > 0
	evidence := fmt.Sprintf("executableCode=%d codeExecutionResult=%d outcomes=%v",
		len(parsed.ExecutableCode), len(parsed.CodeExecutionResults), outcomes)
	if parsed.FinishReason == "MAX_TOKENS" {
		evidence += "；finishReason=MAX_TOKENS"
	}
	if len(notes) > 0 {
		evidence += "；" + strings.Join(notes, "；")
	}
	checks := r.builtinCodeChecks(res, toolInvoked, evidence, strings.Join(outputs, "\n"), r.lastText, "")
	r.add(checks...)
	r.record(res, builtinToolCaseID, "内置工具调用：Gemini codeExecution", GroupHosted, r.lastText, checks...)
}

func (r *modelRun) builtinClaudeCode() {
	cfg := r.cfg.BuiltinTool
	body := map[string]any{
		"model":      r.job.model,
		"max_tokens": cfg.MaxTokens,
		"messages":   []any{map[string]any{"role": "user", "content": cfg.Prompt}},
	}
	thinkingApplied := applyClaudeIntelThinking(body, r.job.model, builtinThinkingLevel(cfg), cfg.MaxTokens)
	notes := []string{}
	usedVersion := ""
	userMessages := []any{map[string]any{"role": "user", "content": cfg.Prompt}}
	body["messages"] = userMessages
	var res httpResult
	var parsed claudeResult
	for i, version := range claudeBuiltinToolVersions {
		usedVersion = version
		body["tools"] = []any{map[string]any{"type": version, "name": "code_execution"}}
		nextVersion := false
		for attempt := 0; attempt <= builtinClaudeCodeToolRetries; attempt++ {
			delete(body, "container")
			body["messages"] = userMessages
			res = r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.builtinToolTimeout())
			if res.Err == nil && (res.Status == 400 || res.Status == 422) && thinkingApplied && intelThinkingParamRejected(res.Body) {
				delete(body, "thinking")
				delete(body, "output_config")
				thinkingApplied = false
				notes = append(notes, "思考参数被拒绝，已回退为不指定")
				res = r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.builtinToolTimeout())
			}
			if res.Err == nil && (res.Status == 400 || res.Status == 404 || res.Status == 422) &&
				claudeToolVersionRejected(res.Body) && i < len(claudeBuiltinToolVersions)-1 {
				notes = append(notes, version+" 被拒绝，回退旧版本")
				nextVersion = true
				break
			}
			parsed = parseClaude(res.Body)
			// pause_turn：按官方要求把暂停响应原样追加为 assistant 消息后继续请求，
			// 并复用响应返回的 container id。
			messages := userMessages
			for pause := 0; parsed.StopReason == "pause_turn" && res.Err == nil && res.statusOK() && pause < 4; pause++ {
				content := getSlice(parsed.Raw, "content")
				if len(content) == 0 {
					break
				}
				messages = append(append([]any(nil), messages...), map[string]any{"role": "assistant", "content": content})
				body["messages"] = messages
				if container := getMap(parsed.Raw, "container"); container != nil {
					if id := getString(container, "id"); id != "" {
						body["container"] = id
					}
				}
				res = r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.builtinToolTimeout())
				if res.Err != nil || !res.statusOK() {
					break
				}
				next := parseClaude(res.Body)
				mergeClaudeResults(&parsed, next)
				notes = append(notes, fmt.Sprintf("pause_turn 续传 %d", pause+1))
			}
			reason := claudeCodeToolRetryReason(parsed)
			if reason == "" || res.Err != nil || !res.statusOK() || attempt == builtinClaudeCodeToolRetries {
				break
			}
			delay := r.builtinCodeRetryDelay(attempt)
			notes = append(notes, fmt.Sprintf("code_execution 返回 %s，%dms 后重试 %d/%d",
				reason, delay.Milliseconds(), attempt+1, builtinClaudeCodeToolRetries))
			select {
			case <-time.After(delay):
			case <-r.ctx.Done():
			}
			if r.ctx.Err() != nil {
				break
			}
		}
		if nextVersion {
			continue
		}
		break
	}
	r.observe(res)
	r.captureClaude(parsed, builtinToolCaseID)
	if skip, reason := builtinUnsupportedReason(res, r.protocolName); skip {
		r.builtinSkipped(res, "内置工具调用：Claude code_execution", reason)
		return
	}
	if failed, reason := builtinUpstreamFailure(res); failed {
		r.builtinFailedProbe(res, "内置工具调用：Claude code_execution", reason)
		return
	}
	toolUseCount := 0
	for _, use := range parsed.ServerToolUses {
		if strings.Contains(strings.ToLower(use.Name), "code_execution") {
			toolUseCount++
		}
	}
	outputs := make([]string, 0, len(parsed.CodeResults))
	codes := make([]string, 0, len(parsed.CodeResults))
	errCodes := make([]string, 0, len(parsed.CodeResults))
	for _, result := range parsed.CodeResults {
		text := result.Stdout
		if result.Stderr != "" {
			if text != "" {
				text += "\n"
			}
			text += result.Stderr
		}
		if text != "" {
			outputs = append(outputs, text)
		}
		if result.HasReturn {
			codes = append(codes, fmt.Sprintf("%d", result.ReturnCode))
		}
		if result.OutcomeError != "" {
			errCodes = append(errCodes, result.OutcomeError)
		}
	}
	toolInvoked := toolUseCount > 0 || len(parsed.CodeResults) > 0
	evidence := fmt.Sprintf("tool_type=%s server_tool_use=%d result=%d return_codes=%v error_codes=%v",
		usedVersion, toolUseCount, len(parsed.CodeResults), codes, errCodes)
	if parsed.StopReason == "pause_turn" {
		evidence += "；stop_reason=pause_turn（续传未结束）"
	}
	if len(notes) > 0 {
		evidence += "；" + strings.Join(notes, "；")
	}
	checks := r.builtinCodeChecks(res, toolInvoked, evidence, strings.Join(outputs, "\n"), r.lastText, "")
	r.add(checks...)
	r.record(res, builtinToolCaseID, "内置工具调用：Claude code_execution", GroupHosted, r.lastText, checks...)
}

// claudeCodeToolRetryReason 仅在代码执行工具全部返回瞬时错误、且没有任何
// 执行输出时才返回可重试的错误码；混合结果或工具正常执行时不重试。
func claudeCodeToolRetryReason(parsed claudeResult) string {
	if len(parsed.CodeResults) == 0 {
		return ""
	}
	reason := ""
	for _, result := range parsed.CodeResults {
		if result.Stdout != "" || result.Stderr != "" || result.HasReturn || result.OutcomeError == "" {
			return ""
		}
		switch strings.ToLower(result.OutcomeError) {
		case "too_many_requests", "overloaded", "rate_limited", "unavailable",
			"internal_error", "service_unavailable", "timeout",
			"execution_time_exceeded", "sample_timeout":
			reason = result.OutcomeError
		default:
			return ""
		}
	}
	return reason
}

func (r *modelRun) builtinCodeRetryDelay(attempt int) time.Duration {
	base := r.cfg.Retry.BackoffMs
	if base <= 0 {
		base = 800
	}
	max := r.cfg.Retry.MaxBackoffMs
	if max <= 0 {
		max = 5000
	}
	delay := base
	for i := 0; i < attempt; i++ {
		delay *= 2
		if delay >= max {
			delay = max
			break
		}
	}
	if delay > max {
		delay = max
	}
	return time.Duration(delay) * time.Millisecond
}

func (r *modelRun) builtinOpenAICode() {
	cfg := r.cfg.BuiltinTool
	endpoint, err := resolveEndpoint(r.job.target, r.job.spec, model.ProtocolOpenAI, r.job.model, "responses")
	if err != nil {
		r.add(CheckReport{
			ID: "BT1", Group: GroupHosted, Name: "Responses 端点解析", Status: StatusFail,
			Weight: WeightHard, Evidence: err.Error(), CaseID: builtinToolCaseID,
		})
		return
	}
	headers := authHeaders(r.job.target, r.job.spec, model.ProtocolOpenAI, endpoint)
	body := map[string]any{
		"model": r.job.model,
		"input": cfg.Prompt,
		"tools": []any{map[string]any{
			"type":      "code_interpreter",
			"container": map[string]any{"type": "auto"},
		}},
		"tool_choice": "required",
		"include":     []any{"code_interpreter_call.outputs"},
	}
	if cfg.MaxTokens > 0 {
		body["max_output_tokens"] = cfg.MaxTokens
	}
	if level := builtinThinkingLevel(cfg); level != "" && isOpenAIReasoningName(r.job.model) {
		effort := level
		if effort == intelThinkMax {
			effort = intelThinkHigh
		}
		body["reasoning"] = map[string]any{"effort": effort}
	}
	notes := []string{}
	var res httpResult
	for i := 0; i < 4; i++ {
		res = r.postWithRetry(r.ctx, endpoint, headers, body, r.builtinToolTimeout())
		if res.Err != nil || (res.Status != 400 && res.Status != 422) {
			break
		}
		low := strings.ToLower(string(res.Body))
		changed := false
		if _, ok := body["tool_choice"]; ok && errorMentionsToolChoice(low) {
			body["tool_choice"] = "auto"
			notes = append(notes, "tool_choice=required 被拒绝，已回退 auto")
			changed = true
		} else if _, ok := body["include"]; ok && strings.Contains(low, "include") {
			delete(body, "include")
			notes = append(notes, "include 被拒绝，已移除")
			changed = true
		} else if _, ok := body["reasoning"]; ok && intelThinkingParamRejected(res.Body) {
			delete(body, "reasoning")
			notes = append(notes, "reasoning 参数被拒绝，已回退为不指定")
			changed = true
		}
		if !changed {
			break
		}
	}
	r.observe(res)
	parsed := parseResponses(res.Body)
	r.captureResponses(parsed)
	if skip, reason := builtinUnsupportedReason(res, r.protocolName); skip {
		r.builtinSkipped(res, "内置工具调用：OpenAI code_interpreter", reason)
		return
	}
	if failed, reason := builtinUpstreamFailure(res); failed {
		r.builtinFailedProbe(res, "内置工具调用：OpenAI code_interpreter", reason)
		return
	}
	outputs := make([]string, 0, len(parsed.CodeCalls))
	statuses := make([]string, 0, len(parsed.CodeCalls))
	for _, call := range parsed.CodeCalls {
		outputs = append(outputs, call.Outputs...)
		statuses = append(statuses, call.Status)
	}
	toolInvoked := len(parsed.CodeCalls) > 0
	evidence := fmt.Sprintf("code_interpreter_call=%d statuses=%v", len(parsed.CodeCalls), statuses)
	if len(notes) > 0 {
		evidence += "；" + strings.Join(notes, "；")
	}
	execNA := ""
	if toolInvoked && len(outputs) == 0 {
		execNA = "响应包含 code_interpreter_call 但未返回 outputs（include 可能未生效）"
	}
	checks := r.builtinCodeChecks(res, toolInvoked, evidence, strings.Join(outputs, "\n"), r.lastText, execNA)
	r.add(checks...)
	r.record(res, builtinToolCaseID, "内置工具调用：OpenAI code_interpreter", GroupHosted, r.lastText, checks...)
}

func (r *modelRun) builtinSkipped(res httpResult, caseName, reason string) {
	check := CheckReport{
		ID: "BT1", Group: GroupHosted, Name: "内置工具调用可执行",
		Status: StatusNA, Weight: WeightHard, Evidence: reason,
		CaseID: builtinToolCaseID, DurationMs: int64(res.LatencyMs),
	}
	r.add(check)
	r.record(res, builtinToolCaseID, caseName, GroupHosted, r.lastText, check)
}

func (r *modelRun) builtinFailedProbe(res httpResult, caseName, reason string) {
	r.setRunError(reason)
	checks := []CheckReport{
		{
			ID: "BT1", Group: GroupHosted, Name: "代码执行请求返回 HTTP 200",
			Status: StatusFail, Weight: WeightHard, Evidence: reason,
			CaseID: builtinToolCaseID, DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "BT2", Group: GroupHosted, Name: "实际调用了内置代码执行工具",
			Status: StatusNA, Weight: WeightHard, Evidence: "上游不可用，未执行工具调用判定", CaseID: builtinToolCaseID,
		},
		{
			ID: "BT3", Group: GroupHosted, Name: "代码执行结果包含期望结果",
			Status: StatusNA, Weight: WeightHard, Evidence: "上游不可用，未执行工具调用判定", CaseID: builtinToolCaseID,
		},
		{
			ID: "BT4", Group: GroupHosted, Name: "最终回答包含期望结果",
			Status: StatusNA, Weight: WeightHard, Evidence: "上游不可用，未执行工具调用判定", CaseID: builtinToolCaseID,
		},
	}
	r.add(checks...)
	r.record(res, builtinToolCaseID, caseName, GroupHosted, r.lastText, checks...)
}

func (r *modelRun) builtinCodeChecks(res httpResult, toolInvoked bool, toolEvidence, execOutput, finalText, execNA string) []CheckReport {
	expected := r.cfg.BuiltinTool.Expected
	httpStatus := StatusPass
	httpEvidence := fmt.Sprintf("HTTP %d", res.Status)
	if res.Err != nil {
		httpStatus = StatusFail
		httpEvidence = "网络错误: " + res.Err.Error()
	} else if !res.statusOK() {
		httpStatus = StatusFail
		httpEvidence += " " + truncateText(strings.TrimSpace(string(res.Body)), 300)
	}
	toolStatus := boolStatus(toolInvoked, "未检测到内置代码执行工具调用", toolEvidence)
	execOK := builtinMatchesExpected(execOutput, expected)
	execEvidence := fmt.Sprintf("expected=%s output=%s", expected, truncateText(execOutput, 240))
	execStatus := boolStatus(execOK, "执行输出未匹配 "+expected, "执行输出匹配 "+expected)
	if execNA != "" {
		execStatus = StatusNA
		execEvidence = execNA
	}
	finalOK := builtinMatchesExpected(finalText, expected)
	return []CheckReport{
		{
			ID: "BT1", Group: GroupHosted, Name: "代码执行请求返回 HTTP 200",
			Status: httpStatus, Weight: WeightHard, Evidence: httpEvidence,
			CaseID: builtinToolCaseID, DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "BT2", Group: GroupHosted, Name: "实际调用了内置代码执行工具",
			Status: toolStatus, Weight: WeightHard, Evidence: toolEvidence, CaseID: builtinToolCaseID,
		},
		{
			ID: "BT3", Group: GroupHosted, Name: "代码执行结果包含期望结果",
			Status: execStatus, Weight: WeightHard, Evidence: execEvidence, CaseID: builtinToolCaseID,
		},
		{
			ID: "BT4", Group: GroupHosted, Name: "最终回答包含期望结果",
			Status: boolStatus(finalOK, "最终回答未匹配 "+expected, "最终回答匹配 "+expected),
			Weight: WeightHard, Evidence: truncateText(finalText, 240), CaseID: builtinToolCaseID,
		},
	}
}

// builtinUnsupportedReason 只把“渠道未提供 Responses API / 工具本身不被支持”
// 记为 N/A；网络、鉴权、限流和 5xx 仍按失败处理，避免掩盖连通性问题。
func builtinUnsupportedReason(res httpResult, protocolName model.Protocol) (bool, string) {
	if res.Status == 0 {
		return false, ""
	}
	low := strings.ToLower(string(res.Body))
	if protocolName == model.ProtocolOpenAI {
		if res.Status == 405 {
			return true, "渠道未提供 Responses API（HTTP 405），OpenAI 内置 code_interpreter 仅支持 /v1/responses"
		}
		if res.Status == 404 {
			if strings.Contains(low, "model_not_found") ||
				(strings.Contains(low, "model") && strings.Contains(low, "not found")) {
				return false, ""
			}
			return true, "渠道未提供 Responses API（HTTP 404），OpenAI 内置 code_interpreter 仅支持 /v1/responses"
		}
		if res.Status == 400 || res.Status == 422 {
			if strings.Contains(low, "responses") || strings.Contains(low, "endpoint") ||
				strings.Contains(low, "invalid url") || strings.Contains(low, "unsupported api") {
				return true, "渠道未提供可用的 Responses API: " + truncateText(strings.TrimSpace(string(res.Body)), 240)
			}
		}
	}
	if res.Status == 400 || res.Status == 404 || res.Status == 405 || res.Status == 422 {
		mentionsTool := strings.Contains(low, "code_interpreter") ||
			strings.Contains(low, "code_execution") || strings.Contains(low, "codeexecution") ||
			strings.Contains(low, "code execution")
		unsupported := strings.Contains(low, "not supported") || strings.Contains(low, "unsupported") ||
			strings.Contains(low, "unknown") || strings.Contains(low, "invalid") ||
			strings.Contains(low, "not found") || strings.Contains(low, "does not support") ||
			strings.Contains(low, "not available") || strings.Contains(low, "unexpected value") ||
			strings.Contains(low, "expected one of") || strings.Contains(low, "must be one of")
		if mentionsTool && unsupported {
			return true, "上游不支持该内置代码执行工具: " + truncateText(strings.TrimSpace(string(res.Body)), 240)
		}
	}
	return false, ""
}

func builtinUpstreamFailure(res httpResult) (bool, string) {
	if res.Err != nil {
		return true, "网络错误: " + res.Err.Error()
	}
	if res.Status == 400 && isAuthFailureBody(res.Body) {
		return true, "上游鉴权失败（HTTP 400）"
	}
	switch res.Status {
	case 401, 403, 404, 408, 429:
		return true, fmt.Sprintf("上游返回 HTTP %d", res.Status)
	}
	if res.Status >= 500 {
		return true, fmt.Sprintf("上游返回 HTTP %d", res.Status)
	}
	return false, ""
}

func errorMentionsToolChoice(low string) bool {
	return strings.Contains(low, "tool_choice") || strings.Contains(low, "tool choice") || strings.Contains(low, "tool-choice")
}

func claudeToolVersionRejected(body []byte) bool {
	low := strings.ToLower(string(body))
	if !strings.Contains(low, "code_execution") && !strings.Contains(low, "tool") {
		return false
	}
	for _, kw := range []string{
		"invalid", "unknown", "not supported", "unsupported", "not found", "does not support",
		"unexpected value", "unrecognized", "must be one of", "expected one of",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func mergeClaudeResults(dst *claudeResult, src claudeResult) {
	dst.Text += src.Text
	dst.ServerToolUses = append(dst.ServerToolUses, src.ServerToolUses...)
	dst.CodeResults = append(dst.CodeResults, src.CodeResults...)
	dst.Thinking = append(dst.Thinking, src.Thinking...)
	dst.Signatures = append(dst.Signatures, src.Signatures...)
	if src.StopReason != "" {
		dst.StopReason = src.StopReason
	}
	if src.Model != "" {
		dst.Model = src.Model
	}
	if src.ID != "" {
		dst.ID = src.ID
	}
	if src.Raw != nil {
		dst.Raw = src.Raw
	}
	if src.Usage.Reported {
		dst.Usage.Prompt += src.Usage.Prompt
		dst.Usage.Completion += src.Usage.Completion
		dst.Usage.Total += src.Usage.Total
		dst.Usage.Cached += src.Usage.Cached
		dst.Usage.CacheWrite += src.Usage.CacheWrite
		dst.Usage.Reasoning += src.Usage.Reasoning
		dst.Usage.Reported = true
	}
}

func builtinMatchesExpected(text, expected string) bool {
	text = strings.TrimSpace(text)
	expected = strings.TrimSpace(expected)
	if text == "" || expected == "" {
		return false
	}
	if isPlainDigits(stripNumericSeparators(expected)) {
		target := stripNumericSeparators(expected)
		normalized := stripNumericSeparators(text)
		return containsStandaloneDigits(normalized, target)
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(expected))
}

func stripNumericSeparators(s string) string {
	replacer := strings.NewReplacer(",", "", "_", "", " ", "", "\t", "", "\n", "", "\r", "", "\u00a0", "")
	return replacer.Replace(s)
}

func isPlainDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func containsStandaloneDigits(text, digits string) bool {
	if digits == "" {
		return false
	}
	for offset := 0; offset <= len(text)-len(digits); {
		idx := strings.Index(text[offset:], digits)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(digits)
		beforeOK := start == 0 || text[start-1] < '0' || text[start-1] > '9'
		afterOK := end == len(text) || text[end] < '0' || text[end] > '9'
		if beforeOK && afterOK {
			return true
		}
		offset = start + 1
	}
	return false
}
