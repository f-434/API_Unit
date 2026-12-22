package authenticity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/model"
)

func TestValidateIntelThinkingLevel(t *testing.T) {
	mod := New(nil)
	raw := json.RawMessage(`{
		"targets": [{"targetId": "t1", "models": ["m1"]}],
		"intelligence": {"modes": ["math"], "thinkingLevel": "HIGH"}
	}`)
	out, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := out.(*Config)
	if cfg.Intelligence.ThinkingLevel != "high" {
		t.Fatalf("thinkingLevel=%q, want high", cfg.Intelligence.ThinkingLevel)
	}
	for _, bad := range []string{"ultra", "1024"} {
		rawBad, _ := json.Marshal(map[string]any{
			"targets":      []any{map[string]any{"targetId": "t1", "models": []string{"m1"}}},
			"intelligence": map[string]any{"modes": []string{"math"}, "thinkingLevel": bad},
		})
		if _, err := mod.Validate(rawBad); err == nil {
			t.Fatalf("thinkingLevel=%q 应校验失败", bad)
		}
	}
}

func TestApplyClaudeIntelThinking(t *testing.T) {
	temp := 0.7
	msgs := []any{map[string]any{"role": "user", "content": "hi"}}

	adaptive := claudeBody("claude-opus-4-6", msgs, "sys", ChallengeConfig{MaxTokens: 16384, Temperature: &temp}, false, false, false)
	if !applyClaudeIntelThinking(adaptive, "claude-opus-4-6", "high", 16384) {
		t.Fatal("adaptive 模型应应用思考等级")
	}
	if th, _ := adaptive["thinking"].(map[string]any); th["type"] != "adaptive" {
		t.Fatalf("thinking=%v", adaptive["thinking"])
	}
	if oc, _ := adaptive["output_config"].(map[string]any); oc["effort"] != "high" {
		t.Fatalf("output_config=%v", adaptive["output_config"])
	}
	if _, ok := adaptive["temperature"]; ok {
		t.Fatal("开启思考时不应发送 temperature")
	}

	legacy := claudeBody("claude-sonnet-4-5", msgs, "sys", ChallengeConfig{MaxTokens: 16384, Temperature: &temp}, false, false, false)
	if !applyClaudeIntelThinking(legacy, "claude-sonnet-4-5", "max", 16384) {
		t.Fatal("旧模型应应用思考等级")
	}
	if th, _ := legacy["thinking"].(map[string]any); th["type"] != "enabled" || th["budget_tokens"] != 8192 {
		t.Fatalf("thinking=%v", legacy["thinking"])
	}
	if _, ok := legacy["temperature"]; ok {
		t.Fatal("旧模型开启思考时不应发送 temperature")
	}

	// 输出上限过小时抬高请求 max_tokens，保证 budget >= 1024 且小于 max_tokens。
	small := claudeBody("claude-sonnet-4-5", msgs, "sys", ChallengeConfig{MaxTokens: 1024, Temperature: &temp}, false, false, false)
	applyClaudeIntelThinking(small, "claude-sonnet-4-5", "low", 1024)
	if small["max_tokens"] != 2048 {
		t.Fatalf("max_tokens=%v, want 2048", small["max_tokens"])
	}
	if th, _ := small["thinking"].(map[string]any); th["budget_tokens"] != 1024 {
		t.Fatalf("thinking=%v", small["thinking"])
	}

	// maxTokens=2048 + high：budget 必须给正文留出空间，不能占满 2048。
	tight := claudeBody("claude-sonnet-4-5", msgs, "sys", ChallengeConfig{MaxTokens: 2048, Temperature: &temp}, false, false, false)
	applyClaudeIntelThinking(tight, "claude-sonnet-4-5", "high", 2048)
	if th, _ := tight["thinking"].(map[string]any); th["budget_tokens"] != 1024 {
		t.Fatalf("tight thinking=%v, want budget 1024", tight["thinking"])
	}

	// Claude 3.5 不支持 thinking，不应写入参数。
	oldClaude := claudeBody("claude-3-5-sonnet", msgs, "sys", ChallengeConfig{MaxTokens: 4096, Temperature: &temp}, false, false, false)
	if applyClaudeIntelThinking(oldClaude, "claude-3-5-sonnet", "low", 4096) {
		t.Fatal("claude-3-5 不应应用 thinking 参数")
	}
	if _, ok := oldClaude["thinking"]; ok {
		t.Fatalf("claude-3-5 不应带 thinking: %v", oldClaude["thinking"])
	}
}

func TestApplyOpenAIIntelThinking(t *testing.T) {
	temp := 0.7
	msgs := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hi"},
	}
	reasoning := openAIChatBody("gpt-5.6-terra", msgs, ChallengeConfig{MaxTokens: 1024, Temperature: &temp}, false, false, false)
	if !applyOpenAIIntelThinking(reasoning, "gpt-5.6-terra", "max") {
		t.Fatal("推理模型应应用思考等级")
	}
	if reasoning["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort=%v, want high (max 映射)", reasoning["reasoning_effort"])
	}
	nonReasoning := openAIChatBody("gpt-4o", msgs, ChallengeConfig{MaxTokens: 1024, Temperature: &temp}, false, false, false)
	if applyOpenAIIntelThinking(nonReasoning, "gpt-4o", "high") {
		t.Fatal("非推理模型不应应用 reasoning_effort")
	}
	if _, ok := nonReasoning["reasoning_effort"]; ok {
		t.Fatal("非推理模型不应带 reasoning_effort")
	}
}

func TestGeminiIntelThinkingBody(t *testing.T) {
	temp := 0.7
	g3 := intelGeminiBodyWithThinking("gemini-3.8-flash", "sys", "prompt", 4096, temp, "low")
	gen := g3["generationConfig"].(map[string]any)
	th, _ := gen["thinkingConfig"].(map[string]any)
	if th["thinkingLevel"] != "LOW" {
		t.Fatalf("gemini3 thinkingConfig=%v", gen["thinkingConfig"])
	}
	if _, ok := gen["temperature"]; ok {
		t.Fatal("gemini-3 不应发送 temperature")
	}
	g3Max := intelGeminiBodyWithThinking("gemini-3.8-flash", "sys", "prompt", 4096, temp, "max")
	genMax := g3Max["generationConfig"].(map[string]any)
	if genMax["thinkingConfig"].(map[string]any)["thinkingLevel"] != "HIGH" {
		t.Fatalf("gemini3 max thinkingConfig=%v", genMax["thinkingConfig"])
	}

	g25 := intelGeminiBodyWithThinking("gemini-2.5-pro", "sys", "prompt", 16384, temp, "high")
	gen25 := g25["generationConfig"].(map[string]any)
	th25, _ := gen25["thinkingConfig"].(map[string]any)
	if th25["thinkingBudget"] != 4096 {
		t.Fatalf("gemini2.5 thinkingConfig=%v", gen25["thinkingConfig"])
	}
	if gen25["temperature"] != temp {
		t.Fatal("gemini-2.5 应保留 temperature")
	}

	// 输出上限较小时，thinkingBudget 必须为正文预留空间。
	g25Small := intelGeminiBodyWithThinking("gemini-2.5-pro", "sys", "prompt", 1024, temp, "high")
	genSmall := g25Small["generationConfig"].(map[string]any)
	thSmall := genSmall["thinkingConfig"].(map[string]any)
	if budget, _ := thSmall["thinkingBudget"].(int); budget <= 0 || budget > 512 {
		t.Fatalf("gemini2.5 small thinkingBudget=%v, want <= 512", thSmall["thinkingBudget"])
	}

	old := intelGeminiBodyWithThinking("gemini-2.0-flash", "sys", "prompt", 4096, temp, "high")
	if _, ok := old["generationConfig"].(map[string]any)["thinkingConfig"]; ok {
		t.Fatal("不支持 thinking 的旧模型不应写入 thinkingConfig")
	}
}

func TestIntelThinkingRejectedFallsBack(t *testing.T) {
	calls := 0
	firstHadThinking := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		if _, ok := body["thinking"]; ok {
			firstHadThinking = true
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"thinking is not supported for this model"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
	}))
	defer srv.Close()

	temp := 0.2
	r := &modelRun{
		ctx:          context.Background(),
		cfg:          &Config{},
		protocolName: model.ProtocolClaude,
		endpoint:     srv.URL,
		headers:      map[string]string{"Content-Type": "application/json"},
		job:          job{model: "claude-sonnet-4-5"},
	}
	res, text, _, note, applied, _, _ := r.intelGenerateSafe("sys", "prompt", 2048, temp, "high", "test.case")
	if calls != 2 || !firstHadThinking {
		t.Fatalf("calls=%d firstHadThinking=%v, 应带 thinking 请求一次后回退重试", calls, firstHadThinking)
	}
	if res.Err != nil || !res.statusOK() || text != "ok" {
		t.Fatalf("回退结果异常: err=%v status=%d text=%q", res.Err, res.Status, text)
	}
	if applied || !strings.Contains(note, "回退为不指定") {
		t.Fatalf("applied=%v note=%q", applied, note)
	}
}
