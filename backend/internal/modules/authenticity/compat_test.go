package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/model"
	"apiunit/internal/protocol"
)

func TestClaudeTemperatureSupport(t *testing.T) {
	cases := map[string]bool{
		"claude-opus-5-5":           false,
		"claude-sonnet-5-5":         false,
		"claude-haiku-5-5":          false,
		"claude-opus-5":             false,
		"claude-opus-4-8":           false,
		"claude-opus-4-7":           false,
		"claude-opus-5.5":           false,
		"claude-opus-4.8":           false,
		"claude-fable-5-2":          false,
		"claude-mythos-5-2":         false,
		"claude-opus-4-6":           true,
		"claude-sonnet-4-6":         true,
		"claude-haiku-4-5":          true,
		"claude-3-5-sonnet":         true,
		"anthropic/claude-opus-5-5": false,
	}
	for name, want := range cases {
		if got := claudeSupportsTemperature(name); got != want {
			t.Fatalf("%s: supports=%t, want %t", name, got, want)
		}
	}
}

func TestGeminiTemperatureSupport(t *testing.T) {
	cases := map[string]bool{
		"gemini-3-pro-preview":  false,
		"gemini-3.1-pro":        false,
		"models/gemini-3-flash": false,
		"gemini-2.5-pro":        true,
		"gemini-2.5-flash":      true,
		"gemini-1.5-pro":        true,
	}
	for name, want := range cases {
		if got := geminiSupportsTemperature(name); got != want {
			t.Fatalf("%s: supports=%t, want %t", name, got, want)
		}
	}
}

func TestBodyBuildersDropUnsupportedSampling(t *testing.T) {
	temp := 0.7

	claude := claudeBody("claude-opus-5-5", []any{map[string]any{"role": "user", "content": "hi"}}, "", ChallengeConfig{MaxTokens: 100, Temperature: &temp}, false, false, false)
	if _, ok := claude["temperature"]; ok {
		t.Fatal("claude-opus-5-5 must not send temperature")
	}
	legacy := claudeBody("claude-sonnet-4-6", []any{map[string]any{"role": "user", "content": "hi"}}, "", ChallengeConfig{MaxTokens: 100, Temperature: &temp}, false, false, false)
	if _, ok := legacy["temperature"]; !ok {
		t.Fatal("claude-sonnet-4-6 should keep temperature")
	}

	gemini := intelGeminiBody("gemini-3-pro-preview", "sys", "prompt", 100, temp)
	if gen := gemini["generationConfig"].(map[string]any); gen["temperature"] != nil {
		t.Fatal("gemini-3 must not send temperature")
	}
	gemini25 := intelGeminiBody("gemini-2.5-pro", "sys", "prompt", 100, temp)
	if gen := gemini25["generationConfig"].(map[string]any); gen["temperature"] != temp {
		t.Fatal("gemini-2.5 should keep temperature")
	}

	openaiMsgs := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hi"},
	}
	openai := openAIChatBody("gpt-5.5", openaiMsgs, ChallengeConfig{MaxTokens: 100, Temperature: &temp}, false, false, false)
	if _, ok := openai["temperature"]; ok {
		t.Fatal("gpt-5.5 must not send temperature")
	}
	if _, ok := openai["max_tokens"]; ok {
		t.Fatal("gpt-5.5 must not send max_tokens")
	}
	if openai["max_completion_tokens"] != 100 {
		t.Fatalf("gpt-5.5 max_completion_tokens=%v", openai["max_completion_tokens"])
	}
	outMsgs := openai["messages"].([]any)
	if role := outMsgs[0].(map[string]any)["role"]; role != "developer" {
		t.Fatalf("gpt-5.5 system role=%v, want developer", role)
	}

	legacyMsgs := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hi"},
	}
	legacyOpenAI := openAIChatBody("gpt-4o", legacyMsgs, ChallengeConfig{MaxTokens: 100, Temperature: &temp}, false, false, false)
	if role := legacyOpenAI["messages"].([]any)[0].(map[string]any)["role"]; role != "system" {
		t.Fatalf("gpt-4o system role=%v, want system", role)
	}
}

func TestStripSamplingKeys(t *testing.T) {
	body := map[string]any{
		"temperature": 0.7,
		"top_p":       0.9,
		"model":       "gemini-3-pro",
		"generationConfig": map[string]any{
			"temperature":     0.5,
			"topP":            0.8,
			"maxOutputTokens": 100,
		},
	}
	removed := stripSamplingKeys(body, []string{protocol.ParamTemperature, protocol.ParamTopP})
	if len(removed) != 2 {
		t.Fatalf("removed=%v", removed)
	}
	if _, ok := body["temperature"]; ok {
		t.Fatal("top-level temperature not removed")
	}
	if _, ok := body["top_p"]; ok {
		t.Fatal("top-level top_p not removed")
	}
	gen := body["generationConfig"].(map[string]any)
	if _, ok := gen["temperature"]; ok {
		t.Fatal("nested temperature not removed")
	}
	if _, ok := gen["topP"]; ok {
		t.Fatal("nested topP not removed")
	}
	if gen["maxOutputTokens"] != 100 || body["model"] != "gemini-3-pro" {
		t.Fatal("unrelated fields must stay")
	}
}

func TestDropRejectedSamplingParams(t *testing.T) {
	res := httpResult{
		Status: 400,
		Body:   []byte(`{"error":{"message":"` + "`temperature`" + ` is deprecated for this model."}}`),
	}
	body := map[string]any{"temperature": 0.7, "model": "claude-experimental"}
	removed := dropRejectedSamplingParams(body, res)
	if len(removed) != 1 || removed[0] != protocol.ParamTemperature {
		t.Fatalf("removed=%v", removed)
	}
	if _, ok := body["temperature"]; ok {
		t.Fatal("temperature not removed")
	}
}

// Claude 5.x 直接拒绝 temperature；请求体应主动省略，不发第一次失败请求。
func TestClaudeOpus55IntelligenceOmitsTemperature(t *testing.T) {
	const modelName = "claude-opus-5-5"
	var sawTemperature bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["temperature"]; ok {
			sawTemperature = true
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"` + "`temperature`" + ` is deprecated for this model."}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": modelName,
			"content": []any{map[string]any{
				"type": "text",
				"text": `<!DOCTYPE html><html><body><svg><circle r="5"/><circle r="5"/><animate attributeName="opacity" values="0;1" dur="1s"/></svg></body></html>`,
			}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 10, "output_tokens": 20},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}

	report := runModuleWith(t, st, targetID, Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "claude"}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompts: []string{"一名宇航员"}, MaxTokens: 2048, Temperature: floatPtr(0.7)},
	})
	if sawTemperature {
		t.Fatal("claude-opus-5-5 request must omit temperature")
	}
	if it1 := checkByID(report.Models[0].Checks, "IT1"); it1 == nil || it1.Status != StatusPass {
		t.Fatalf("IT1=%+v", it1)
	}
}

// 未识别的模型名先带 temperature；上游明确拒绝后，自动去掉并重试。
func TestSamplingRejectionRetriesWithoutTemperature(t *testing.T) {
	const modelName = "claude-experimental-x"
	calls, withTemp := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls++
		if _, ok := body["temperature"]; ok {
			withTemp++
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"` + "`temperature`" + ` is deprecated for this model."}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": modelName,
			"content": []any{map[string]any{
				"type": "text",
				"text": `<!DOCTYPE html><html><body><svg><circle r="5"/><circle r="5"/><animate attributeName="opacity" values="0;1" dur="1s"/></svg></body></html>`,
			}},
			"stop_reason": "end_turn",
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}

	report := runModuleWith(t, st, targetID, Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "claude"}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompts: []string{"一名宇航员"}, MaxTokens: 2048, Temperature: floatPtr(0.7)},
	})
	if calls != 2 || withTemp != 1 {
		t.Fatalf("calls=%d withTemp=%d, want 2/1", calls, withTemp)
	}
	it1 := checkByID(report.Models[0].Checks, "IT1")
	if it1 == nil || it1.Status != StatusPass {
		t.Fatalf("IT1=%+v", it1)
	}
	if !strings.Contains(it1.Evidence, "场景可解析") {
		t.Fatalf("IT1 evidence=%s", it1.Evidence)
	}
}
