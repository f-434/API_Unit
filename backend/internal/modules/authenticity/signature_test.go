package authenticity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/tokens"
)

func toolResultReplyMap(m map[string]any) string {
	if m == nil {
		return "done"
	}
	return fmt.Sprintf("The flight is %v; departure is %v; confirmation code %v.",
		m["status"], m["departure_time"], m["confirmation_code"])
}

func geminiReplayToolReply(body map[string]any) string {
	contents, _ := body["contents"].([]any)
	if len(contents) < 3 {
		return "done"
	}
	userPart, _ := contents[2].(map[string]any)
	parts, _ := userPart["parts"].([]any)
	if len(parts) == 0 {
		return "done"
	}
	part, _ := parts[0].(map[string]any)
	fr := getMap(part, "functionResponse")
	if fr == nil {
		return "done"
	}
	resp := parseArgsValue(fr["response"])
	return toolResultReplyMap(resp)
}

func toolResultReplyRaw(raw string) string {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return "done"
	}
	return toolResultReplyMap(m)
}

const realGeminiSignature = "QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVphYmNkZWZnaGlqa2xtbm9wcXJzdHV2d3h5ejAxMjM0NTY3ODk="

func TestGeminiThoughtSignatureEnforced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		tools, _ := body["tools"].([]any)
		// Fingerprint probe: tools=[{"xxx":{}}]
		for _, tool := range tools {
			if m, ok := tool.(map[string]any); ok {
				if _, bad := m["xxx"]; bad {
					w.WriteHeader(400)
					_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid JSON payload received. Unknown name \"xxx\" at 'tools[0]': Cannot find field.","type":"upstream_error"}}`))
					return
				}
			}
		}
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			// Replay. Inspect the model part's signature.
			sig := ""
			last, _ := contents[len(contents)-1].(map[string]any)
			_ = last
			modelPart, _ := contents[1].(map[string]any)
			parts, _ := modelPart["parts"].([]any)
			for _, p := range parts {
				pm, _ := p.(map[string]any)
				if s, ok := pm["thoughtSignature"].(string); ok {
					sig = s
				}
			}
			if sig != realGeminiSignature {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"thoughtSignature is invalid or has been tampered with","status":"INVALID_ARGUMENT"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{map[string]any{
						"text": geminiReplayToolReply(body),
					}}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 30, "candidatesTokenCount": 10, "totalTokenCount": 40},
				"modelVersion":  "gemini-3.6-flash",
			})
			return
		}
		if len(tools) > 0 {
			// Signature first request.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{map[string]any{
						"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}},
						"thoughtSignature": realGeminiSignature,
					}}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 20, "candidatesTokenCount": 10, "totalTokenCount": 30},
				"modelVersion":  "gemini-3.6-flash",
			})
			return
		}
		// Ping.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "pong"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 3, "candidatesTokenCount": 1, "totalTokenCount": 4},
			"modelVersion":  "gemini-3.6-flash",
		})
	}))
	defer srv.Close()

	report := runSignatureModule(t, srv.URL)
	r := report.Models[0]
	for _, c := range r.Checks {
		if strings.HasPrefix(c.ID, "SG") {
			t.Logf("%s %s %s", c.ID, c.Status, c.Evidence)
		}
	}
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want authentic; checks=%+v", r.Verdict, r.Checks)
	}
	for _, id := range []string{"SG3", "SG4", "SG5", "SG6"} {
		found := false
		for _, c := range r.Checks {
			if c.ID == id && (c.Status == StatusPass || c.Status == StatusWarn) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s not passed: %+v", id, r.Checks)
		}
	}
}

func runSignatureModule(t *testing.T, baseURL string) *Report {
	t.Helper()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: baseURL, Protocol: model.ProtocolGemini}, "gm-test"); err != nil {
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
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-3.6-flash"}, Protocol: "gemini"}},
		Checks: ChecksConfig{
			Fingerprint: true, Source: true,
			Identity: true, Consistency: true, Signature: true,
		},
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

func TestGeminiTamperedSignatureAcceptedIsSuspicious(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		tools, _ := body["tools"].([]any)
		for _, tool := range tools {
			if m, ok := tool.(map[string]any); ok {
				if _, bad := m["xxx"]; bad {
					w.WriteHeader(400)
					_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid JSON payload received. Unknown name \"xxx\" at 'tools[0]': Cannot find field."}}`))
					return
				}
			}
		}
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			// A fake relay accepts both real and tampered signatures.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": geminiReplayToolReply(body)}}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 30, "candidatesTokenCount": 10, "totalTokenCount": 40},
				"modelVersion":  "gemini-3.6-flash",
			})
			return
		}
		if len(tools) > 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{map[string]any{
						"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}},
						"thoughtSignature": realGeminiSignature,
					}}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 20, "candidatesTokenCount": 10, "totalTokenCount": 30},
				"modelVersion":  "gemini-3.6-flash",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "pong"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 3, "candidatesTokenCount": 1, "totalTokenCount": 4},
			"modelVersion":  "gemini-3.6-flash",
		})
	}))
	defer srv.Close()

	report := runSignatureModule(t, srv.URL)
	r := report.Models[0]
	if r.Verdict != VerdictSuspicious {
		t.Fatalf("verdict=%s, want suspicious; checks=%+v", r.Verdict, r.Checks)
	}
	for _, c := range r.Checks {
		if c.ID == "SG6" && c.Status != StatusFail {
			t.Fatalf("SG6=%s, want fail", c.Status)
		}
	}
}

func geminiRequestText(body map[string]any) string {
	contents, _ := body["contents"].([]any)
	if len(contents) == 0 {
		return ""
	}
	first, _ := contents[0].(map[string]any)
	parts, _ := first["parts"].([]any)
	if len(parts) == 0 {
		return ""
	}
	part, _ := parts[0].(map[string]any)
	text, _ := part["text"].(string)
	return text
}

func geminiRequestSignature(body map[string]any) string {
	contents, _ := body["contents"].([]any)
	if len(contents) < 2 {
		return ""
	}
	modelPart, _ := contents[1].(map[string]any)
	parts, _ := modelPart["parts"].([]any)
	for _, item := range parts {
		part, _ := item.(map[string]any)
		if s, ok := part["thoughtSignature"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func geminiFunctionMode(body map[string]any) (string, []string) {
	tc, _ := body["toolConfig"].(map[string]any)
	fc, _ := tc["functionCallingConfig"].(map[string]any)
	mode, _ := fc["mode"].(string)
	var allowed []string
	raw, _ := fc["allowedFunctionNames"].([]any)
	for _, item := range raw {
		if s, ok := item.(string); ok {
			allowed = append(allowed, s)
		}
	}
	return mode, allowed
}

func TestGeminiSignatureToolConfigForcedAndBlockedWhenNoToolCall(t *testing.T) {
	var sigRequests int
	var strongPromptSeen bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			t.Errorf("should not replay when no functionCall was produced")
			w.WriteHeader(500)
			return
		}
		sigRequests++
		mode, allowed := geminiFunctionMode(body)
		if mode != "ANY" || len(allowed) != 1 || allowed[0] != "check_flight" {
			t.Errorf("turn1 toolConfig mode=%q allowed=%v, want ANY [check_flight]", mode, allowed)
		}
		if strings.Contains(geminiRequestText(body), "必须立即调用") {
			strongPromptSeen = true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{
					map[string]any{"text": "thinking...", "thought": true},
					map[string]any{"text": "我目前没法查询实时航班动态。", "thoughtSignature": realGeminiSignature},
				}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 20, "candidatesTokenCount": 10, "totalTokens": 30},
			"modelVersion":  "gemini-3.7-flash",
		})
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-3.7-flash")
	if sigRequests != 2 || !strongPromptSeen {
		t.Fatalf("sigRequests=%d strongPromptSeen=%v, want forced request + strong-prompt retry", sigRequests, strongPromptSeen)
	}
	statuses := map[string]CheckReport{}
	for _, c := range report.Models[0].Checks {
		statuses[c.ID] = c
	}
	if statuses["SG1"].Status != StatusPass {
		t.Fatalf("SG1=%s, want pass", statuses["SG1"].Status)
	}
	if statuses["SG2"].Status != StatusFail {
		t.Fatalf("SG2=%s, want fail", statuses["SG2"].Status)
	}
	for _, id := range []string{"SG3", "SG3b", "SG4", "SG5", "SG6", "SG7"} {
		c, ok := statuses[id]
		if !ok {
			t.Fatalf("missing %s in checks: %+v", id, report.Models[0].Checks)
		}
		if c.Status != StatusNA {
			t.Fatalf("%s=%s, want na (blocked)", id, c.Status)
		}
		if c.BlockedBy == "" {
			t.Fatalf("%s missing blockedBy: %+v", id, c)
		}
		if c.Step == "" || c.StepName == "" || c.Reason == "" {
			t.Fatalf("%s missing step/reason metadata: %+v", id, c)
		}
	}
	if !strings.Contains(statuses["SG3"].Reason, "文本 part") || !strings.Contains(statuses["SG3"].Reason, "thoughtSignature") {
		t.Fatalf("SG3 reason should mention text-part signature diagnostic, got: %s", statuses["SG3"].Reason)
	}
	if report.Models[0].Verdict == VerdictSuspicious || report.Models[0].Verdict == VerdictCounterfeit {
		t.Fatalf("blocked signature flow must not be judged as fake: verdict=%s", report.Models[0].Verdict)
	}
}

func TestGeminiSignatureStrongPromptRetryAndOpaqueTamper(t *testing.T) {
	var sigRequests int
	var tamperSig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			sig := geminiRequestSignature(body)
			if sig != realGeminiSignature {
				tamperSig = sig
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid thought signature.","status":"INVALID_ARGUMENT"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{map[string]any{
						"text": geminiReplayToolReply(body),
					}}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 30, "candidatesTokenCount": 10, "totalTokens": 40},
				"modelVersion":  "gemini-3.7-flash",
			})
			return
		}
		sigRequests++
		mode, _ := geminiFunctionMode(body)
		if sigRequests == 1 {
			if mode != "ANY" {
				t.Errorf("first request mode=%q, want ANY", mode)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{
						map[string]any{"text": "text answer", "thoughtSignature": realGeminiSignature},
					}},
					"finishReason": "STOP",
				}},
				"modelVersion": "gemini-3.7-flash",
			})
			return
		}
		if !strings.Contains(geminiRequestText(body), "必须立即调用 check_flight") {
			t.Errorf("retry prompt=%q, want strengthened prompt", geminiRequestText(body))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{
					map[string]any{"text": "need call", "thought": true},
					map[string]any{
						"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}, "id": "call_1"},
						"thoughtSignature": realGeminiSignature,
					},
				}},
				"finishReason": "STOP",
			}},
			"modelVersion": "gemini-3.7-flash",
		})
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-3.7-flash")
	if sigRequests != 2 {
		t.Fatalf("sigRequests=%d, want 2", sigRequests)
	}
	if st := checkStatus(report, "SG6"); st != StatusPass {
		t.Fatalf("SG6=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	if st := checkStatus(report, "SG4"); st != StatusPass {
		t.Fatalf("SG4=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	if tamperSig == "" {
		t.Fatal("tampered replay did not capture a tampered signature")
	}
	if len(tamperSig) != len(realGeminiSignature) || tamperSig == realGeminiSignature {
		t.Fatalf("tamper signature len=%d (want %d) or unchanged", len(tamperSig), len(realGeminiSignature))
	}
	for i := 0; i < len(tamperSig); i++ {
		c := tamperSig[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '=' || c == '-' || c == '_') {
			t.Fatalf("tampered signature contains invalid char %q", c)
		}
	}
}

func TestGeminiSignatureToolConfigRejectedFallback(t *testing.T) {
	var sigRequests int
	var sawFallback bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			sig := geminiRequestSignature(body)
			if sig != realGeminiSignature {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid thought signature."}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": geminiReplayToolReply(body)}}},
					"finishReason": "STOP",
				}},
				"modelVersion": "gemini-3.6-flash",
			})
			return
		}
		sigRequests++
		if _, ok := body["toolConfig"]; ok {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid JSON payload received. Unknown name \"toolConfig\" at 'tools[0]': Cannot find field.","status":"INVALID_ARGUMENT"}}`))
			return
		}
		if sigRequests > 1 {
			sawFallback = true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{map[string]any{
					"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}},
					"thoughtSignature": realGeminiSignature,
				}}},
				"finishReason": "STOP",
			}},
			"modelVersion": "gemini-3.6-flash",
		})
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-3.6-flash")
	if !sawFallback {
		t.Fatal("expected AUTO fallback request after toolConfig rejection")
	}
	if st := checkStatus(report, "SG2"); st != StatusPass {
		t.Fatalf("SG2=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	if st := checkStatus(report, "SG6"); st != StatusPass {
		t.Fatalf("SG6=%s, want pass; checks=%+v", st, report.Models[0].Checks)
	}
	for _, c := range report.Models[0].Checks {
		if c.ID == "SG1" && !strings.Contains(c.Reason, "toolConfig") {
			t.Fatalf("SG1 reason=%q, want toolConfig fallback note", c.Reason)
		}
	}
}

func TestGeminiSignatureAcceptsCheckFlightWithNonCanonicalArgs(t *testing.T) {
	var replayArgs string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			// 回放请求应保留模型原始产出的参数，而不是硬编码 AA100。
			modelPart, _ := contents[1].(map[string]any)
			parts, _ := modelPart["parts"].([]any)
			for _, item := range parts {
				part, _ := item.(map[string]any)
				if fc := getMap(part, "functionCall"); fc != nil {
					replayArgs = argString(parseArgsValue(fc["args"]), "flight")
				}
			}
			sig := geminiRequestSignature(body)
			if sig != realGeminiSignature {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid thought signature."}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": geminiReplayToolReply(body)}}},
					"finishReason": "STOP",
				}},
				"modelVersion": "gemini-4-carbon",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{map[string]any{
					"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "的状态"}},
					"thoughtSignature": realGeminiSignature,
				}}},
				"finishReason": "STOP",
			}},
			"modelVersion": "gemini-4-carbon",
		})
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-4-carbon")
	for _, id := range []string{"SG2", "SG4", "SG5", "SG6"} {
		if st := checkStatus(report, id); st != StatusPass {
			t.Fatalf("%s=%s, want pass; checks=%+v", id, st, report.Models[0].Checks)
		}
	}
	if replayArgs != "的状态" {
		t.Fatalf("replay args=%q, want original args 的状态", replayArgs)
	}
}

func TestGeminiReplayRejectsGenericDelayMentionAsFalsePositive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			sig := geminiRequestSignature(body)
			if sig != realGeminiSignature {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid thought signature."}}`))
				return
			}
			// 模型拒绝回答，但文本里有“延误信息”，旧实现会误判 SG5 通过。
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"role": "model", "parts": []any{map[string]any{
						"text": "目前我无法直接查询航班状态，因为系统中没有提供 check_flight 工具。建议前往官网查看实时起降和延误信息。",
					}}},
					"finishReason": "STOP",
				}},
				"modelVersion": "gemini-4-hydrogen",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{map[string]any{
					"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}},
					"thoughtSignature": realGeminiSignature,
				}}},
				"finishReason": "STOP",
			}},
			"modelVersion": "gemini-4-hydrogen",
		})
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-4-hydrogen")
	if st := checkStatus(report, "SG4"); st != StatusPass {
		t.Fatalf("SG4=%s, want pass", st)
	}
	if st := checkStatus(report, "SG5"); st != StatusFail {
		t.Fatalf("SG5=%s, want fail (refusal must not match generic 延误); checks=%+v", st, report.Models[0].Checks)
	}
	if st := checkStatus(report, "SG6"); st != StatusPass {
		t.Fatalf("SG6=%s, want pass", st)
	}
	for _, c := range report.Models[0].Checks {
		if c.ID == "SG5" && !strings.Contains(c.Reason, "拒答") && !strings.Contains(c.Reason, "未使用工具结果") {
			t.Fatalf("SG5 reason should explain refusal/no tool result, got: %s", c.Reason)
		}
	}
}

func TestGeminiReplayDropsThoughtPartAndRetriesAlternateVariant(t *testing.T) {
	var replayRequests []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		contents, _ := body["contents"].([]any)
		if len(contents) >= 3 {
			replayRequests = append(replayRequests, body)
			if len(replayRequests) == 1 {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Corrupted thought signature."}}`))
				return
			}
			sig := geminiRequestSignature(body)
			if sig != realGeminiSignature {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid thought signature."}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": geminiReplayToolReply(body)}}},
					"finishReason": "STOP",
				}},
				"modelVersion": "gemini-3.7-flash",
			})
			return
		}
		// 带未签名 thought 摘要 part + 带 id 的 functionCall。
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{
					map[string]any{"text": "thinking summary without signature", "thought": true},
					map[string]any{
						"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}, "id": "call_retry"},
						"thoughtSignature": realGeminiSignature,
					},
				}},
				"finishReason": "STOP",
			}},
			"modelVersion": "gemini-3.7-flash",
		})
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-3.7-flash")
	if len(replayRequests) != 3 {
		t.Fatalf("replay requests=%d, want 3 (valid 400 + valid retry + tamper)", len(replayRequests))
	}
	last := replayRequests[1]
	contents, _ := last["contents"].([]any)
	modelPart, _ := contents[1].(map[string]any)
	parts, _ := modelPart["parts"].([]any)
	if len(parts) != 1 {
		t.Fatalf("replay model parts=%d, want only signed functionCall (drop unsigned thought part): %+v", len(parts), parts)
	}
	part, _ := parts[0].(map[string]any)
	if getMap(part, "functionCall") == nil {
		t.Fatalf("replay part is not functionCall: %+v", part)
	}
	fc := getMap(part, "functionCall")
	if _, ok := fc["id"]; ok {
		t.Fatalf("alternate variant should drop functionCall.id, got %+v", fc)
	}
	userPart, _ := contents[2].(map[string]any)
	frParts, _ := userPart["parts"].([]any)
	frPart, _ := frParts[0].(map[string]any)
	fr := getMap(frPart, "functionResponse")
	if fr == nil {
		t.Fatalf("missing functionResponse: %+v", frPart)
	}
	if _, ok := fr["id"]; ok {
		t.Fatalf("functionResponse should not include id, got %+v", fr)
	}
	if st := checkStatus(report, "SG4"); st != StatusPass {
		t.Fatalf("SG4=%s, want pass after retry", st)
	}
	if st := checkStatus(report, "SG5"); st != StatusPass {
		t.Fatalf("SG5=%s, want pass", st)
	}
	for _, c := range report.Models[0].Checks {
		if c.ID == "SG4" && !strings.Contains(c.Reason, "重试") && !strings.Contains(c.Evidence, "重试") {
			t.Fatalf("SG4 should mention retry note, got reason=%q evidence=%q", c.Reason, c.Evidence)
		}
	}
}

func TestGeminiTurn1UpstreamFailureBlocksInsteadOfToolCallFailure(t *testing.T) {
	var turn1Requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		turn1Requests++
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":{"message":"The service is currently unavailable.","type":"upstream_error","code":503}}`))
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-4-carbon")
	if turn1Requests != 2 {
		t.Fatalf("turn1Requests=%d, want 2 (initial + transient retry)", turn1Requests)
	}
	statuses := map[string]CheckReport{}
	for _, c := range report.Models[0].Checks {
		statuses[c.ID] = c
	}
	if statuses["SG1"].Status != StatusFail {
		t.Fatalf("SG1=%s, want fail", statuses["SG1"].Status)
	}
	for _, id := range []string{"SG2", "SG3", "SG3b", "SG4", "SG5", "SG6", "SG7"} {
		c := statuses[id]
		if c.Status != StatusNA {
			t.Fatalf("%s=%s, want na", id, c.Status)
		}
		if c.BlockedBy != "SG1" {
			t.Fatalf("%s blockedBy=%q, want SG1", id, c.BlockedBy)
		}
	}
	if strings.Contains(statuses["SG2"].Reason, "未调用任何工具") {
		t.Fatalf("SG2 should not blame model for upstream failure: %s", statuses["SG2"].Reason)
	}
}

func TestSignatureToolResultMatchingBoundaries(t *testing.T) {
	want := signatureToolResult{Status: "delayed", DepartureTime: "7:45 AM", ConfirmationCode: "SIG-ABC12345"}
	if ok, _ := replayConsumedResult("航班延误，预计 17:45 起飞", want); ok {
		t.Fatal("17:45 must not match dynamic time 7:45")
	}
	if ok, _ := replayConsumedResult("航班延误，预计 7:45 起飞", want); !ok {
		t.Fatal("7:45 + 延误 should match dynamic tool result")
	}
	if ok, _ := replayConsumedResult("确认码 sig-abc12345", want); !ok {
		t.Fatal("confirmation code should match case-insensitively")
	}
	if ok, _ := replayConsumedResult("航班延误，建议查看延误信息", want); ok {
		t.Fatal("generic 延误 must not match without dynamic time or code")
	}
}

func TestGeminiTurn1RetryDoesNotReportSuccessOnNonTransientFailure(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		calls++
		if calls == 1 {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"error":{"message":"The service is currently unavailable.","code":503}}`))
			return
		}
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid request.","code":400}}`))
	}))
	defer srv.Close()

	report := runSignatureProtocolModule(t, srv.URL, model.ProtocolGemini, "gemini-4-carbon")
	if calls != 2 {
		t.Fatalf("calls=%d, want 2", calls)
	}
	for _, c := range report.Models[0].Checks {
		if c.ID == "SG1" {
			if c.Status != StatusFail {
				t.Fatalf("SG1=%s, want fail", c.Status)
			}
			if strings.Contains(c.Reason+c.Evidence, "已重试成功") {
				t.Fatalf("non-2xx retry must not be reported as success: %s", c.Reason)
			}
			if !strings.Contains(c.Reason, "400") {
				t.Fatalf("SG1 reason should reflect final 400 response: %s", c.Reason)
			}
		}
	}
}
