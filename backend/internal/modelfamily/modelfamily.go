// Package modelfamily 统一按模型名推断 Token 家族，供本地 Token 基准匹配
// 与分词器选择共用，避免两处规则漂移。
package modelfamily

import "strings"

// Base 去掉命名空间与 ft: 前缀，保留冒号后缀（如 :free、Bedrock 的 :0）。
// provider:model 形式的冒号前缀在剩余部分仍是模型名时也会被去掉。
func Base(name string) string {
	m := strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimPrefix(m, "ft:")
	if i := strings.Index(m, ":"); i > 0 && classify(m[i+1:]) != "" {
		m = m[i+1:]
	}
	return m
}

// VariantBase 在 Base 基础上去掉渠道变体后缀，得到基础模型名。
// 例如 gpt-4o:free、openai:gpt-4、ft:gpt-4o:org:id 都归一到 gpt-4o。
func VariantBase(name string) string {
	m := Base(name)
	for {
		i := strings.LastIndex(m, ":")
		if i <= 0 || classify(m[:i]) == "" {
			return m
		}
		m = m[:i]
	}
}

// Of 推断模型家族：gemini / openai / claude，无法识别时返回空。
func Of(name string) string {
	return classify(Base(name))
}

func classify(m string) string {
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
