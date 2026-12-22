package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/model"
)

func TestClaudeFingerprintGatewayEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if body["model"] == probeClaudeModel {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"model_not_found","type":"new_api_error","message":"Model ` +
				probeClaudeModel + ` is not configured for any group available to this request"}}`))
			return
		}
		if strings.Contains(r.Header.Get("anthropic-beta"), probeBeta) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"<nil>","message":"Unexpected value(s) ` +
				probeBeta + ` for the ` + "`anthropic-beta`" + ` header. Please consult our documentation."},"type":"error"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1}}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Fingerprint: true},
	})
	checks := report.Models[0].Checks
	if c := checkByID(checks, "P1-5"); c == nil || c.Status != StatusWarn {
		t.Fatalf("P1-5=%+v, want warn for gateway interception", c)
	}
	if c := checkByID(checks, "P1-6"); c == nil || c.Status != StatusPass {
		t.Fatalf("P1-6=%+v, want pass when official beta message is preserved", c)
	}
}

func TestClaudeFingerprintAcceptsRewrittenErrorType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if body["model"] == probeClaudeModel {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"not_found_error","message":"model: ` + probeClaudeModel + `"}}`))
			return
		}
		if strings.Contains(r.Header.Get("anthropic-beta"), probeBeta) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"upstream_error","message":"Unexpected value(s) ` +
				probeBeta + ` for the ` + "`anthropic-beta`" + ` header. Please consult our documentation."}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"pong"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1}}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Fingerprint: true},
	})
	if c := checkByID(report.Models[0].Checks, "P1-6"); c == nil || c.Status != StatusPass {
		t.Fatalf("P1-6=%+v, want pass for rewritten error.type with official message", c)
	}
}

func TestClaudeThinkingBodyOmitsTemperatureAndValidBudget(t *testing.T) {
	temp := 0.0
	adaptive := claudeBody("claude-sonnet-4-6", []any{map[string]any{"role": "user", "content": "hi"}},
		"", ChallengeConfig{MaxTokens: 512, Temperature: &temp}, false, false, true)
	if _, ok := adaptive["temperature"]; ok {
		t.Fatal("adaptive thinking must omit temperature")
	}
	if adaptive["max_tokens"] != 2048 {
		t.Fatalf("adaptive max_tokens=%v, want 2048", adaptive["max_tokens"])
	}
	if thinking, _ := adaptive["thinking"].(map[string]any); thinking["type"] != "adaptive" {
		t.Fatalf("thinking=%v, want adaptive", adaptive["thinking"])
	}

	legacy := claudeBody("claude-haiku-4-5", []any{map[string]any{"role": "user", "content": "hi"}},
		"", ChallengeConfig{MaxTokens: 512, Temperature: &temp}, false, false, true)
	if _, ok := legacy["temperature"]; ok {
		t.Fatal("enabled thinking must omit temperature")
	}
	if legacy["max_tokens"] != 2048 {
		t.Fatalf("max_tokens=%v, want 2048 for budget 1024", legacy["max_tokens"])
	}
	thinking, _ := legacy["thinking"].(map[string]any)
	if thinking["type"] != "enabled" || thinking["budget_tokens"] != 1024 {
		t.Fatalf("thinking=%v, want enabled budget 1024", legacy["thinking"])
	}

	claude37 := claudeBody("claude-3-7-sonnet", []any{map[string]any{"role": "user", "content": "hi"}},
		"", ChallengeConfig{MaxTokens: 2048, Temperature: &temp}, false, false, true)
	if th, _ := claude37["thinking"].(map[string]any); th["type"] != "enabled" {
		t.Fatalf("claude-3-7 thinking=%v, want enabled", claude37["thinking"])
	}
	claude2 := claudeBody("claude-2.1", []any{map[string]any{"role": "user", "content": "hi"}},
		"", ChallengeConfig{MaxTokens: 2048, Temperature: &temp}, false, false, true)
	if _, ok := claude2["thinking"]; ok {
		t.Fatalf("claude-2 must not send thinking: %v", claude2["thinking"])
	}

	plain := claudeBody("claude-haiku-4-5", []any{map[string]any{"role": "user", "content": "hi"}},
		"", ChallengeConfig{MaxTokens: 512, Temperature: &temp}, false, false, false)
	if plain["temperature"] != 0.0 || plain["max_tokens"] != 512 {
		t.Fatalf("non-thinking body changed unexpectedly: %v", plain)
	}
}

func TestClaudeFeatureGateRequiresThinkingContent(t *testing.T) {
	r := &modelRun{
		protocolName:         model.ProtocolClaude,
		job:                  job{model: "claude-opus-5-5"},
		claudeThinkingTokens: 10,
	}
	c := r.featureGateCheck("case")
	if c.Status != StatusWarn || !strings.Contains(c.Evidence, "thinking_tokens=10") {
		t.Fatalf("tokens-only evidence=%+v, want warn with token note", c)
	}
	r.claudeThinkingBlocks = 1
	c = r.featureGateCheck("case")
	if c.Status != StatusPass || !strings.Contains(c.Evidence, "thinking 块") {
		t.Fatalf("block evidence=%+v, want pass", c)
	}
}

func TestParseClaudeUsageCacheAndThinking(t *testing.T) {
	raw := []byte(`{
		"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5",
		"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn",
		"usage":{
			"input_tokens":10,
			"cache_read_input_tokens":100,
			"cache_creation_input_tokens":20,
			"output_tokens":50,
			"output_tokens_details":{"thinking_tokens":30}
		}
	}`)
	parsed := parseClaude(raw)
	u := parsed.Usage
	if !u.Reported || u.Prompt != 130 || u.Completion != 50 || u.Total != 180 ||
		u.Cached != 100 || u.CacheWrite != 20 || u.Reasoning != 30 {
		t.Fatalf("usage=%+v, want prompt=130 completion=50 total=180 cached=100 cacheWrite=20 reasoning=30", u)
	}
}

func TestClaudeFeatureGateUsesDeferredThinkingEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		messages, _ := body["messages"].([]any)
		prompt := ""
		if len(messages) == 1 {
			if m, ok := messages[0].(map[string]any); ok {
				prompt, _ = m["content"].(string)
			}
		}
		if len(messages) >= 3 {
			sig := ""
			if assistant, ok := messages[1].(map[string]any); ok {
				content, _ := assistant["content"].([]any)
				for _, item := range content {
					if block, ok := item.(map[string]any); ok && getString(block, "type") == "thinking" {
						sig = getString(block, "signature")
					}
				}
			}
			if sig != realClaudeSignature {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"<nil>","message":"Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_2", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
				"content":     []any{map[string]any{"type": "text", "text": "The flight is delayed; departure is 12 PM."}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 30, "output_tokens": 15},
			})
			return
		}
		if prompt == "ping" {
			// 连通性探测不产生 thinking，确保 P4-3 依赖后续思维签名阶段的证据。
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_ping", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
				"content":     []any{map[string]any{"type": "text", "text": "pong"}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 5, "output_tokens": 1},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "需要查询航班 AA100", "signature": realClaudeSignature},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "check_flight", "input": map[string]any{"flight": "AA100"}},
			},
			"stop_reason": "tool_use",
			"usage":       map[string]any{"input_tokens": 20, "output_tokens": 30, "output_tokens_details": map[string]any{"thinking_tokens": 12}},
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
	if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Identity: true, Signature: true},
	})
	checks := report.Models[0].Checks
	c := checkByID(checks, "P4-3")
	if c == nil || c.Status != StatusPass || !strings.Contains(c.Evidence, "thinking 签名") {
		t.Fatalf("P4-3=%+v, want pass with accumulated signature evidence; all=%+v", c, checks)
	}
	if c.CaseID != "sig.claude.turn1" {
		t.Fatalf("P4-3 caseId=%q, want sig.claude.turn1", c.CaseID)
	}
}
