package modelfamily

import "testing"

func TestOf(t *testing.T) {
	cases := map[string]string{
		"gpt-4o":              "openai",
		"openai/o3-mini":      "openai",
		"gemini-2.5-pro":      "gemini",
		"gemini-2.5-pro:free": "gemini",
		"openai/gpt-5.5:free": "openai",
		"ft:gpt-4o":           "openai",
		"claude-sonnet":       "claude",
		"anthropic.claude-3-5-sonnet-20240620-v1:0": "claude",
		"deepseek-chat": "",
	}
	for model, want := range cases {
		if got := Of(model); got != want {
			t.Errorf("Of(%q) = %q, want %q", model, got, want)
		}
	}
}
