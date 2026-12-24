package authenticity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apiunit/internal/model"
	"apiunit/internal/store"
)

func streamCheck(checks []CheckReport, id string) *CheckReport {
	for i := range checks {
		if checks[i].ID == id {
			return &checks[i]
		}
	}
	return nil
}

func streamTestConfig(stream StreamConfig) Config {
	return Config{
		Targets: []TargetSpec{{TargetID: "placeholder", Models: []string{"gpt-6-luna"}, Protocol: "openai"}},
		Checks:  ChecksConfig{Stream: true},
		Stream:  stream,
	}
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event, data string) {
	if event != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", event)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	if flusher != nil {
		flusher.Flush()
	}
}

func TestStreamConfigDefaults(t *testing.T) {
	st, _ := testStore(t)
	raw, _ := json.Marshal(map[string]any{
		"targets": []map[string]any{{"targetId": "t", "models": []string{"m"}, "protocol": "auto"}},
		"checks":  map[string]any{"stream": true},
	})
	cfgAny, err := New(st).Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgAny.(*Config)
	if cfg.Stream.Prompt != streamDefaultPrompt ||
		cfg.Stream.MaxTokens != streamDefaultMaxTokens ||
		cfg.Stream.TimeoutMs != streamDefaultTimeoutMs ||
		cfg.Stream.MinTotalMs != streamDefaultMinTotalMs ||
		cfg.Stream.BurstWindowMs != streamDefaultBurstWindowMs {
		t.Fatalf("defaults = %+v", cfg.Stream)
	}
}

func TestStreamOpenAIStreamingPass(t *testing.T) {
	var checks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] != true {
			t.Errorf("stream=%v", body["stream"])
		}
		if opts, _ := body["stream_options"].(map[string]any); opts["include_usage"] != true {
			t.Errorf("stream_options=%v", body["stream_options"])
		}
		checks.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-stream","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		time.Sleep(30 * time.Millisecond)
		for _, s := range []string{"hello ", "world ", "stream"} {
			writeSSE(w, flusher, "", fmt.Sprintf(`{"id":"chatcmpl-stream","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":%q},"finish_reason":null}]}`, s))
			time.Sleep(30 * time.Millisecond)
		}
		writeSSE(w, flusher, "", `{"id":"chatcmpl-stream","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-stream","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`)
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 50, BurstWindowMs: 15,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report, runID := runModuleWithID(t, st, targetID, cfg)
	m := report.Models[0]
	for _, id := range []string{"SF1", "SF2", "SF3", "SF4"} {
		c := streamCheck(m.Checks, id)
		if c == nil {
			t.Fatalf("missing check %s: %+v", id, m.Checks)
		}
		if c.Status != StatusPass {
			t.Fatalf("%s status=%s evidence=%s", id, c.Status, c.Evidence)
		}
	}
	if m.Verdict == VerdictSuspicious || m.Verdict == VerdictCounterfeit {
		t.Fatalf("unexpected verdict %s", m.Verdict)
	}
	if checks.Load() != 1 {
		t.Fatalf("requests=%d", checks.Load())
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("missing stream item")
	}
	meta := items[0].Meta
	metrics, _ := meta["streamMetrics"].(map[string]any)
	if metrics == nil || metrics["contentChunks"] != float64(3) || metrics["pseudoStream"] != false {
		t.Fatalf("stream meta=%v", meta)
	}
	detail, err := st.GetItem(runID, items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.ResponseJSON, "data: [DONE]") || !strings.Contains(detail.ResponseJSON, "chat.completion.chunk") {
		t.Fatalf("raw response not preserved: %q", detail.ResponseJSON)
	}
}

func TestStreamPseudoSingleChunkSuspicious(t *testing.T) {
	long := strings.Repeat("word ", 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-fake","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		data, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-fake", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6-luna",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": long}, "finish_reason": "stop"}},
		})
		writeSSE(w, flusher, "", string(data))
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 10000, BurstWindowMs: 100,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	sf3 := streamCheck(m.Checks, "SF3")
	if sf3 == nil || sf3.Status != StatusFail {
		t.Fatalf("SF3=%+v checks=%+v", sf3, m.Checks)
	}
	if m.Verdict != VerdictSuspicious || m.Confidence != "medium" {
		t.Fatalf("verdict=%s confidence=%s", m.Verdict, m.Confidence)
	}
}

func TestStreamTimingAnomalyWarnOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-warn","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		time.Sleep(120 * time.Millisecond)
		for i := 0; i < 4; i++ {
			writeSSE(w, flusher, "", fmt.Sprintf(`{"id":"chatcmpl-warn","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"chunk-%d "},"finish_reason":null}]}`, i))
		}
		writeSSE(w, flusher, "", `{"id":"chatcmpl-warn","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 50, BurstWindowMs: 80,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	sf4 := streamCheck(m.Checks, "SF4")
	if sf4 == nil || sf4.Status != StatusWarn {
		t.Fatalf("SF4=%+v checks=%+v", sf4, m.Checks)
	}
	if m.Verdict == VerdictSuspicious || m.Verdict == VerdictCounterfeit {
		t.Fatalf("timing-only anomaly should not mark suspicious: verdict=%s", m.Verdict)
	}
}

func TestStreamNonSSEJSONSuspicious(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-json","object":"chat.completion","model":"gpt-6-luna","choices":[{"index":0,"message":{"role":"assistant","content":"full answer"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	sf1 := streamCheck(m.Checks, "SF1")
	if sf1 == nil || sf1.Status != StatusFail {
		t.Fatalf("SF1=%+v checks=%+v", sf1, m.Checks)
	}
	if m.Verdict != VerdictSuspicious {
		t.Fatalf("verdict=%s, want suspicious", m.Verdict)
	}
}

func TestStreamClaudePass(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] != true {
			t.Errorf("stream=%v", body["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "message_start", `{"type":"message_start","message":{"id":"msg_stream_1","type":"message","role":"assistant","model":"claude-opus-5-6","content":[],"stop_reason":null,"usage":{"input_tokens":12,"output_tokens":1}}}`)
		time.Sleep(30 * time.Millisecond)
		writeSSE(w, flusher, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		writeSSE(w, flusher, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello "}}`)
		time.Sleep(30 * time.Millisecond)
		writeSSE(w, flusher, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"claude"}}`)
		writeSSE(w, flusher, "content_block_stop", `{"type":"content_block_stop","index":0}`)
		writeSSE(w, flusher, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`)
		writeSSE(w, flusher, "message_stop", `{"type":"message_stop"}`)
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolClaude}, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 30, BurstWindowMs: 10,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-6"}, Protocol: "claude"}}
	report, runID := runModuleWithID(t, st, targetID, cfg)
	m := report.Models[0]
	for _, id := range []string{"SF1", "SF2", "SF3", "SF4"} {
		c := streamCheck(m.Checks, id)
		if c == nil || c.Status != StatusPass {
			t.Fatalf("%s=%+v checks=%+v", id, c, m.Checks)
		}
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("missing stream item")
	}
	detail, err := st.GetItem(runID, items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.OutputText, "hello claude") {
		t.Fatalf("output=%q", detail.OutputText)
	}
}

func TestStreamGeminiAIStudioPass(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-2.5-pro:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"candidates":[{"content":{"role":"model","parts":[{"text":"one "}]}}],"responseId":"resp_abc123","modelVersion":"gemini-2.5-pro-001","usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`)
		time.Sleep(30 * time.Millisecond)
		writeSSE(w, flusher, "", `{"candidates":[{"content":{"role":"model","parts":[{"text":"two"}]}}],"responseId":"resp_abc123","modelVersion":"gemini-2.5-pro-001","usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14}}`)
		time.Sleep(30 * time.Millisecond)
		writeSSE(w, flusher, "", `{"candidates":[{"content":{"role":"model","parts":[{"text":"three"}]},"finishReason":"STOP"}],"responseId":"resp_abc123","modelVersion":"gemini-2.5-pro-001","usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":6,"totalTokenCount":16}}`)
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "AIza-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 30, BurstWindowMs: 10,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gemini-2.5-pro"}, Protocol: "gemini"}}
	report, runID := runModuleWithID(t, st, targetID, cfg)
	m := report.Models[0]
	for _, id := range []string{"SF1", "SF2", "SF3", "SF4"} {
		c := streamCheck(m.Checks, id)
		if c == nil || c.Status != StatusPass {
			t.Fatalf("%s=%+v checks=%+v", id, c, m.Checks)
		}
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("missing stream item")
	}
	detail, err := st.GetItem(runID, items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.ResponseJSON, "resp_abc123") {
		t.Fatalf("raw response=%q", detail.ResponseJSON)
	}
	meta := items[0].Meta
	metrics, _ := meta["streamMetrics"].(map[string]any)
	if metrics == nil || metrics["responseId"] != "resp_abc123" {
		t.Fatalf("metrics=%v", metrics)
	}
}

func TestStreamVertexEndpoints(t *testing.T) {
	cases := []struct {
		name    string
		base    string
		model   string
		stream  bool
		want    string
		wantErr bool
	}{
		{
			name: "vertex regional", base: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google",
			model: "gemini-2.5-pro", stream: true,
			want: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name: "vertex non-stream", base: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google",
			model: "gemini-2.5-pro",
			want:  "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:generateContent",
		},
		{
			name: "vertex global with model path", base: "https://aiplatform.googleapis.com/v1/projects/proj/locations/global/publishers/google/models/gemini-2.5-pro",
			model: "gemini-2.5-pro", stream: true,
			want: "https://aiplatform.googleapis.com/v1/projects/proj/locations/global/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name: "vertex model resource name", base: "https://us-central1-aiplatform.googleapis.com",
			model: "projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro", stream: true,
			want: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name: "ai studio", base: "https://generativelanguage.googleapis.com",
			model: "gemini-2.5-pro", stream: true,
			want: "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name: "vertex missing project", base: "https://us-central1-aiplatform.googleapis.com",
			model: "gemini-2.5-pro", stream: true, wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := geminiEndpoint(tc.base, tc.model, tc.stream)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %s", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}

	vertexBase := "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google"
	target := model.TargetSecret{Target: model.Target{BaseURL: vertexBase, Protocol: model.ProtocolGemini}, APIKey: "ya29.oauth-token"}
	spec := TargetSpec{Protocol: "gemini"}
	endpoint, err := resolveStreamEndpoint(target, spec, model.ProtocolGemini, "gemini-2.5-pro")
	if err != nil {
		t.Fatal(err)
	}
	r := &modelRun{protocolName: model.ProtocolGemini, job: job{target: target, spec: spec}, headers: map[string]string{}}
	headers := r.streamHeaders(endpoint)
	if headers["Authorization"] != "Bearer ya29.oauth-token" {
		t.Fatalf("vertex auth header=%v", headers)
	}
	if headers["x-goog-api-key"] != "" {
		t.Fatalf("vertex should not send x-goog-api-key: %v", headers)
	}
}

func TestStreamAzureEndpointAndAuth(t *testing.T) {
	target := model.TargetSecret{
		Target: model.Target{BaseURL: "https://res.openai.azure.com", Protocol: model.ProtocolOpenAI},
		APIKey: "azure-key",
	}
	spec := TargetSpec{Protocol: "openai"}
	endpoint, err := resolveStreamEndpoint(target, spec, model.ProtocolOpenAI, "gpt-4o")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://res.openai.azure.com/openai/deployments/gpt-4o/chat/completions?api-version=2024-10-21"
	if endpoint != want {
		t.Fatalf("endpoint=%s, want %s", endpoint, want)
	}
	headers := authHeaders(target, spec, model.ProtocolOpenAI, endpoint)
	if headers["api-key"] != "azure-key" {
		t.Fatalf("azure auth headers=%v", headers)
	}
}

func TestStreamOptionsRejectedFallback(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := requests.Add(1)
		if n == 1 {
			if _, ok := body["stream_options"]; !ok {
				t.Errorf("first request should carry stream_options: %v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unknown parameter: 'stream_options'","type":"invalid_request_error"}}`))
			return
		}
		if _, ok := body["stream_options"]; ok {
			t.Errorf("fallback request should remove stream_options: %v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-fallback","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-fallback","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-fallback","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"b"},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	if requests.Load() != 2 {
		t.Fatalf("requests=%d, want 2", requests.Load())
	}
	for _, id := range []string{"SF1", "SF2", "SF3"} {
		if c := streamCheck(m.Checks, id); c == nil || c.Status != StatusPass {
			t.Fatalf("%s=%+v checks=%+v", id, c, m.Checks)
		}
	}
}

func TestStreamProtocolViolationsDetected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-bad","object":"chat.completion","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}]}`)
		writeSSE(w, flusher, "", `not-json`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-other","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"b"},"finish_reason":null}]}`)
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	sf2 := streamCheck(m.Checks, "SF2")
	if sf2 == nil || sf2.Status != StatusFail {
		t.Fatalf("SF2=%+v checks=%+v", sf2, m.Checks)
	}
	if m.Verdict == VerdictSuspicious {
		t.Fatalf("protocol violation without pseudo evidence should not mark suspicious")
	}
}
