package authenticity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

func testStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreate(dir + "/secret.key")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir+"/test.db", box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	target := &model.Target{Name: "mock", BaseURL: "http://example.invalid", Protocol: model.ProtocolOpenAI}
	if err := st.SaveTarget(target, "sk-test"); err != nil {
		t.Fatal(err)
	}
	return st, target.ID
}

func runModule(t *testing.T, st *store.Store, targetID string) *Report {
	t.Helper()
	return runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}},
		Checks:  ChecksConfig{Fingerprint: true, Source: true, Identity: true, Consistency: true},
	})
}

// runModuleWith 允许测试自定义 Config，并返回 runID 以便检查落库内容。
func runModuleWith(t *testing.T, st *store.Store, targetID string, cfg Config) *Report {
	t.Helper()
	report, _ := runModuleWithID(t, st, targetID, cfg)
	return report
}

func runModuleWithID(t *testing.T, st *store.Store, targetID string, cfg Config) (*Report, string) {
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
	raw, _ := json.Marshal(cfg)
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.Run(context.Background(), sess, validated); err != nil {
		t.Fatal(err)
	}
	sess.FinishSession(model.StatusCompleted, "")
	report, ok := sess.ModuleResult().(*Report)
	if !ok || report == nil {
		t.Fatal("missing report")
	}
	return report, runID
}

func TestOpenAIBasicAuthentic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("OpenAI-Organization", "org-test")
		if body["reasoning_effort"] == "xxx" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid value: 'xxx'. Supported values are: 'low', 'medium', 'high'.","type":"invalid_request_error","param":"reasoning_effort","code":"invalid_value"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-basic", "model": "gpt-6-luna",
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 10, "total_tokens": 30},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModule(t, st, targetID)
	r := report.Models[0]
	if r.Verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want %s; checks=%+v", r.Verdict, VerdictAuthentic, r.Checks)
	}
	if r.Source.Name != "OpenAI 官方" || r.Source.Confidence != "high" {
		t.Fatalf("source=%+v", r.Source)
	}
	// 每条检查都应能回溯到产生证据的请求/响应正文。
	wantCase := map[string]bool{
		"P2-1": true, "P2-2": true, "P2-3": true,
		"P4-1": true, "P4-2": true, "P4-3": true,
		"P5-1": true, "P5-2": true,
	}
	for _, c := range r.Checks {
		if wantCase[c.ID] && c.CaseID == "" {
			t.Fatalf("check %s (%s) has no caseId", c.ID, c.Name)
		}
	}
}

func TestRemovedChecksAreRejected(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw := []byte(`{"targets":[{"targetId":"` + targetID + `","models":["gpt-6-luna"],"protocol":"openai"}],"checks":{"capability":true,"tokenizer":true}}`)
	if _, err := mod.Validate(raw); err == nil || !strings.Contains(err.Error(), "至少启用一个检测项") {
		t.Fatalf("removed-only checks should be rejected, got err=%v", err)
	}
}

func TestLegacyPromptDoesNotContainHardcodedSecrets(t *testing.T) {
	p := legacyOpenAIPromptForTest()
	if strings.Contains(p, "bfb15e6061e1430799302b9284df886f") || strings.Contains(p, "80024f51c0dd403f815d57f51075b0b2") {
		t.Fatal("legacy prompt leaked hardcoded credentials")
	}
}

func legacyOpenAIPromptForTest() string {
	r := &modelRun{hosted: HostedSettings{
		Legacy: LegacyConfig{Collection: "users", EnvVar: "MODEL_AUTHENTICITY_STATUS"},
	}}
	return r.legacyOpenAIPrompt("example.com")
}

func TestOpenAIChatBodyWithoutTemperature(t *testing.T) {
	body := openAIChatBody("gpt-4o", []any{map[string]any{"role": "user", "content": "hi"}}, RequestConfig{MaxTokens: 16})
	if _, ok := body["temperature"]; ok {
		t.Fatalf("nil temperature should be omitted: %v", body)
	}
	if body["max_tokens"] != 16 {
		t.Fatalf("max_tokens=%v", body["max_tokens"])
	}
}

func TestPingAttemptedOnceOnNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: url, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report, runID := runModuleWithID(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}},
		Checks:  ChecksConfig{Source: true, Identity: true, Consistency: true},
	})
	if report.Models[0].Verdict != VerdictError {
		t.Fatalf("verdict=%s, want error", report.Models[0].Verdict)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	pingItems := 0
	for _, it := range items {
		if it.CaseID == "ping" {
			pingItems++
		}
	}
	if pingItems != 1 {
		t.Fatalf("ping items=%d, want 1", pingItems)
	}
}

func TestAuthenticityRetainsRetryAttempts(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"temporary upstream error"}}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Invalid JSON payload received. Unknown name \"xxx\" at 'tools[0]': Cannot find field.","status":"INVALID_ARGUMENT"}}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-gemini", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report, runID := runModuleWithID(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-4-neon"}, Protocol: "gemini"}},
		Checks:  ChecksConfig{Fingerprint: true},
		Retry: engine.RetryPolicy{
			MaxRetries: 1, RetryOn5xx: true, BackoffMs: 1, MaxBackoffMs: 1,
		},
	})
	foundPass := false
	for _, c := range report.Models[0].Checks {
		if c.ID == "P1-7" && c.Status == StatusPass {
			foundPass = true
		}
	}
	if !foundPass {
		t.Fatalf("P1-7 did not pass after retry; checks=%+v", report.Models[0].Checks)
	}
	if calls != 2 {
		t.Fatalf("upstream calls=%d, want 2", calls)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, CaseID: "fp.gemini.invalid_tools", Limit: 20, OrderAsc: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("stored attempts=%d, want 2", len(items))
	}
	attempts := 0
	for _, it := range items {
		d, err := st.GetItem(runID, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		if d.RequestJSON == "" || d.ResponseJSON == "" {
			t.Fatalf("item %d missing request/response body", it.ID)
		}
		if it.Meta["attempt"] == true {
			attempts++
		}
	}
	if attempts != 1 {
		t.Fatalf("raw attempt items=%d, want 1", attempts)
	}
}
