package authenticity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/tokens"
)

const (
	realClaudeSignature = "Q2xhdWRlU2lnbmF0dXJlLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0tLS0="
	realOpenAIEncrypted = "gAAAAABrLW1vY2tlZC1lbmNyeXB0ZWQtcmVhc29uaW5nLWNvbnRlbnQtZm9yLXRlc3QtMDEyMzQ1Njc4OQ=="
)

func runSignatureProtocolModule(t *testing.T, baseURL string, proto model.Protocol, modelName string) *Report {
	t.Helper()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: baseURL, Protocol: proto}, "test-key"); err != nil {
		t.Fatal(err)
	}
	runID := model.NewID("r_")
	if err := st.CreateRun(&model.Run{ID: runID, Kind: model.KindAuthenticity, Status: model.StatusQueued}); err != nil {
		t.Fatal(err)
	}
	if err := st.StartRun(runID); err != nil {
		t.Fatal(err)
	}
	sess := engine.NewSession(runID, model.KindAuthenticity, st, protocol.NewClient(), tokens.New(t.TempDir(), true), nil)
	sess.StartPumps()
	mod := New(st)
	raw, _ := json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: string(proto)}},
		Checks:  ChecksConfig{Signature: true},
	})
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.Run(context.Background(), sess, validated); err != nil {
		t.Fatal(err)
	}
	sess.FinishSession(model.StatusCompleted, "")
	return sess.ModuleResult().(*Report)
}

func checkStatus(report *Report, id string) string {
	for _, c := range report.Models[0].Checks {
		if c.ID == id {
			return c.Status
		}
	}
	return ""
}

func claudeReplayToolReply(body map[string]any) string {
	messages, _ := body["messages"].([]any)
	if len(messages) < 3 {
		return "done"
	}
	userMsg, _ := messages[2].(map[string]any)
	content, _ := userMsg["content"].([]any)
	if len(content) == 0 {
		return "done"
	}
	block, _ := content[0].(map[string]any)
	raw, _ := block["content"].(string)
	return toolResultReplyRaw(raw)
}

func openaiReplayToolReply(body map[string]any) string {
	input, _ := body["input"].([]any)
	for _, item := range input {
		m, _ := item.(map[string]any)
		if m != nil && getString(m, "type") == "function_call_output" {
			raw, _ := m["output"].(string)
			return toolResultReplyRaw(raw)
		}
	}
	return "done"
}

func claudeSignatureServer(t *testing.T, acceptTampered bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		messages, _ := body["messages"].([]any)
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
			if sig != realClaudeSignature && !acceptTampered {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Invalid signature in thinking block"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_2", "type": "message", "role": "assistant", "model": "claude-opus-4-6",
				"content":     []any{map[string]any{"type": "text", "text": claudeReplayToolReply(body)}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 30, "output_tokens": 15},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-4-6",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "需要查询航班 AA100", "signature": realClaudeSignature},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "check_flight", "input": map[string]any{"flight": "AA100"}},
			},
			"stop_reason": "tool_use",
			"usage":       map[string]any{"input_tokens": 20, "output_tokens": 30},
		})
	}))
}

func TestClaudeThinkingSignatureEnforced(t *testing.T) {
	srv := claudeSignatureServer(t, false)
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolClaude, "claude-opus-4-6")
	r := report.Models[0]
	for _, id := range []string{"SG3", "SG4", "SG5", "SG6"} {
		if st := checkStatus(report, id); st != StatusPass {
			t.Fatalf("%s status=%s, want pass; checks=%+v", id, st, r.Checks)
		}
	}
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want authentic; checks=%+v", r.Verdict, r.Checks)
	}
}

func TestClaudeThinkingFallbackToBudgetMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		messages, _ := body["messages"].([]any)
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
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Invalid signature in thinking block"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_2", "type": "message", "role": "assistant", "model": "claude-opus-4-6",
				"content":     []any{map[string]any{"type": "text", "text": claudeReplayToolReply(body)}},
				"stop_reason": "end_turn",
				"usage":       map[string]any{"input_tokens": 30, "output_tokens": 15},
			})
			return
		}
		thinking, _ := body["thinking"].(map[string]any)
		if thinking["type"] == "adaptive" {
			// 模拟生产现象：adaptive + 工具调用时模型没有产生 thinking（thinking_tokens=0）。
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-4-6",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "toolu_1", "name": "check_flight", "input": map[string]any{"flight": "AA100"}},
				},
				"stop_reason": "tool_use",
				"usage":       map[string]any{"input_tokens": 20, "output_tokens": 30, "output_tokens_details": map[string]any{"thinking_tokens": 0}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-4-6",
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "需要查询航班 AA100", "signature": realClaudeSignature},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "check_flight", "input": map[string]any{"flight": "AA100"}},
			},
			"stop_reason": "tool_use",
			"usage":       map[string]any{"input_tokens": 20, "output_tokens": 30},
		})
	}))
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolClaude, "claude-opus-4-6")
	if st := checkStatus(report, "SG3"); st != StatusPass {
		t.Fatalf("SG3 status=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	if report.Models[0].Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want authentic; checks=%+v", report.Models[0].Verdict, report.Models[0].Checks)
	}
}

func TestClaudeTamperedSignatureAcceptedIsSuspicious(t *testing.T) {
	srv := claudeSignatureServer(t, true)
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolClaude, "claude-opus-4-6")
	if st := checkStatus(report, "SG6"); st != StatusFail {
		t.Fatalf("SG6 status=%s, want fail; checks=%+v", st, report.Models[0].Checks)
	}
	if report.Models[0].Verdict != VerdictSuspicious {
		t.Fatalf("verdict=%s, want suspicious", report.Models[0].Verdict)
	}
}

func openaiSignatureServer(t *testing.T, acceptTampered bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		input, _ := body["input"].([]any)
		if len(input) >= 2 {
			encrypted := ""
			for _, item := range input {
				if m, ok := item.(map[string]any); ok && getString(m, "type") == "reasoning" {
					encrypted = getString(m, "encrypted_content")
				}
			}
			if encrypted != realOpenAIEncrypted && !acceptTampered {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"The encrypted content could not be decrypted or parsed.","type":"invalid_request_error","code":"invalid_encrypted_content"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_2", "model": "gpt-5.6-terra", "status": "completed",
				"output": []any{map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": openaiReplayToolReply(body)}},
				}},
				"usage": map[string]any{"input_tokens": 40, "output_tokens": 15, "total_tokens": 55},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "model": "gpt-5.6-terra", "status": "completed",
			"output": []any{
				map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "encrypted_content": realOpenAIEncrypted},
				map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "check_flight", "arguments": `{"flight":"AA100"}`},
			},
			"usage": map[string]any{"input_tokens": 20, "output_tokens": 30, "total_tokens": 50},
		})
	}))
}

func TestOpenAIEncryptedReasoningEnforced(t *testing.T) {
	srv := openaiSignatureServer(t, false)
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-5.6-terra")
	r := report.Models[0]
	for _, id := range []string{"SG3", "SG4", "SG5", "SG6"} {
		if st := checkStatus(report, id); st != StatusPass {
			t.Fatalf("%s status=%s, want pass; checks=%+v", id, st, r.Checks)
		}
	}
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want authentic; checks=%+v", r.Verdict, r.Checks)
	}
}

func TestOpenAITamperedReasoningAcceptedIsSuspicious(t *testing.T) {
	srv := openaiSignatureServer(t, true)
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-5.6-terra")
	if st := checkStatus(report, "SG6"); st != StatusFail {
		t.Fatalf("SG6 status=%s, want fail; checks=%+v", st, report.Models[0].Checks)
	}
	if report.Models[0].Verdict != VerdictSuspicious {
		t.Fatalf("verdict=%s, want suspicious", report.Models[0].Verdict)
	}
}

func TestOpenAIResponsesUnsupportedIsNA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
	}))
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-4o-mini")
	for _, c := range report.Models[0].Checks {
		if strings.HasPrefix(c.ID, "SG") && c.Status == StatusFail {
			t.Fatalf("unsupported Responses endpoint must be N/A: %+v", c)
		}
	}
}

// 模拟上游只在显式指定 reasoning.effort 且提示词需要推理时才返回 reasoning item；
// 若探针未做这两项，响应只有 function_call、没有 encrypted_content。
func TestOpenAISignatureRequiresReasoningEffortAndPrompt(t *testing.T) {
	sawReasoning := false
	sawPromptReasoning := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		input, _ := body["input"].([]any)
		if len(input) >= 2 {
			encrypted := ""
			for _, item := range input {
				if m, ok := item.(map[string]any); ok && getString(m, "type") == "reasoning" {
					encrypted = getString(m, "encrypted_content")
				}
			}
			if encrypted != realOpenAIEncrypted {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"The encrypted content could not be decrypted or parsed.","type":"invalid_request_error","code":"invalid_encrypted_content"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_2", "model": "gpt-6.3-astra", "status": "completed",
				"output": []any{map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": openaiReplayToolReply(body)}},
				}},
				"usage": map[string]any{"input_tokens": 40, "output_tokens": 15, "total_tokens": 55},
			})
			return
		}
		reasoning := getMap(body, "reasoning")
		effort := ""
		if reasoning != nil {
			effort = getString(reasoning, "effort")
		}
		prompt := ""
		if first, ok := input[0].(map[string]any); ok {
			prompt, _ = first["content"].(string)
		}
		if effort == "medium" || effort == "high" {
			sawReasoning = true
		}
		if strings.Contains(prompt, "推理") {
			sawPromptReasoning = true
		}
		output := []any{
			map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "check_flight", "arguments": `{"flight":"AA100"}`},
		}
		if sawReasoning && sawPromptReasoning {
			output = append([]any{
				map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "encrypted_content": realOpenAIEncrypted},
			}, output...)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "model": "gpt-6.3-astra", "status": "completed",
			"output": output,
			"usage":  map[string]any{"input_tokens": 20, "output_tokens": 30, "total_tokens": 50},
		})
	}))
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-6.3-astra")
	if !sawReasoning || !sawPromptReasoning {
		t.Fatalf("probe must send reasoning.effort and a reasoning prompt: effort=%v prompt=%v", sawReasoning, sawPromptReasoning)
	}
	r := report.Models[0]
	for _, id := range []string{"SG3", "SG4", "SG5", "SG6"} {
		if st := checkStatus(report, id); st != StatusPass {
			t.Fatalf("%s status=%s, want pass; checks=%+v", id, st, r.Checks)
		}
	}
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want authentic; checks=%+v", r.Verdict, r.Checks)
	}
}

func TestOpenAISignatureReasoningParamFallback(t *testing.T) {
	withoutReasoning := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if _, ok := body["reasoning"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'reasoning' is not supported with this model.","type":"invalid_request_error","param":"reasoning"}}`))
			return
		}
		input, _ := body["input"].([]any)
		if len(input) == 1 {
			withoutReasoning++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_1", "model": "gpt-4o", "status": "completed",
				"output": []any{
					map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "encrypted_content": realOpenAIEncrypted},
					map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "check_flight", "arguments": `{"flight":"AA100"}`},
				},
				"usage": map[string]any{"input_tokens": 20, "output_tokens": 30, "total_tokens": 50},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_2", "model": "gpt-4o", "status": "completed",
			"output": []any{map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": openaiReplayToolReply(body)}},
			}},
			"usage": map[string]any{"input_tokens": 40, "output_tokens": 15, "total_tokens": 55},
		})
	}))
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-5.6-terra")
	if withoutReasoning == 0 {
		t.Fatal("expected fallback request without reasoning parameter")
	}
	if st := checkStatus(report, "SG3"); st != StatusPass {
		t.Fatalf("SG3 status=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	found := false
	for _, c := range report.Models[0].Checks {
		if c.ID == "SG1" && strings.Contains(c.Evidence, "reasoning.effort 被上游拒绝") {
			found = true
		}
	}
	if !found {
		t.Fatalf("SG1 evidence should note reasoning fallback: %+v", report.Models[0].Checks)
	}
}

func TestOpenAISignatureBodyReasoningOnlyForReasoningModels(t *testing.T) {
	with := openaiSignatureBody("gpt-5.6-terra", []any{}, "required", true)
	reasoning, ok := with["reasoning"].(map[string]any)
	if !ok || reasoning["effort"] != openaiSignatureReasoningEffort {
		t.Fatalf("reasoning=%v, want effort=%s", with["reasoning"], openaiSignatureReasoningEffort)
	}
	if with["store"] != false {
		t.Fatalf("store=%v, want false", with["store"])
	}
	without := openaiSignatureBody("gpt-4o", []any{}, "", false)
	if _, ok := without["reasoning"]; ok {
		t.Fatalf("non-reasoning request must not include reasoning: %v", without)
	}
}

func TestOpenAISignatureRetriesWhenEncryptedContentMissing(t *testing.T) {
	round1Attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		input, _ := body["input"].([]any)
		if len(input) >= 2 {
			encrypted := ""
			for _, item := range input {
				if m, ok := item.(map[string]any); ok && getString(m, "type") == "reasoning" {
					encrypted = getString(m, "encrypted_content")
				}
			}
			if encrypted != realOpenAIEncrypted {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"The encrypted content could not be decrypted or parsed.","type":"invalid_request_error","code":"invalid_encrypted_content"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_2", "model": "gpt-6.3-astra", "status": "completed",
				"output": []any{map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": openaiReplayToolReply(body)}},
				}},
				"usage": map[string]any{"input_tokens": 40, "output_tokens": 15, "total_tokens": 55},
			})
			return
		}
		round1Attempts++
		prompt := ""
		if first, ok := input[0].(map[string]any); ok {
			prompt, _ = first["content"].(string)
		}
		output := []any{
			map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "check_flight", "arguments": `{"flight":"AA100"}`},
		}
		if strings.Contains(prompt, "禁止跳过推理") {
			output = append([]any{
				map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "encrypted_content": realOpenAIEncrypted},
			}, output...)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "model": "gpt-6.3-astra", "status": "completed",
			"output": output,
			"usage":  map[string]any{"input_tokens": 20, "output_tokens": 30, "total_tokens": 50},
		})
	}))
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-6.3-astra")
	if round1Attempts < 2 {
		t.Fatalf("expected retry when encrypted_content is missing, attempts=%d", round1Attempts)
	}
	if st := checkStatus(report, "SG3"); st != StatusPass {
		t.Fatalf("SG3 status=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	if st := checkStatus(report, "SG6"); st != StatusPass {
		t.Fatalf("SG6 status=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
}

func TestOpenAISignatureReasoningRejectedClassification(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"param reasoning", `{"error":{"message":"Parameter 'reasoning' is not allowed for this model","param":"reasoning","code":"invalid_parameter"}}`, true},
		{"reasoning effort value", `{"error":{"message":"Unsupported value: 'minimal' is not supported","param":"reasoning.effort","code":"unsupported_value"}}`, true},
		{"message only", `{"error":{"message":"Unsupported parameter: 'reasoning' is not supported with this model."}}`, true},
		{"tool choice mentions reasoning models", `{"error":{"message":"Invalid value for 'tool_choice': 'required' is not supported with reasoning models","param":"tool_choice"}}`, false},
		{"include encrypted content", `{"error":{"message":"Include reasoning.encrypted_content is not supported","param":"include"}}`, false},
		{"tool choice mentions reasoning effort", `{"error":{"message":"Invalid value for 'tool_choice': 'required' is not supported when reasoning.effort is set","param":null}}`, false},
		{"unrelated error", `{"error":{"message":"The model does not exist","code":"model_not_found"}}`, false},
	}
	for _, tc := range cases {
		got := openaiSignatureReasoningRejected(httpResult{Status: 400, Body: []byte(tc.body)})
		if got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestOpenAISignatureFallbackOrderCombined(t *testing.T) {
	round1Requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if _, ok := body["reasoning"]; ok {
			round1Requests++
			if getString(body, "tool_choice") == "required" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid value for 'tool_choice': 'required' is not supported with reasoning models","param":"tool_choice"}}`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'reasoning' is not supported with this model.","param":"reasoning"}}`))
			return
		}
		input, _ := body["input"].([]any)
		if len(input) == 1 {
			round1Requests++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_1", "model": "gpt-5.6-terra", "status": "completed",
				"output": []any{
					map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "encrypted_content": realOpenAIEncrypted},
					map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "check_flight", "arguments": `{"flight":"AA100"}`},
				},
				"usage": map[string]any{"input_tokens": 20, "output_tokens": 30, "total_tokens": 50},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_2", "model": "gpt-5.6-terra", "status": "completed",
			"output": []any{map[string]any{
				"type": "message", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": openaiReplayToolReply(body)}},
			}},
			"usage": map[string]any{"input_tokens": 40, "output_tokens": 15, "total_tokens": 55},
		})
	}))
	defer srv.Close()
	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolOpenAI, "gpt-5.6-terra")
	if round1Requests != 3 {
		t.Fatalf("expected 3 round1 attempts (required -> auto -> no reasoning), got %d", round1Requests)
	}
	if st := checkStatus(report, "SG3"); st != StatusPass {
		t.Fatalf("SG3 status=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	for _, c := range report.Models[0].Checks {
		if c.ID == "SG1" && !strings.Contains(c.Evidence, "tool_choice 被拒绝") {
			t.Fatalf("SG1 evidence should note tool_choice fallback: %s", c.Evidence)
		}
	}
}
