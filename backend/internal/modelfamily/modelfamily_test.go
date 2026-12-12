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
		"ft:gpt-4o:org:id":    "openai",
		"openai:o1-mini":      "openai",
		"google:gemini-2.5":   "gemini",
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

func TestVariantBase(t *testing.T) {
	cases := map[string]string{
		"gpt-4o:free":       "gpt-4o",
		"openai:gpt-4":      "gpt-4",
		"openai:gpt-4:free": "gpt-4",
		"openai/gpt-4o":     "gpt-4o",
		"ft:gpt-4o:org:id":  "gpt-4o",
		"qwen:7b":           "qwen:7b",
	}
	for model, want := range cases {
		if got := VariantBase(model); got != want {
			t.Errorf("VariantBase(%q) = %q, want %q", model, got, want)
		}
	}
}
