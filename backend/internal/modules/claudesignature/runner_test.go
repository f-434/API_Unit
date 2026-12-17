package claudesignature

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"apiunit/internal/engine"
	"apiunit/internal/model"
)

func newTestSession(t *testing.T) *engine.Session {
	t.Helper()
	// 这些测试不落库、不调用分词器，因此 store/client/counter 可以为空。
	return engine.NewSession("r_test", model.KindClaudeSignature, nil, nil, nil, nil)
}

func TestRunModelFallsBackFromAdaptive(t *testing.T) {
	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt64(&calls, 1)
		var body struct {
			Thinking map[string]any `json:"thinking"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Thinking["type"] == "adaptive" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"thinking.adaptive is not supported"}}`))
			return
		}
		if body.Thinking["type"] != "enabled" {
			http.Error(w, "expected budget thinking", http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Oneapi-Request-Id", fmt.Sprintf("req-%d", n))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_1",
			"model":       "claude-opus-5-5",
			"content":     []map[string]any{{"type": "thinking", "thinking": "x", "signature": testSignature(t, 10)}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	defer server.Close()

	cfg := &Config{
		Count: 1, Concurrency: 1, TimeoutMs: 5000, MaxTokens: 4096,
		Thinking: "auto", BudgetTokens: 2048,
		Retry: RetryConfig{MaxRetries: 0},
	}
	job := modelJob{
		target: model.TargetSecret{Target: model.Target{ID: "t1", Name: "mock", BaseURL: server.URL, Protocol: model.ProtocolClaude}, APIKey: "sk-test"},
		model:  "claude-opus-5-5", protocol: model.ProtocolClaude,
		endpoint: server.URL + "/v1/messages", authMode: "api-key",
		plans: buildPlans(cfg, "claude-opus-5-5"),
	}
	sess := newTestSession(t)
	rep, requests := runModel(context.Background(), sess, cfg, job)
	if rep.Passed != 0 { // runModel 只回填基础信息，结论在 finalizeReport 里汇总。
		t.Fatalf("unexpected base report: %+v", rep)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	r := requests[0]
	if r.Verdict != VerdictPass {
		t.Fatalf("verdict=%s checks=%+v", r.Verdict, r.Checks)
	}
	if r.Attempts != 2 {
		t.Fatalf("attempts = %d", r.Attempts)
	}
	if r.RequestID != "req-2" {
		t.Fatalf("request id = %q", r.RequestID)
	}
	if !r.TimestampPresent || r.TimestampStatus != TimestampCurrent || r.TimestampSignedAt == "" {
		t.Fatalf("timestamp fields = present:%v status:%q signedAt:%q delta:%d",
			r.TimestampPresent, r.TimestampStatus, r.TimestampSignedAt, r.TimestampDeltaMs)
	}
	if calls != 2 {
		t.Fatalf("server calls = %d", calls)
	}
}

func TestRunModelStopsOnAuthFailure(t *testing.T) {
	var calls int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
	}))
	defer server.Close()

	cfg := &Config{
		Count: 3, TimeoutMs: 5000, MaxTokens: 4096,
		Thinking: "off", BudgetTokens: 1024,
	}
	job := modelJob{
		target: model.TargetSecret{Target: model.Target{ID: "t2", Name: "mock", BaseURL: server.URL, Protocol: model.ProtocolClaude}, APIKey: "bad"},
		model:  "claude-opus-5-5", protocol: model.ProtocolClaude,
		endpoint: server.URL + "/v1/messages", authMode: "api-key",
		plans: buildPlans(cfg, "claude-opus-5-5"),
	}
	sess := newTestSession(t)
	rep, requests := runModel(context.Background(), sess, cfg, job)
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	if rep.Error == "" {
		t.Fatal("expected fatal model error")
	}
	if requests[0].Verdict != VerdictError || requests[0].ErrorType != "auth" {
		t.Fatalf("request = %+v", requests[0])
	}
	if calls != 1 {
		t.Fatalf("server calls = %d, want 1", calls)
	}
}

func TestDuplicateSignaturesMarked(t *testing.T) {
	report := &Report{
		Models: []ModelReport{{TargetID: "t", TargetName: "mock", Model: "m"}},
		Requests: []RequestReport{
			{Index: 1, GlobalIndex: 1, TargetID: "t", Model: "m", Verdict: VerdictPass,
				Signatures: []SignatureInfo{{SignatureSHA256: "abc", Layout: LayoutFull}}},
			{Index: 2, GlobalIndex: 2, TargetID: "t", Model: "m", Verdict: VerdictPass,
				Signatures: []SignatureInfo{{SignatureSHA256: "abc", Layout: LayoutFull}}},
		},
		Summary: Summary{Planned: 2},
	}
	finalizeReport(report)
	if report.Requests[0].Verdict != VerdictSuspicious || report.Requests[1].Verdict != VerdictSuspicious {
		t.Fatalf("verdicts = %s / %s", report.Requests[0].Verdict, report.Requests[1].Verdict)
	}
	if report.Summary.Duplicates != 2 || report.Summary.Suspicious != 2 {
		t.Fatalf("summary = %+v", report.Summary)
	}
}

func TestTimestampPlausibility(t *testing.T) {
	now := time.Now().UnixMilli()
	fresh := &SignatureInfo{UnixTimestamp: time.Now().Unix(), TimestampSource: "field"}
	status, _ := compareTimestamps(now, []*SignatureInfo{fresh})
	if status != CheckPass {
		t.Fatalf("fresh status = %s", status)
	}
	old := &SignatureInfo{UnixTimestamp: time.Now().Add(-48 * time.Hour).Unix(), TimestampSource: "field"}
	status, _ = compareTimestamps(now, []*SignatureInfo{old})
	if status != CheckFail {
		t.Fatalf("old status = %s", status)
	}
	oldSearch := &SignatureInfo{UnixTimestamp: time.Now().Add(-48 * time.Hour).Unix(), TimestampSource: "search"}
	status, _ = compareTimestamps(now, []*SignatureInfo{oldSearch})
	if status != CheckWarn {
		t.Fatalf("search status = %s", status)
	}
}

func TestClassifyRequestTimestamp(t *testing.T) {
	now := time.Now().UnixMilli()
	nowSec := time.Now().Unix()
	cases := []struct {
		name    string
		sigs    []SignatureInfo
		present bool
		status  string
	}{
		{"current", []SignatureInfo{{UnixTimestamp: nowSec, TimestampSource: "field"}}, true, TimestampCurrent},
		{"drift", []SignatureInfo{{UnixTimestamp: nowSec - 3600, TimestampSource: "field"}}, true, TimestampDrift},
		{"stale", []SignatureInfo{{UnixTimestamp: nowSec - 2*86400, TimestampSource: "field"}}, true, TimestampStale},
		{"stale_search_warn", []SignatureInfo{{UnixTimestamp: nowSec - 2*86400, TimestampSource: "search"}}, true, TimestampDrift},
		{"missing_minimal", []SignatureInfo{{Layout: LayoutMinimal}}, false, TimestampMissing},
		{"missing_opaque", []SignatureInfo{{Opaque: true, Layout: LayoutOpaque}}, false, TimestampMissing},
		{"none", nil, false, TimestampNone},
	}
	for _, tc := range cases {
		present, status, _ := classifyRequestTimestamp(now, tc.sigs)
		if present != tc.present || status != tc.status {
			t.Fatalf("%s: present=%v status=%s, want present=%v status=%s", tc.name, present, status, tc.present, tc.status)
		}
	}
}

func TestFinalizeReportTimestampSummary(t *testing.T) {
	now := time.Now().UnixMilli()
	report := &Report{
		Models: []ModelReport{{TargetID: "t", TargetName: "mock", Model: "m"}},
		Requests: []RequestReport{
			{Index: 1, TargetID: "t", Model: "m", RequestTime: now, Verdict: VerdictPass,
				TimestampPresent: true, TimestampStatus: TimestampCurrent, TimestampDeltaMs: 5000},
			{Index: 2, TargetID: "t", Model: "m", RequestTime: now, Verdict: VerdictPass,
				TimestampPresent: true, TimestampStatus: TimestampDrift, TimestampDeltaMs: -600000},
			{Index: 3, TargetID: "t", Model: "m", RequestTime: now, Verdict: VerdictPass,
				TimestampPresent: true, TimestampStatus: TimestampStale, TimestampDeltaMs: 2 * 86400 * 1000},
			{Index: 4, TargetID: "t", Model: "m", RequestTime: now, Verdict: VerdictInconclusive,
				TimestampStatus: TimestampMissing},
			{Index: 5, TargetID: "t", Model: "m", RequestTime: now, Verdict: VerdictError,
				TimestampStatus: TimestampNone},
		},
		Summary: Summary{Planned: 5},
	}
	finalizeReport(report)
	s := report.Summary
	if s.WithTimestamp != 3 || s.TimestampCurrent != 1 || s.TimestampDrift != 1 ||
		s.TimestampStale != 1 || s.TimestampMissing != 1 || s.TimestampNone != 1 {
		t.Fatalf("timestamp summary = %+v", s)
	}
	if s.MaxTimestampDeltaMs != 2*86400*1000 {
		t.Fatalf("max delta = %d", s.MaxTimestampDeltaMs)
	}
}

func TestBackfillTimestampsHistorical(t *testing.T) {
	now := time.Now().UnixMilli()
	report := &Report{
		Requests: []RequestReport{{
			Index: 1, RequestTime: now, Verdict: VerdictPass,
			Signatures: []SignatureInfo{{
				UnixTimestamp: time.Now().Unix(), TimestampSource: "field", SignedAtUTC8: "2026-12-17 10:00:00",
			}},
		}},
	}
	BackfillTimestamps(report)
	r := report.Requests[0]
	if !r.TimestampPresent || r.TimestampStatus != TimestampCurrent || r.TimestampSignedAt == "" {
		t.Fatalf("backfilled request = %+v", r)
	}
	if report.Summary.WithTimestamp != 1 || report.Summary.TimestampCurrent != 1 {
		t.Fatalf("backfilled summary = %+v", report.Summary)
	}
}

// TestNormalizeModelVariants 验证厂商前缀、命名空间与渠道变体后缀不会丢失模型名。
func TestNormalizeModelVariants(t *testing.T) {
	cases := map[string]string{
		"anthropic/claude-opus-5-5":                    "claude-opus-5-5",
		"claude-opus-5-5:free":                         "claude-opus-5-5",
		"anthropic.claude-3-5-sonnet-20240620-v1:0":    "claude-3-5-sonnet-20240620-v1",
		"us.anthropic.claude-3-5-sonnet-20240620-v1:0": "claude-3-5-sonnet-20240620-v1",
		"global.anthropic.claude-opus-5-5:0":           "claude-opus-5-5",
		"claude_opus_5_5":                              "claude-opus-5-5",
	}
	for in, want := range cases {
		if got := normalizeModel(in); got != want {
			t.Errorf("normalizeModel(%q) = %q, want %q", in, got, want)
		}
	}
}
