package authenticity

import (
	"fmt"
	"strings"
)

// 智力测试的统一思考等级。各协议参数差异较大，集中在这里映射，避免
// SVG / 数学题以及不同协议分支各自维护一套规则。

const (
	intelThinkLow    = "low"
	intelThinkMedium = "medium"
	intelThinkHigh   = "high"
	intelThinkMax    = "max"
)

// normalizeIntelThinkingLevel 规范化思考等级；空值或 default/auto 表示
// 不指定，保持上游模型默认行为。
func normalizeIntelThinkingLevel(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "default", "auto":
		return "", nil
	case intelThinkLow, intelThinkMedium, intelThinkHigh, intelThinkMax:
		return s, nil
	default:
		return "", fmt.Errorf("智力测试思考等级只能是 low / medium / high / max，或留空使用模型默认")
	}
}

// claudeIntelSupportsThinking 判断 Claude 模型是否支持 extended thinking。
// Claude 3.x（除 3.7）及更早模型不支持，避免发送必被拒绝的 thinking 参数。
func claudeIntelSupportsThinking(modelName string) bool {
	if claudeAdaptive(modelName) {
		return true
	}
	n := normalizeModel(modelName)
	if strings.HasPrefix(n, "claude-3-7") {
		return true
	}
	if strings.HasPrefix(n, "claude-3") || strings.HasPrefix(n, "claude-2") ||
		strings.HasPrefix(n, "claude-instant") {
		return false
	}
	return strings.Contains(n, "claude")
}

// applyClaudeIntelThinking 为 Claude 请求体写入思考参数。
// adaptive 模型使用 thinking.adaptive + output_config.effort；旧模型使用
// thinking.enabled + budget_tokens。开启思考时移除 temperature（扩展思考要求）。
func applyClaudeIntelThinking(body map[string]any, modelName, level string, maxTokens int) bool {
	if level == "" || !claudeIntelSupportsThinking(modelName) {
		return false
	}
	delete(body, "temperature")
	if claudeAdaptive(modelName) {
		body["thinking"] = map[string]any{"type": "adaptive"}
		body["output_config"] = map[string]any{"effort": level}
		return true
	}
	maxOut := maxTokens
	if v, ok := body["max_tokens"].(int); ok && v > 0 {
		maxOut = v
	}
	if maxOut < 2048 {
		// 至少保留 1024 给思考、1024 给正文，避免 budget 占满输出上限。
		maxOut = 2048
		body["max_tokens"] = maxOut
	}
	budget := claudeIntelThinkingBudget(level)
	if budget > maxOut-1024 {
		budget = maxOut - 1024
	}
	if budget < 1024 {
		budget = 1024
	}
	body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
	return true
}

func claudeIntelThinkingBudget(level string) int {
	switch level {
	case intelThinkLow:
		return 1024
	case intelThinkMedium:
		return 2048
	case intelThinkHigh:
		return 4096
	case intelThinkMax:
		return 8192
	default:
		return 1024
	}
}

// applyOpenAIIntelThinking 为 OpenAI 推理模型写入 reasoning_effort。
// 非推理模型不写该参数；max 映射为上游普遍支持的 high。
func applyOpenAIIntelThinking(body map[string]any, modelName, level string) bool {
	if level == "" || !isOpenAIReasoningName(modelName) {
		return false
	}
	effort := level
	if effort == intelThinkMax {
		effort = intelThinkHigh
	}
	body["reasoning_effort"] = effort
	return true
}

// applyGeminiIntelThinking 为 Gemini generationConfig 写入 thinkingConfig。
// Gemini 3.x 使用 thinkingLevel，2.5 系列使用 thinkingBudget（token 数）。
func applyGeminiIntelThinking(gen map[string]any, modelName, level string) bool {
	if level == "" {
		return false
	}
	major := geminiMajor(modelName)
	if major >= 3 || major == 0 {
		lv := "HIGH"
		switch level {
		case intelThinkLow:
			lv = "LOW"
		case intelThinkMedium:
			// Gemini 3 Pro 只接受 LOW/HIGH；4.x 才尝试中间档位 MEDIUM。
			if major >= 4 {
				lv = "MEDIUM"
			} else {
				lv = "HIGH"
			}
		case intelThinkHigh, intelThinkMax:
			lv = "HIGH"
		}
		gen["thinkingConfig"] = map[string]any{"thinkingLevel": lv}
		return true
	}
	if strings.HasPrefix(strings.TrimPrefix(normalizeModel(modelName), "gemini-"), "2.5") {
		budget := 1024
		switch level {
		case intelThinkLow:
			budget = 1024
		case intelThinkMedium:
			budget = 2048
		case intelThinkHigh:
			budget = 4096
		case intelThinkMax:
			budget = 8192
		}
		if maxOut, ok := gen["maxOutputTokens"].(int); ok && maxOut > 0 {
			// 为正文预留空间，避免 thinkingBudget 占满 maxOutputTokens。
			reserve := maxOut / 2
			if reserve > 1024 {
				reserve = 1024
			}
			if reserve < 256 {
				reserve = 256
			}
			if budget > maxOut-reserve {
				budget = maxOut - reserve
			}
			if budget < 0 {
				budget = 0
			}
		}
		gen["thinkingConfig"] = map[string]any{"thinkingBudget": budget}
		return true
	}
	return false
}

// intelThinkingParamRejected 判断 400/422 是否由思考参数引起，用于回退重试。
func intelThinkingParamRejected(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, kw := range []string{
		"thinking", "reasoning_effort", "reasoning.effort", "reasoning",
		"output_config", "effort", "budget_tokens", "thinkingbudget",
		"thinkinglevel", "adaptive",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}
