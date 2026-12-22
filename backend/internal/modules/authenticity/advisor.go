package authenticity

import (
	"fmt"
	"regexp"
	"strings"

	"apiunit/internal/model"
)

// Claude Advisor Tool 测试：使用 Claude Messages API 的 beta 服务端工具，
// 让执行模型在生成过程中咨询更强的 advisor 模型。请求固定走 /v1/messages，
// 并附加 advisor-tool beta 请求头；任何非 200 响应都判定失败。
const (
	advisorCaseID = "advisor.claude"

	advisorDefaultToolType         = "advisor_20260301"
	advisorDefaultToolName         = "advisor"
	advisorDefaultModel            = "claude-opus-5-5"
	advisorDefaultMaxUses          = 3
	advisorDefaultAdvisorMaxTokens = 4096
	advisorDefaultMaxTokens        = 4096
	advisorDefaultBetaHeader       = "advisor-tool-2026-03-01"
	advisorDefaultAnthropicVersion = "2026-10-21"
	advisorDefaultPrompt           = "请先咨询 advisor：Go Worker Pool 优雅关闭的关键要点是什么？然后用不超过 3 条要点回答。"
)

var (
	advisorBetaRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:,[A-Za-z0-9._-]+)*$`)
	advisorVersionRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	advisorNameRe    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// normalizeAdvisorConfig 填充默认值并校验可调参数，避免非法或可变动的
// beta/version 参数直接作为请求头发送。
func normalizeAdvisorConfig(c *AdvisorConfig) error {
	c.ToolType = strings.TrimSpace(c.ToolType)
	if c.ToolType == "" {
		c.ToolType = advisorDefaultToolType
	}
	if len(c.ToolType) > 64 || !advisorNameRe.MatchString(c.ToolType) {
		return fmt.Errorf("Advisor Tool type 无效: %s", c.ToolType)
	}

	c.ToolName = strings.TrimSpace(c.ToolName)
	if c.ToolName == "" {
		c.ToolName = advisorDefaultToolName
	}
	if len(c.ToolName) > 64 || !advisorNameRe.MatchString(c.ToolName) {
		return fmt.Errorf("Advisor Tool name 无效: %s", c.ToolName)
	}

	c.AdvisorModel = strings.TrimSpace(c.AdvisorModel)
	if c.AdvisorModel == "" {
		c.AdvisorModel = advisorDefaultModel
	}
	if len(c.AdvisorModel) > 200 || strings.ContainsAny(c.AdvisorModel, "\r\n") {
		return fmt.Errorf("Advisor 模型名无效: %s", c.AdvisorModel)
	}

	if c.MaxUses < 0 {
		return fmt.Errorf("Advisor max_uses 不能为负数")
	}
	if c.MaxUses == 0 {
		c.MaxUses = advisorDefaultMaxUses
	}
	if c.MaxUses < 1 || c.MaxUses > 20 {
		return fmt.Errorf("Advisor max_uses 必须在 1-20 之间")
	}

	if c.AdvisorMaxTokens < 0 {
		return fmt.Errorf("Advisor max_tokens 不能为负数")
	}
	if c.AdvisorMaxTokens == 0 {
		c.AdvisorMaxTokens = advisorDefaultAdvisorMaxTokens
	}
	if c.AdvisorMaxTokens < 1024 || c.AdvisorMaxTokens > 32768 {
		return fmt.Errorf("Advisor max_tokens 必须在 1024-32768 之间")
	}

	if c.MaxTokens < 0 {
		return fmt.Errorf("Advisor 测试 max_tokens 不能为负数")
	}
	if c.MaxTokens == 0 {
		c.MaxTokens = advisorDefaultMaxTokens
	}
	if c.MaxTokens < 1024 || c.MaxTokens > 32768 {
		return fmt.Errorf("Advisor 测试 max_tokens 必须在 1024-32768 之间")
	}

	c.Prompt = strings.TrimSpace(c.Prompt)
	if c.Prompt == "" {
		c.Prompt = advisorDefaultPrompt
	}
	if len([]rune(c.Prompt)) > 8000 {
		return fmt.Errorf("Advisor 提示词不能超过 8000 个字符")
	}

	c.BetaHeader = normalizeAdvisorBeta(c.BetaHeader)
	if c.BetaHeader == "" {
		c.BetaHeader = advisorDefaultBetaHeader
	}
	if !advisorBetaRe.MatchString(c.BetaHeader) {
		return fmt.Errorf("Advisor anthropic-beta 无效: %s", c.BetaHeader)
	}

	c.AnthropicVersion = strings.TrimSpace(c.AnthropicVersion)
	if c.AnthropicVersion == "" {
		c.AnthropicVersion = advisorDefaultAnthropicVersion
	}
	if !advisorVersionRe.MatchString(c.AnthropicVersion) {
		return fmt.Errorf("Advisor anthropic-version 格式无效: %s", c.AnthropicVersion)
	}
	return nil
}

// normalizeAdvisorBeta 支持用户输入逗号分隔的多个 beta 值。
func normalizeAdvisorBeta(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, ",")
}

// DefaultAdvisorConfig 返回与后端校验保持一致的一组 Advisor Tool 默认参数，
// 供前端初始化表单，避免默认值在两处漂移。
func DefaultAdvisorConfig() AdvisorConfig {
	var c AdvisorConfig
	_ = normalizeAdvisorConfig(&c)
	return c
}

type advisorResponseInfo struct {
	ServerToolUses        int
	ResultFound           bool
	ResultKinds           []string
	ValidResults          int
	ResultKind            string
	ResultText            string
	EncryptedLength       int
	ResultStopReason      string
	ErrorResults          int
	ErrorCodes            []string
	ErrorCode             string
	InvalidRedacted       bool
	AdvisorIterationFound bool
	AdvisorModels         []string
	AdvisorInputTokens    int
	AdvisorOutputTokens   int
}

func parseAdvisorResponse(rawBody []byte, toolName string) (claudeResult, advisorResponseInfo) {
	parsed := parseClaude(rawBody)
	info := advisorResponseInfo{}
	raw := parsed.Raw
	if raw == nil {
		return parsed, info
	}
	for _, item := range getSlice(raw, "content") {
		block, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch getString(block, "type") {
		case "server_tool_use":
			name := getString(block, "name")
			if name == toolName || name == "advisor" {
				info.ServerToolUses++
			}
		case "advisor_tool_result":
			info.ResultFound = true
			content := getMap(block, "content")
			if content == nil {
				continue
			}
			kind := getString(content, "type")
			if kind != "" {
				info.ResultKinds = append(info.ResultKinds, kind)
			}
			if stop := getString(content, "stop_reason"); stop != "" {
				info.ResultStopReason = stop
			}
			switch kind {
			case "advisor_result":
				text := strings.TrimSpace(getString(content, "text"))
				if text != "" {
					info.ValidResults++
					info.ResultKind = kind
					info.ResultText = text
				} else if info.ResultKind == "" {
					info.ResultKind = kind
				}
			case "advisor_redacted_result":
				encrypted := getString(content, "encrypted_content")
				if encrypted != "" {
					info.ValidResults++
					info.ResultKind = kind
					info.EncryptedLength = len(encrypted)
				} else {
					info.InvalidRedacted = true
					if info.ResultKind == "" {
						info.ResultKind = kind
					}
				}
			case "advisor_tool_result_error":
				info.ErrorResults++
				code := getString(content, "error_code")
				if code == "" {
					code = "unknown"
				}
				info.ErrorCodes = append(info.ErrorCodes, code)
				info.ErrorCode = strings.Join(info.ErrorCodes, ",")
				if info.ResultKind == "" {
					info.ResultKind = kind
				}
			default:
				if info.ResultKind == "" {
					info.ResultKind = kind
				}
			}
		}
	}
	if usage := getMap(raw, "usage"); usage != nil {
		for _, item := range getSlice(usage, "iterations") {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			itype := getString(m, "type")
			if !strings.Contains(strings.ToLower(itype), "advisor") {
				continue
			}
			info.AdvisorIterationFound = true
			info.AdvisorInputTokens += getInt(m, "input_tokens")
			info.AdvisorOutputTokens += getInt(m, "output_tokens")
			if model := getString(m, "model"); model != "" && !containsString(info.AdvisorModels, model) {
				info.AdvisorModels = append(info.AdvisorModels, model)
			}
		}
	}
	return parsed, info
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (r *modelRun) runClaudeAdvisor() {
	cfg := r.cfg.Advisor
	headers := cloneHeaders(r.headers)
	headers["anthropic-version"] = cfg.AnthropicVersion
	headers["anthropic-beta"] = joinBeta(headers["anthropic-beta"], cfg.BetaHeader)

	// 当前 advisor_20260301 工具定义不再接受 max_tokens（会返回
	// "Extra inputs are not permitted"）；配置字段继续保留用于兼容旧配置。
	prompt := cfg.Prompt
	if cfg.ToolName != advisorDefaultToolName && prompt == advisorDefaultPrompt {
		prompt = strings.Replace(prompt, advisorDefaultToolName, cfg.ToolName, 1)
	}
	body := map[string]any{
		"model":      r.job.model,
		"max_tokens": cfg.MaxTokens,
		"tools": []any{map[string]any{
			"type":     cfg.ToolType,
			"name":     cfg.ToolName,
			"model":    cfg.AdvisorModel,
			"max_uses": cfg.MaxUses,
		}},
		"messages": []any{map[string]any{"role": "user", "content": prompt}},
	}

	res := r.postWithRetry(r.ctx, r.endpoint, headers, body, r.timeout())
	r.observe(res)
	parsed, info := parseAdvisorResponse(res.Body, cfg.ToolName)
	r.captureClaude(parsed, advisorCaseID)

	meta := map[string]any{
		"advisor":                 true,
		"advisorToolType":         cfg.ToolType,
		"advisorToolName":         cfg.ToolName,
		"advisorModel":            cfg.AdvisorModel,
		"advisorMaxUses":          cfg.MaxUses,
		"advisorMaxTokens":        cfg.AdvisorMaxTokens,
		"advisorMaxTokensSent":    false,
		"advisorRequestMaxTokens": cfg.MaxTokens,
		"advisorBeta":             cfg.BetaHeader,
		"advisorAnthropicVersion": cfg.AnthropicVersion,
		"advisorPrompt":           prompt,
		"advisorServerToolUses":   info.ServerToolUses,
		"advisorResultFound":      info.ResultFound,
		"advisorResultKind":       info.ResultKind,
		"advisorResultKinds":      info.ResultKinds,
		"advisorValidResults":     info.ValidResults,
		"advisorErrorResults":     info.ErrorResults,
		"advisorErrorCode":        info.ErrorCode,
		"advisorIterationFound":   info.AdvisorIterationFound,
		"advisorIterationModels":  info.AdvisorModels,
		"advisorIterationInput":   info.AdvisorInputTokens,
		"advisorIterationOutput":  info.AdvisorOutputTokens,
	}

	ad1 := CheckReport{
		ID: "AD1", Group: GroupAdvisor, Name: "Advisor Tool 请求返回 HTTP 200",
		Weight: WeightHard, CaseID: advisorCaseID, DurationMs: int64(res.LatencyMs),
	}
	switch {
	case res.Err != nil:
		ad1.Status = StatusFail
		ad1.Evidence = "网络错误: " + res.Err.Error()
		r.setRunError("Advisor Tool 网络错误: " + res.Err.Error())
	case res.Status != 200:
		ad1.Status = StatusFail
		ad1.Evidence = fmt.Sprintf("HTTP %d %s", res.Status, truncateText(strings.TrimSpace(string(res.Body)), 300))
		if res.Status == 401 || res.Status == 403 || res.Status == 404 || res.Status == 429 || res.Status >= 500 {
			r.setRunError(fmt.Sprintf("Advisor Tool 上游返回 HTTP %d，无法完成检测", res.Status))
		}
	default:
		ad1.Status = StatusPass
		ad1.Evidence = "HTTP 200"
	}
	if ad1.Status != StatusPass {
		// 非 200 一律失败，不再根据错误响应体推断其它结论。
		r.add(ad1)
		r.recordExtra(res, advisorCaseID, "Claude Advisor Tool", GroupAdvisor, parsed.Text, meta, ad1)
		return
	}

	contentLen := len(parsed.Content)
	messageOK := getString(parsed.Raw, "type") == "message" && contentLen > 0
	ad2Status := StatusFail
	ad2Evidence := fmt.Sprintf("type=%q content_blocks=%d", getString(parsed.Raw, "type"), contentLen)
	if messageOK {
		ad2Status = StatusPass
		ad2Evidence = fmt.Sprintf("type=message content_blocks=%d model=%s", contentLen, parsed.Model)
	}

	used := info.ServerToolUses > 0 || info.ResultFound || info.AdvisorIterationFound
	ad3Status := boolStatus(used, "响应中未检测到 advisor 工具调用/结果", "已检测到 advisor 工具调用")
	ad3Evidence := fmt.Sprintf("server_tool_use=%d advisor_tool_result=%t advisor_iteration=%t",
		info.ServerToolUses, info.ResultFound, info.AdvisorIterationFound)
	if len(info.AdvisorModels) > 0 {
		ad3Evidence += " models=" + strings.Join(info.AdvisorModels, ",")
	}

	ad4 := CheckReport{
		ID: "AD4", Group: GroupAdvisor, Name: "Advisor Tool 返回有效结果",
		Weight: WeightCapability, CaseID: advisorCaseID,
	}
	switch {
	case info.ValidResults > 0:
		ad4.Status = StatusPass
		if info.ResultKind == "advisor_result" {
			ad4.Evidence = fmt.Sprintf("有效结果 %d 个；advisor_result text=%s",
				info.ValidResults, truncateText(info.ResultText, 180))
		} else {
			ad4.Evidence = fmt.Sprintf("有效结果 %d 个；%s encrypted_len=%d",
				info.ValidResults, info.ResultKind, info.EncryptedLength)
		}
		if info.ErrorResults > 0 {
			ad4.Evidence += fmt.Sprintf("；另有 %d 个 advisor 错误（%s）", info.ErrorResults, info.ErrorCode)
		}
	case info.InvalidRedacted:
		ad4.Status = StatusFail
		ad4.Evidence = "advisor_redacted_result 缺少 encrypted_content"
	case info.ErrorResults > 0:
		ad4.Status = StatusFail
		ad4.Evidence = "advisor 返回错误: " + info.ErrorCode
	case info.ResultFound:
		ad4.Status = StatusFail
		ad4.Evidence = "advisor_tool_result 没有有效结果，kind=" + strings.Join(info.ResultKinds, ",")
	case info.AdvisorIterationFound:
		ad4.Status = StatusPass
		ad4.Evidence = fmt.Sprintf("usage.iterations advisor_message input=%d output=%d",
			info.AdvisorInputTokens, info.AdvisorOutputTokens)
	default:
		ad4.Status = StatusNA
		ad4.Evidence = "未观察到 advisor 结果块或 advisor_message 记录"
	}
	if info.ResultStopReason != "" {
		ad4.Evidence += "；stop_reason=" + info.ResultStopReason
	}

	textLen := len(strings.TrimSpace(parsed.Text))
	ad5Status := boolStatus(textLen > 0, "最终助手文本为空", truncateText(parsed.Text, 200))
	ad5Evidence := truncateText(parsed.Text, 200)
	if parsed.StopReason != "" {
		ad5Evidence += "；stop_reason=" + parsed.StopReason
	}

	ad6 := CheckReport{
		ID: "AD6", Group: GroupAdvisor, Name: "usage 记录 advisor 子推理",
		Weight: WeightMetadata, CaseID: advisorCaseID,
	}
	if info.AdvisorIterationFound {
		ad6.Status = StatusPass
		ad6.Evidence = fmt.Sprintf("advisor_message input=%d output=%d models=%s",
			info.AdvisorInputTokens, info.AdvisorOutputTokens, strings.Join(info.AdvisorModels, ","))
	} else if used {
		ad6.Status = StatusWarn
		ad6.Evidence = "响应未包含 usage.iterations 中的 advisor_message"
	} else {
		ad6.Status = StatusNA
		ad6.Evidence = "未触发 advisor 子推理"
	}

	checks := []CheckReport{
		ad1,
		{
			ID: "AD2", Group: GroupAdvisor, Name: "响应符合 Messages API 消息结构",
			Status: ad2Status, Weight: WeightMetadata, Evidence: ad2Evidence, CaseID: advisorCaseID,
		},
		{
			ID: "AD3", Group: GroupAdvisor, Name: "实际调用 Advisor Tool",
			Status: ad3Status, Weight: WeightCapability, Evidence: ad3Evidence, CaseID: advisorCaseID,
		},
		ad4,
		{
			ID: "AD5", Group: GroupAdvisor, Name: "最终回答非空",
			Status: ad5Status, Weight: WeightSoft, Evidence: ad5Evidence, CaseID: advisorCaseID,
		},
		ad6,
	}
	r.add(checks...)
	r.recordExtra(res, advisorCaseID, "Claude Advisor Tool", GroupAdvisor, parsed.Text, meta, checks...)
}

// runAdvisorCheck 根据协议选择执行 Advisor Tool 测试；非 Claude 协议明确记为 N/A。
func (r *modelRun) runAdvisorCheck() {
	if r.protocolName != model.ProtocolClaude {
		r.add(CheckReport{
			ID: "AD0", Group: GroupAdvisor, Name: "Advisor Tool 仅支持 Claude 协议",
			Status: StatusNA, Weight: WeightSoft,
			Evidence: fmt.Sprintf("当前协议=%s，跳过 Advisor Tool 测试", r.protocolName),
		})
		return
	}
	r.runClaudeAdvisor()
}
