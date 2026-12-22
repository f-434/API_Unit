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
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

func TestClaudeProtocolAuthentic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Anthropic-Organization-Id", "org-test")
		if body["model"] == probeClaudeModel {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"not_found_error","message":"model: ` + probeClaudeModel + `"}}`))
			return
		}
		if strings.Contains(r.Header.Get("anthropic-beta"), probeBeta) {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Unexpected value(s) for anthropic-beta: ` + probeBeta + `"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_ping", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content":     []any{map[string]any{"type": "text", "text": "pong"}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolClaude}, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}
	report := runProtocolModule(t, st, targetID, "claude", "claude-opus-5-5")
	r := report.Models[0]
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want %s; checks=%+v", r.Verdict, VerdictAuthentic, r.Checks)
	}
}

func TestGeminiProtocolAuthentic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if tools, ok := body["tools"].([]any); ok && len(tools) > 0 {
			if _, bad := tools[0].(map[string]any)["xxx"]; bad {
				w.WriteHeader(400)
				// New API gateways rewrite the official envelope to
				// type=upstream_error and omit status, while preserving the
				// message. The fingerprint must still pass.
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid JSON payload received. Unknown name \"xxx\" at 'tools[0]': Cannot find field.","type":"upstream_error","param":""}}`))
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "pong"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 20, "candidatesTokenCount": 10, "totalTokenCount": 30},
			"modelVersion":  "gemini-3.6-flash",
			"responseId":    "resp-gemini-0",
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "gm-test"); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAuthenticityTemplate(&model.AuthenticityTemplate{
		ProbeID: "fp.gemini.invalid_tools", Provider: "gemini", Name: "gateway-envelope",
		Status: "active",
		Spec:   `{"status":400,"jsonPaths":[{"path":"error.code","equals":"400"}],"contains":["tools[0]"]}`,
	}); err != nil {
		t.Fatal(err)
	}
	report := runProtocolModule(t, st, targetID, "gemini", "gemini-3.6-flash")
	r := report.Models[0]
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want %s; checks=%+v", r.Verdict, VerdictAuthentic, r.Checks)
	}
	foundTemplate := false
	for _, c := range r.Checks {
		if c.ID == "P1-7" && strings.Contains(c.Evidence, "模板") {
			foundTemplate = true
		}
	}
	if !foundTemplate {
		t.Fatalf("fingerprint did not use the active template: %+v", r.Checks)
	}
}

func runProtocolModule(t *testing.T, st *store.Store, targetID, protocolName, modelName string) *Report {
	t.Helper()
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
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: protocolName}},
		Checks:  ChecksConfig{Fingerprint: true, Source: true, Identity: true, Consistency: true},
	})
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.Run(context.Background(), sess, validated); err != nil {
		t.Fatal(err)
	}
	sess.FinishSession(model.StatusCompleted, "")
	report := sess.ModuleResult().(*Report)
	return report
}
