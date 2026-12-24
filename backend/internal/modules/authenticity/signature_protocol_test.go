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
