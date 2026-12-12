// Package modelfamily 统一按模型名推断 Token 家族，供本地 Token 基准匹配
// 与分词器选择共用，避免两处规则漂移。
package modelfamily

import "strings"

// Base 去掉命名空间与 ft: 前缀，保留冒号后缀（如 :free、Bedrock 的 :0）。
func Base(name string) string {
	m := strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return strings.TrimPrefix(m, "ft:")
}

// Of 推断模型家族：gemini / openai / claude，无法识别时返回空。
func Of(name string) string {
	m := Base(name)
	switch {
	case strings.Contains(m, "claude"):
		return "claude"
	case strings.Contains(m, "gemini") || strings.Contains(m, "learnlm"):
		return "gemini"
	case strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "chatgpt") ||
		strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") ||
		strings.HasPrefix(m, "davinci") || strings.HasPrefix(m, "babbage"):
		return "openai"
	default:
		return ""
	}
}
