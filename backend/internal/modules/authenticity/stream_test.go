package authenticity

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apiunit/internal/engine"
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
	if stream.Count == 0 {
		stream.Count = 1
	}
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
		cfg.Stream.BurstWindowMs != streamDefaultBurstWindowMs ||
		cfg.Stream.Count != streamDefaultCount {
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
	report, runID := runModuleWithID(t, st, targetID, cfg)
	m := report.Models[0]
	sf1 := streamCheck(m.Checks, "SF1")
	if sf1 == nil || sf1.Status != StatusFail {
		t.Fatalf("SF1=%+v checks=%+v", sf1, m.Checks)
	}
	if m.Verdict != VerdictSuspicious {
		t.Fatalf("verdict=%s, want suspicious", m.Verdict)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("missing stream item")
	}
	metrics, _ := items[0].Meta["streamMetrics"].(map[string]any)
	if metrics == nil || metrics["pseudoStream"] != true || metrics["httpStatus"] != float64(200) {
		t.Fatalf("missed early stream metrics: %v", items[0].Meta)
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
			name: "vertex without version", base: "https://us-central1-aiplatform.googleapis.com/projects/proj/locations/us-central1/publishers/google",
			model: "gemini-2.5-pro", stream: true,
			want: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name: "vertex with port", base: "https://us-central1-aiplatform.googleapis.com:443/v1/projects/proj/locations/us-central1/publishers/google",
			model: "gemini-2.5-pro", stream: true,
			want: "https://us-central1-aiplatform.googleapis.com:443/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		},
		{
			name: "vertex custom gateway path", base: "https://gateway.example.com/vertex/v1/projects/proj/locations/us-central1/publishers/google",
			model: "gemini-2.5-pro", stream: true,
			want: "https://gateway.example.com/vertex/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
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
	targetPort := model.TargetSecret{
		Target: model.Target{BaseURL: "https://us-central1-aiplatform.googleapis.com:443/v1/projects/proj/locations/us-central1/publishers/google", Protocol: model.ProtocolGemini},
		APIKey: "ya29.oauth-token",
	}
	endpointPort, err := resolveStreamEndpoint(targetPort, spec, model.ProtocolGemini, "gemini-2.5-pro")
	if err != nil {
		t.Fatal(err)
	}
	rPort := &modelRun{protocolName: model.ProtocolGemini, job: job{target: targetPort, spec: spec}, headers: map[string]string{}}
	if h := rPort.streamHeaders(endpointPort); h["Authorization"] != "Bearer ya29.oauth-token" {
		t.Fatalf("vertex with port auth header=%v", h)
	}
	if h := authHeaders(targetPort, spec, model.ProtocolGemini, "https://us-central1-aiplatform.googleapis.com:443/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-pro:generateContent"); h["Authorization"] != "Bearer ya29.oauth-token" {
		t.Fatalf("non-stream vertex with port auth header=%v", h)
	}
	gatewayTarget := model.TargetSecret{
		Target: model.Target{BaseURL: "https://gateway.example.com/vertex/v1/projects/proj/locations/us-central1/publishers/google", Protocol: model.ProtocolGemini},
		APIKey: "ya29.oauth-token",
	}
	gatewayEndpoint, err := resolveStreamEndpoint(gatewayTarget, spec, model.ProtocolGemini, "gemini-2.5-pro")
	if err != nil {
		t.Fatal(err)
	}
	rGateway := &modelRun{protocolName: model.ProtocolGemini, job: job{target: gatewayTarget, spec: spec}, headers: map[string]string{}}
	h := rGateway.streamHeaders(gatewayEndpoint)
	if h["Authorization"] != "Bearer ya29.oauth-token" || h["x-goog-api-key"] != "" {
		t.Fatalf("custom vertex gateway auth header=%v", h)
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
			_, _ = w.Write([]byte(`{"error":{"message":"invalid request body","type":"invalid_request_error"}}`))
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

func TestStreamReasoningTokensDoNotMakeShortAnswerPseudo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-reason","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-reason","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-reason","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":300,"total_tokens":310,"completion_tokens_details":{"reasoning_tokens":299}}}`)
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
	if sf3 == nil || sf3.Status == StatusFail {
		t.Fatalf("SF3=%+v checks=%+v", sf3, m.Checks)
	}
	if m.Verdict == VerdictSuspicious || m.Verdict == VerdictCounterfeit {
		t.Fatalf("short visible answer with hidden reasoning should not be suspicious: %s", m.Verdict)
	}
}

func TestStreamMissingTerminalNotSuspicious(t *testing.T) {
	long := strings.Repeat("word ", 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-cut","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		data, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-cut", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6-luna",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": long}, "finish_reason": nil}},
		})
		writeSSE(w, flusher, "", string(data))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 10, BurstWindowMs: 100,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	if m.Verdict == VerdictSuspicious || m.Verdict == VerdictCounterfeit {
		t.Fatalf("missing terminal should not be suspicious: %s", m.Verdict)
	}
	if c := streamCheck(m.Checks, "SF2"); c == nil || c.Status != StatusFail {
		t.Fatalf("SF2=%+v checks=%+v", c, m.Checks)
	}
	for _, id := range []string{"SF3", "SF4"} {
		if c := streamCheck(m.Checks, id); c == nil || c.Status != StatusNA {
			t.Fatalf("%s=%+v checks=%+v", id, c, m.Checks)
		}
	}
}

func TestEvaluateStreamReadErrorAndLimitNotSuspicious(t *testing.T) {
	long := strings.Repeat("word ", 50)
	events := []streamEvent{
		{Data: `{"id":"x","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`, AtMs: 1},
		{Data: fmt.Sprintf(`{"id":"x","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`, long), AtMs: 2},
		{Data: "[DONE]", AtMs: 2},
	}
	cfg := StreamConfig{Prompt: "p", MaxTokens: 512, TimeoutMs: 5000, MinTotalMs: 100, BurstWindowMs: 100}
	res := streamHTTPResult{Status: 200, ContentType: "text/event-stream", TotalMs: 5000, Events: events, ReadErr: io.ErrUnexpectedEOF}
	ev := evaluateStream(model.ProtocolOpenAI, res, cfg)
	if ev.Suspicious {
		t.Fatalf("read error should not mark suspicious")
	}
	if ev.RunError == "" {
		t.Fatal("read error should set run error")
	}
	for _, id := range []string{"SF3", "SF4"} {
		if c := streamCheck(ev.Checks, id); c == nil || c.Status != StatusNA {
			t.Fatalf("%s=%+v checks=%+v", id, c, ev.Checks)
		}
	}

	res2 := res
	res2.ReadErr = nil
	res2.LimitReached = true
	ev2 := evaluateStream(model.ProtocolOpenAI, res2, cfg)
	if ev2.Suspicious {
		t.Fatalf("limit reached should not mark suspicious")
	}
	if c := streamCheck(ev2.Checks, "SF2"); c == nil || c.Status != StatusFail {
		t.Fatalf("SF2=%+v checks=%+v", c, ev2.Checks)
	}
	for _, id := range []string{"SF3", "SF4"} {
		if c := streamCheck(ev2.Checks, id); c == nil || c.Status != StatusNA {
			t.Fatalf("%s=%+v checks=%+v", id, c, ev2.Checks)
		}
	}
}

func TestStreamShortTotalTimingAnomalyWarns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-short","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		time.Sleep(100 * time.Millisecond)
		for i := 0; i < 3; i++ {
			writeSSE(w, flusher, "", fmt.Sprintf(`{"id":"chatcmpl-short","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"x%d"},"finish_reason":null}]}`, i))
		}
		writeSSE(w, flusher, "", `{"id":"chatcmpl-short","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 10000, BurstWindowMs: 80,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	sf4 := streamCheck(m.Checks, "SF4")
	if sf4 == nil || sf4.Status != StatusWarn || !strings.Contains(sf4.Evidence, "总耗时低于判定阈值") {
		t.Fatalf("SF4=%+v checks=%+v", sf4, m.Checks)
	}
	if strings.Contains(sf4.Evidence, " ms") || !strings.Contains(sf4.Evidence, "s") {
		t.Fatalf("SF4 evidence should use seconds: %s", sf4.Evidence)
	}
}

func TestEvaluateStreamSingleShortBlockWording(t *testing.T) {
	events := []streamEvent{
		{Data: `{"id":"x","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`, AtMs: 1},
		{Data: `{"id":"x","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop"}]}`, AtMs: 900},
		{Data: "[DONE]", AtMs: 950},
	}
	cfg := StreamConfig{Prompt: "p", MaxTokens: 512, TimeoutMs: 5000, MinTotalMs: 100, BurstWindowMs: 100}
	ev := evaluateStream(model.ProtocolOpenAI, streamHTTPResult{Status: 200, ContentType: "text/event-stream", TotalMs: 950, Events: events}, cfg)
	sf4 := streamCheck(ev.Checks, "SF4")
	if sf4 == nil || sf4.Status != StatusWarn {
		t.Fatalf("SF4=%+v checks=%+v", sf4, ev.Checks)
	}
	if strings.Contains(sf4.Evidence, "分块数正常") {
		t.Fatalf("contradictory SF4 evidence: %s", sf4.Evidence)
	}
}

func TestStreamTruncatedMetaAndEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-trunc","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-trunc","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}]}`)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-trunc","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"b"},"finish_reason":"stop"}]}`)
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
	cfg.Thresholds.MaxResponseBytes = 100
	report, runID := runModuleWithID(t, st, targetID, cfg)
	m := report.Models[0]
	sf1 := streamCheck(m.Checks, "SF1")
	if sf1 == nil || !strings.Contains(sf1.Evidence, "已截断") {
		t.Fatalf("SF1=%+v checks=%+v", sf1, m.Checks)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 || items[0].Meta["truncated"] != true {
		t.Fatalf("items=%+v", items)
	}
}

func TestStreamAuthFailureMarksRunError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key","type":"authentication_error"}}`))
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
	if m.Verdict != VerdictError {
		t.Fatalf("verdict=%s, want error; checks=%+v", m.Verdict, m.Checks)
	}
	if c := streamCheck(m.Checks, "SF1"); c == nil || c.Status != StatusFail {
		t.Fatalf("SF1=%+v", c)
	}
}

func TestStreamUnsupportedEndpointMarkedNA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"streaming is not supported for this model","type":"invalid_request_error"}}`))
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
	if c := streamCheck(m.Checks, "SF1"); c == nil || c.Status != StatusNA {
		t.Fatalf("SF1=%+v checks=%+v", c, m.Checks)
	}
	if m.Verdict != VerdictInconclusive {
		t.Fatalf("verdict=%s, want inconclusive", m.Verdict)
	}
}

func TestEvaluateStreamGeminiReasoningDoesNotHideShortAnswer(t *testing.T) {
	content := strings.Repeat("a", 60)
	data := fmt.Sprintf(`{"candidates":[{"content":{"role":"model","parts":[{"text":%q}]},"finishReason":"STOP"}],"responseId":"resp_reason","modelVersion":"gemini-2.5-pro-001","usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":100,"thoughtsTokenCount":300,"totalTokenCount":410}}`, content)
	events := []streamEvent{{Data: data, AtMs: 500}}
	cfg := StreamConfig{Prompt: "p", MaxTokens: 512, TimeoutMs: 5000, MinTotalMs: 100, BurstWindowMs: 100}
	ev := evaluateStream(model.ProtocolGemini, streamHTTPResult{Status: 200, ContentType: "text/event-stream", TotalMs: 600, Events: events}, cfg)
	if c := streamCheck(ev.Checks, "SF3"); c == nil || c.Status != StatusFail {
		t.Fatalf("Gemini candidatesTokenCount should count as visible completion: %+v checks=%+v", c, ev.Checks)
	}
	if !ev.Suspicious {
		t.Fatal("single-chunk Gemini answer with enough visible completion tokens should be suspicious")
	}
}

func TestOpenAIStreamContentAndReasoningRunesConsistent(t *testing.T) {
	longReasoning := strings.Repeat("r", 200)
	data := fmt.Sprintf(`{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"OK","reasoning_content":%q},"finish_reason":"stop"}]}`, longReasoning)
	a := analyzeOpenAIStream([]streamEvent{{Data: data, AtMs: 1}, {Data: "[DONE]", AtMs: 2}})
	if a.ContentChunks != 1 || a.ContentRunes != 2 {
		t.Fatalf("chunks=%d runes=%d, want 1/2", a.ContentChunks, a.ContentRunes)
	}
}

func TestStreamOpenAIMissingDoneNotSuspicious(t *testing.T) {
	long := strings.Repeat("word ", 50)
	data, _ := json.Marshal(map[string]any{
		"id": "chatcmpl-nodone", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6-luna",
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": long}, "finish_reason": "stop"}},
	})
	events := []streamEvent{{Data: string(data), AtMs: 900}}
	cfg := StreamConfig{Prompt: "p", MaxTokens: 512, TimeoutMs: 5000, MinTotalMs: 100, BurstWindowMs: 100}
	ev := evaluateStream(model.ProtocolOpenAI, streamHTTPResult{Status: 200, ContentType: "text/event-stream", TotalMs: 950, Events: events}, cfg)
	if ev.Suspicious {
		t.Fatalf("missing [DONE] should not trigger pseudo-stream: %+v", ev.Checks)
	}
	if c := streamCheck(ev.Checks, "SF2"); c == nil || c.Status != StatusWarn {
		t.Fatalf("SF2=%+v checks=%+v", c, ev.Checks)
	}
	for _, id := range []string{"SF3", "SF4"} {
		if c := streamCheck(ev.Checks, id); c == nil || c.Status != StatusNA {
			t.Fatalf("%s=%+v checks=%+v", id, c, ev.Checks)
		}
	}
}

func TestEvaluateStreamBufferedFourChunksSuspicious(t *testing.T) {
	chunkText := strings.Repeat("x", 250)
	makeChunk := func(finish any) string {
		data, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-burst", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6-luna",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": chunkText}, "finish_reason": finish}},
		})
		return string(data)
	}
	role := `{"id":"chatcmpl-burst","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`
	events := []streamEvent{
		{Data: role, AtMs: 1},
		{Data: makeChunk(nil), AtMs: 900},
		{Data: makeChunk(nil), AtMs: 902},
		{Data: makeChunk(nil), AtMs: 904},
		{Data: makeChunk("stop"), AtMs: 906},
		{Data: "[DONE]", AtMs: 907},
	}
	cfg := StreamConfig{Prompt: "p", MaxTokens: 512, TimeoutMs: 5000, MinTotalMs: 100, BurstWindowMs: 100}
	ev := evaluateStream(model.ProtocolOpenAI, streamHTTPResult{Status: 200, ContentType: "text/event-stream", TotalMs: 910, Events: events}, cfg)
	if c := streamCheck(ev.Checks, "SF4"); c == nil || c.Status != StatusFail {
		t.Fatalf("SF4=%+v checks=%+v", c, ev.Checks)
	}
	if !ev.Suspicious {
		t.Fatal("buffered 4-chunk large answer should be suspicious")
	}
}

func TestStreamOptionsFallbackPolicy(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"generic invalid body", `{"error":{"message":"invalid request body","type":"invalid_request_error"}}`, true},
		{"stream options mentioned", `{"error":{"message":"Unknown parameter: stream_options"}}`, true},
		{"incorrect api key", `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`, false},
		{"model not found", `{"error":{"message":"The model gpt-x does not exist"}}`, false},
		{"unrelated param", `{"error":{"message":"max_tokens too large"}}`, false},
	}
	for _, tc := range cases {
		if got := streamOptionsFallbackAllowed([]byte(tc.body)); got != tc.want {
			t.Fatalf("%s: got=%v want=%v", tc.name, got, tc.want)
		}
	}
}

func TestStreamBadAPIKey400MarksRunErrorWithoutRetry(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`))
	}))
	defer srv.Close()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	if requests.Load() != 1 {
		t.Fatalf("auth 400 should not retry without stream_options: requests=%d", requests.Load())
	}
	if report.Models[0].Verdict != VerdictError {
		t.Fatalf("verdict=%s, want error", report.Models[0].Verdict)
	}
}

func TestStreamGeneric404NotNA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	if c := streamCheck(m.Checks, "SF1"); c == nil || c.Status != StatusFail {
		t.Fatalf("generic 404 should fail SF1, got %+v", c)
	}
	if m.Verdict != VerdictError {
		t.Fatalf("verdict=%s, want error", m.Verdict)
	}
}

func TestStreamErrorBodyTruncatedFlag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"` + strings.Repeat("x", 500) + `"}}`))
	}))
	defer srv.Close()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	cfg.Thresholds.MaxResponseBytes = 100
	_, runID := runModuleWithID(t, st, targetID, cfg)
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 || items[0].Meta["truncated"] != true {
		t.Fatalf("error body truncation not flagged: %+v", items)
	}
}

func TestStreamUnsupportedReasonRequiresExplicitStreamCapabilityError(t *testing.T) {
	if ok, _ := streamUnsupportedReason(http.StatusBadRequest, `{"error":{"message":"max_tokens is invalid for streaming"}}`); ok {
		t.Fatal("parameter error mentioning streaming should not be classified as unsupported")
	}
	if ok, _ := streamUnsupportedReason(http.StatusNotFound, "404 page not found"); ok {
		t.Fatal("generic 404 should not be classified as unsupported streaming")
	}
	if ok, _ := streamUnsupportedReason(http.StatusBadRequest, `{"error":{"message":"streaming is not supported for this model"}}`); !ok {
		t.Fatal("explicit streaming unsupported error should be recognized")
	}
	if ok, _ := streamUnsupportedReason(http.StatusUnprocessableEntity, `{"error":{"message":"streamGenerateContent is unsupported"}}`); !ok {
		t.Fatal("422 explicit streaming unsupported error should be recognized")
	}
}

func TestStreamMultiAttemptsAggregationAndTimeline(t *testing.T) {
	var requests atomic.Int32
	long := strings.Repeat("word ", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-multi","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		if n == 2 {
			data, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-multi", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6-luna",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": long}, "finish_reason": "stop"}},
			})
			writeSSE(w, flusher, "", string(data))
			writeSSE(w, flusher, "", "[DONE]")
			return
		}
		for _, part := range []string{"hello ", "world"} {
			data, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-multi", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6-luna",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": part}, "finish_reason": nil}},
			})
			writeSSE(w, flusher, "", string(data))
		}
		writeSSE(w, flusher, "", `{"id":"chatcmpl-multi","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 10000, BurstWindowMs: 100, Count: 3,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report, runID := runModuleWithID(t, st, targetID, cfg)
	m := report.Models[0]
	if requests.Load() != 3 {
		t.Fatalf("requests=%d, want 3", requests.Load())
	}
	sf3 := streamCheck(m.Checks, "SF3")
	if sf3 == nil || sf3.Status != StatusFail {
		t.Fatalf("SF3=%+v checks=%+v", sf3, m.Checks)
	}
	if !strings.Contains(sf3.Evidence, "第 2/3 次（失败）") || !strings.Contains(sf3.Evidence, "通过 2") {
		t.Fatalf("aggregate SF3 evidence=%s", sf3.Evidence)
	}
	if c := streamCheck(m.Checks, "SF1"); c == nil || c.Status != StatusPass || !strings.Contains(c.Evidence, "3/3 次返回 SSE 事件流") {
		t.Fatalf("SF1=%+v", c)
	}
	if m.Verdict != VerdictSuspicious || m.Confidence != "medium" {
		t.Fatalf("verdict=%s confidence=%s", m.Verdict, m.Confidence)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupStream, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("stream items=%d, want 3", len(items))
	}
	seenIndex := map[float64]bool{}
	for _, it := range items {
		idx, _ := it.Meta["streamIndex"].(float64)
		total, _ := it.Meta["streamTotal"].(float64)
		seenIndex[idx] = true
		if total != 3 || idx < 1 || idx > 3 {
			t.Fatalf("bad stream index/total meta: %v", it.Meta)
		}
		timeline, _ := it.Meta["streamTimelineMs"].([]any)
		if len(timeline) == 0 {
			t.Fatalf("missing stream timeline: %v", it.Meta)
		}
	}
	if !seenIndex[1] || !seenIndex[2] || !seenIndex[3] {
		t.Fatalf("indices=%v", seenIndex)
	}
}

func TestStreamMultiAttemptsAllPassSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-sum","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`)
		time.Sleep(20 * time.Millisecond)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-sum","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}]}`)
		time.Sleep(20 * time.Millisecond)
		writeSSE(w, flusher, "", `{"id":"chatcmpl-sum","object":"chat.completion.chunk","created":1,"model":"gpt-6-luna","choices":[{"index":0,"delta":{"content":"b"},"finish_reason":"stop"}]}`)
		writeSSE(w, flusher, "", "[DONE]")
	}))
	defer srv.Close()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{
		Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000,
		MinTotalMs: 10000, BurstWindowMs: 10, Count: 2,
	})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report := runModuleWith(t, st, targetID, cfg)
	m := report.Models[0]
	sf4 := streamCheck(m.Checks, "SF4")
	if sf4 == nil || sf4.Status != StatusPass || !strings.Contains(sf4.Evidence, "未评估") ||
		strings.Contains(sf4.Evidence, "时间分布正常") {
		t.Fatalf("SF4=%+v checks=%+v", sf4, m.Checks)
	}
	if !strings.Contains(sf4.Evidence, "TTFT") || strings.Contains(sf4.Evidence, " ms") {
		t.Fatalf("SF4 range evidence=%s", sf4.Evidence)
	}
	// 达到判定阈值时汇总应明确写时间分布正常。
	cfg.Stream.MinTotalMs = 10
	cfg.Stream.BurstWindowMs = 10
	report = runModuleWith(t, st, targetID, cfg)
	m = report.Models[0]
	sf4 = streamCheck(m.Checks, "SF4")
	if sf4 == nil || sf4.Status != StatusPass || !strings.Contains(sf4.Evidence, "2/2 次时间分布正常") {
		t.Fatalf("usable timing SF4=%+v checks=%+v", sf4, m.Checks)
	}
}

func TestStreamMultiAttemptsStopEarlyOnFatalError(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key","type":"authentication_error"}}`))
	}))
	defer srv.Close()
	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := streamTestConfig(StreamConfig{Prompt: "write a long answer", MaxTokens: 512, TimeoutMs: 5000, Count: 3})
	cfg.Targets = []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}}
	report, runID := runModuleWithID(t, st, targetID, cfg)
	if requests.Load() != 1 {
		t.Fatalf("fatal error should stop remaining attempts: requests=%d", requests.Load())
	}
	if report.Models[0].Verdict != VerdictError {
		t.Fatalf("verdict=%s, want error", report.Models[0].Verdict)
	}
	if c := streamCheck(report.Models[0].Checks, "SF1"); c == nil || c.Status != StatusFail || !strings.Contains(c.Evidence, "实际执行 1/3 次") {
		t.Fatalf("SF1=%+v", c)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupStream, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Meta["streamStoppedEarly"] != true || items[0].Meta["streamTotal"] != float64(3) {
		t.Fatalf("items=%+v", items)
	}
}

func TestStreamCountValidation(t *testing.T) {
	st, _ := testStore(t)
	raw, _ := json.Marshal(map[string]any{
		"targets": []map[string]any{{"targetId": "t", "models": []string{"m"}, "protocol": "auto"}},
		"checks":  map[string]any{"stream": true},
		"stream":  map[string]any{"count": 11},
	})
	if _, err := New(st).Validate(raw); err == nil || !strings.Contains(err.Error(), "1-10") {
		t.Fatalf("expected count validation error, got %v", err)
	}
	rawNeg, _ := json.Marshal(map[string]any{
		"targets": []map[string]any{{"targetId": "t", "models": []string{"m"}, "protocol": "auto"}},
		"checks":  map[string]any{"stream": true},
		"stream":  map[string]any{"count": -1},
	})
	if _, err := New(st).Validate(rawNeg); err == nil || !strings.Contains(err.Error(), "1-10") {
		t.Fatalf("negative count should fail validation, got %v", err)
	}
}

func TestAggregateStreamChecksAllNAEvidence(t *testing.T) {
	mk := func(idx int) streamAttempt {
		checks := make([]CheckReport, 0, 4)
		for _, def := range streamCheckDefs {
			checks = append(checks, CheckReport{ID: def.id, Group: GroupStream, Name: def.name, Status: StatusNA, Weight: WeightHard, CaseID: fmt.Sprintf("stream.sse.%d", idx), Evidence: "上游不支持流式请求（HTTP 405）"})
		}
		return streamAttempt{index: idx, ev: streamEvaluation{Checks: checks, Meta: map[string]any{"streamMetrics": map[string]any{}}}}
	}
	checks, suspicious := aggregateStreamChecks([]streamAttempt{mk(1), mk(2), mk(3)}, StreamConfig{}, 3, "")
	if suspicious {
		t.Fatal("all NA should not be suspicious")
	}
	for _, c := range checks {
		if c.Status != StatusNA || strings.Contains(c.Evidence, "0/3 次通过") || !strings.Contains(c.Evidence, "N/A 3") {
			t.Fatalf("unexpected aggregate NA check: %+v", c)
		}
	}
}

func TestRunStreamCheckCanceledBeforeFirstAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := &Config{
		Stream:     StreamConfig{Prompt: "p", MaxTokens: 512, TimeoutMs: 5000, Count: 3},
		Retry:      engine.RetryPolicy{BackoffMs: 800, MaxBackoffMs: 5000},
		Thresholds: Thresholds{MaxResponseBytes: 8 << 20},
	}
	target := model.TargetSecret{Target: model.Target{BaseURL: "https://example.com", Protocol: model.ProtocolOpenAI}, APIKey: "sk-test"}
	spec := TargetSpec{Protocol: "openai"}
	r := &modelRun{
		ctx: ctx, cfg: cfg, protocolName: model.ProtocolOpenAI,
		job: job{target: target, spec: spec, model: "gpt-test"},
	}
	r.runStreamCheck()
	if len(r.checks) != 4 {
		t.Fatalf("checks=%d, want 4", len(r.checks))
	}
	if r.checks[0].ID != "SF1" || r.checks[0].Status != StatusFail || !strings.Contains(r.checks[0].Evidence, "运行取消") {
		t.Fatalf("SF1=%+v", r.checks[0])
	}
	for _, c := range r.checks[1:] {
		if c.Status != StatusNA || !strings.Contains(c.Evidence, "运行取消") {
			t.Fatalf("expected NA checks with cancel reason, got %+v", c)
		}
	}
}
