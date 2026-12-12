package model

import "testing"

// TestInferProtocolVariants 验证带命名空间或渠道变体后缀的模型名仍能推断协议。
func TestInferProtocolVariants(t *testing.T) {
	cases := map[string]Protocol{
		"gemini-2.5-pro":                            ProtocolGemini,
		"gemini-2.5-pro:free":                       ProtocolGemini,
		"models/gemini-2.5-flash":                   ProtocolGemini,
		"anthropic.claude-3-5-sonnet-20240620-v1:0": ProtocolClaude,
		"openai/gpt-5.5:free":                       ProtocolOpenAI,
		"openai:claude-3-5-sonnet":                  ProtocolClaude,
		"google:gemini-2.5-pro":                     ProtocolGemini,
		"ft:gpt-4o":                                 ProtocolOpenAI,
	}
	for name, want := range cases {
		if got := InferProtocol(name); got != want {
			t.Errorf("InferProtocol(%q) = %q, want %q", name, got, want)
		}
	}
}
