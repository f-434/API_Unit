package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apiunit/internal/model"
)

// TestIsOpenAIReasoningVariants 验证命名空间和渠道变体后缀不影响推理模型判断。
func TestIsOpenAIReasoningVariants(t *testing.T) {
	for _, name := range []string{"o3-mini", "openai/o3-mini", "openai:o1-mini", "gpt-5.5:free", "ft:gpt-5"} {
		if !isOpenAIReasoning(name) {
			t.Errorf("isOpenAIReasoning(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"gpt-4o", "gemini-2.5-pro:free", "claude-sonnet"} {
		if isOpenAIReasoning(name) {
			t.Errorf("isOpenAIReasoning(%q) = true, want false", name)
		}
	}
}

// TestAppendLimited 验证流式正文/推理文本按上限截断，且不切断 UTF-8 字符。
func TestAppendLimited(t *testing.T) {
	var s strings.Builder
	if appendLimited(&s, "hello", 10) || s.String() != "hello" {
		t.Fatalf("appendLimited 未按预期追加: %q", s.String())
	}
	if !appendLimited(&s, "world", 8) || s.String() != "hellowor" {
		t.Fatalf("appendLimited 截断结果异常: %q", s.String())
	}
	var cn strings.Builder
	if !appendLimited(&cn, "你好", 4) || cn.String() != "你" {
		t.Fatalf("appendLimited 应回退到完整 UTF-8 字符: %q", cn.String())
	}
}

// TestClientDoesNotFollowCrossHostRedirect 验证带凭据的请求不会跟随跨主机重定向，
// 避免 x-api-key / x-goog-api-key 被转发到其他地址。
func TestClientDoesNotFollowCrossHostRedirect(t *testing.T) {
	var leaked int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&leaked, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusFound)
	}))
	defer redirect.Close()

	c := NewClient()
	out, err := c.Do(context.Background(), TargetInfo{
		BaseURL: redirect.URL, APIKey: "secret", Protocol: model.ProtocolOpenAI,
	}, ChatRequest{Model: "gpt-4o", Messages: []ChatMessage{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	if out.Status != http.StatusFound {
		t.Fatalf("status = %d, want 302（不跟随跨主机重定向）", out.Status)
	}
	if got := atomic.LoadInt32(&leaked); got != 0 {
		t.Fatalf("跨主机目标收到了 %d 次请求，凭据可能已泄漏", got)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"api.example.com", "https://api.example.com"},
		{"https://api.example.com/", "https://api.example.com"},
		{"https://api.example.com/v1", "https://api.example.com"},
		{"https://api.example.com/v1/chat/completions", "https://api.example.com"},
		{"https://api.example.com/prefix/v1/chat/completions?x=1", "https://api.example.com/prefix"},
		{"http://127.0.0.1:3000/v1beta/models/gemini-2.5-pro:generateContent", "http://127.0.0.1:3000"},
		{"https://relay.example.com/api/v1/models", "https://relay.example.com/api"},
	}
	for _, c := range cases {
		got, err := NormalizeBaseURL(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("%s => %s, want %s", c.in, got, c.want)
		}
	}
	if _, err := NormalizeBaseURL("ftp://x"); err == nil {
		t.Error("expected scheme error")
	}
}

func TestBuildGeminiRichRequest(t *testing.T) {
	temp := 0.2
	topK := 40
	budget := 1024
	req := ChatRequest{
		Model: "gemini-2.5-flash",
		Messages: []ChatMessage{
			{Role: "system", Content: "be safe"},
			{Role: "user", Parts: []ContentPart{
				{Type: "text", Text: "describe"},
				{Type: "image", URL: "https://example.com/a.png", MimeType: "image/png"},
			}},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "lookup", Arguments: `{"q":"x"}`}}},
			{Role: "tool", Name: "lookup", ToolCallID: "c1", Content: `{"result":"ok"}`},
		},
		Tools:           []Tool{{Name: "lookup", Description: "look things up", Parameters: map[string]any{"type": "object"}}},
		ToolChoice:      "lookup",
		BuiltinTools:    []string{"google_search"},
		SafetySettings:  []SafetySetting{{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"}},
		CachedContent:   "cachedContents/abc",
		MaxTokens:       128,
		Temperature:     &temp,
		TopK:            &topK,
		ThinkingBudget:  &budget,
		ExtraGeneration: map[string]any{"foo": "bar"},
		ExtraBody:       map[string]any{"metadata": map[string]any{"trace": "t1"}},
	}
	b, err := BuildBody(model.ProtocolGemini, req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"systemInstruction", "contents", "tools", "toolConfig", "generationConfig", "safetySettings", "cachedContent", "metadata"} {
		if _, ok := body[key]; !ok {
			t.Errorf("gemini body missing %s: %s", key, string(b))
		}
	}
	gen := body["generationConfig"].(map[string]any)
	if gen["topK"].(float64) != 40 || gen["foo"] != "bar" {
		t.Errorf("generationConfig mismatch: %v", gen)
	}
	contents := body["contents"].([]any)
	toolMsg := contents[len(contents)-1].(map[string]any)
	parts := toolMsg["parts"].([]any)
	foundResponse := false
	for _, p := range parts {
		if _, ok := p.(map[string]any)["functionResponse"]; ok {
			foundResponse = true
		}
	}
	if !foundResponse {
		t.Errorf("missing functionResponse: %v", parts)
	}
}

func TestBuildClaudeRichRequest(t *testing.T) {
	topK := 10
	req := ChatRequest{
		Model: "claude-sonnet",
		Messages: []ChatMessage{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hello"},
			{Role: "tool", ToolCallID: "toolu_1", Content: "tool result"},
		},
		Tools:      []Tool{{Name: "get", Description: "desc", Parameters: map[string]any{"type": "object"}}},
		ToolChoice: "get",
		TopK:       &topK,
		MaxTokens:  64,
	}
	b, err := BuildBody(model.ProtocolClaude, req)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"system":"sys"`, `"tool_result"`, `"tool_use_id":"toolu_1"`, `"input_schema"`, `"top_k":10`} {
		if !strings.Contains(s, want) {
			t.Errorf("claude body missing %s: %s", want, s)
		}
	}
}

func TestBuildOpenAIRichRequest(t *testing.T) {
	req := ChatRequest{
		Model: "gpt-4o-mini",
		Messages: []ChatMessage{
			{Role: "user", Parts: []ContentPart{{Type: "text", Text: "see"}, {Type: "image", URL: "https://x/y.png"}}},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Name: "fn", Arguments: `{}`}}},
			{Role: "tool", ToolCallID: "call_1", Content: "done"},
		},
		Tools:        []Tool{{Name: "fn", Description: "d"}},
		ToolChoice:   "required",
		BuiltinTools: []string{"web_search"},
		MaxTokens:    32,
	}
	b, err := BuildBody(model.ProtocolOpenAI, req)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"image_url"`, `"tool_calls"`, `"tool_call_id":"call_1"`, `"tool_choice":"required"`, `"web_search_options"`} {
		if !strings.Contains(s, want) {
			t.Errorf("openai body missing %s: %s", want, s)
		}
	}
}

// n（候选数量）只在显式多候选且模型支持时发送：默认值 1 无需下发，
// gpt-6.2 等推理模型会因请求体中出现 n 而直接报错。
func TestBuildOpenAIBodyCandidateCount(t *testing.T) {
	count := 2
	cases := []struct {
		name  string
		model string
		count *int
		wantN bool
	}{
		{"推理模型默认不带 n", "gpt-6.2", nil, false},
		{"推理模型多候选也不带 n", "gpt-6.2", &count, false},
		{"普通模型默认不带 n", "gpt-4o", nil, false},
		{"普通模型多候选带 n", "gpt-4o", &count, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := BuildBody(model.ProtocolOpenAI, ChatRequest{
				Model:          c.model,
				Messages:       []ChatMessage{{Role: "user", Content: "hi"}},
				CandidateCount: c.count,
			})
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.Unmarshal(b, &body); err != nil {
				t.Fatal(err)
			}
			n, ok := body["n"]
			if ok != c.wantN {
				t.Fatalf("n present=%t, want %t: %s", ok, c.wantN, b)
			}
			if c.wantN && n.(float64) != 2 {
				t.Fatalf("n=%v, want 2", n)
			}
		})
	}
}

func TestParseAPIError(t *testing.T) {
	msg, code := ParseAPIError([]byte(`{"error":{"message":"no channel","code":"model_not_found"}}`))
	if msg != "no channel" || code != "model_not_found" {
		t.Errorf("got %q %q", msg, code)
	}
	msg, code = ParseAPIError([]byte(`<html><body>bad gateway</body></html>`))
	if msg != "bad gateway" || code != "" {
		t.Errorf("html strip got %q %q", msg, code)
	}
}

func TestStreamSuccessRequiresContentAndTerminal(t *testing.T) {
	cases := []struct {
		name     string
		protocol model.Protocol
		stream   string
		wantOK   bool
		wantCode string
	}{
		{
			name:     "usage only with done is empty",
			protocol: model.ProtocolOpenAI,
			stream:   "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":0}}\n\ndata: [DONE]\n\n",
			wantOK:   false,
			wantCode: "empty",
		},
		{
			name:     "text but no terminal marker is interrupted",
			protocol: model.ProtocolOpenAI,
			stream:   "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n",
			wantOK:   false,
			wantCode: "stream",
		},
		{
			name:     "text with finish reason is ok",
			protocol: model.ProtocolOpenAI,
			stream:   "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n",
			wantOK:   true,
		},
		{
			name:     "garbage chunk without content is not a payload",
			protocol: model.ProtocolOpenAI,
			stream:   "data: 当前分组上游负载已饱和\n\n",
			wantOK:   false,
			wantCode: "protocol",
		},
		{
			name:     "claude without message_stop is interrupted",
			protocol: model.ProtocolClaude,
			stream:   "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n",
			wantOK:   false,
			wantCode: "stream",
		},
		{
			name:     "gemini empty candidate is empty",
			protocol: model.ProtocolGemini,
			stream:   "data: {\"candidates\":[{\"content\":{\"parts\":[]},\"finishReason\":\"MAX_TOKENS\"}],\"usageMetadata\":{\"promptTokenCount\":8}}\n\n",
			wantOK:   false,
			wantCode: "empty",
		},
		{
			name:     "gemini text with finish reason is ok",
			protocol: model.ProtocolGemini,
			stream:   "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]},\"finishReason\":\"STOP\"}]}\n\n",
			wantOK:   true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := &Outcome{}
			has, err := parseStream(c.protocol, strings.NewReader(c.stream), out, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			ok := finalizeStream(out, has)
			if ok != c.wantOK {
				t.Fatalf("ok=%v want %v (out=%+v)", ok, c.wantOK, out)
			}
			if c.wantCode != "" && out.ErrorCode != c.wantCode {
				t.Errorf("code=%q want %q (%s)", out.ErrorCode, c.wantCode, out.ErrorMessage)
			}
		})
	}
}

func TestJSONSuccessRequiresContent(t *testing.T) {
	out := &Outcome{}
	body := `{"candidates":[{"content":{"parts":[]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":8,"totalTokenCount":8}}`
	has, err := parseJSONPayload(model.ProtocolGemini, []byte(body), out)
	if err != nil {
		t.Fatal(err)
	}
	if finalizeJSON(out, has) {
		t.Fatalf("empty candidates must fail: %+v", out)
	}
	if out.ErrorCode != "empty" {
		t.Errorf("code=%q want empty", out.ErrorCode)
	}

	out = &Outcome{}
	body = `{"error":{"message":"no channel","code":"model_not_found"}}`
	has, err = parseJSONPayload(model.ProtocolGemini, []byte(body), out)
	if err != nil {
		t.Fatal(err)
	}
	if finalizeJSON(out, has) {
		t.Fatalf("error object must fail: %+v", out)
	}
}

func TestFetchModelsRetriesTransient(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) < 3 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"busy","code":"server_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-test","owned_by":"mock"}]}`))
	}))
	defer srv.Close()

	c := NewClientWithOptions(ClientOptions{
		DialTimeout:           time.Second,
		TLSHandshakeTimeout:   time.Second,
		ResponseHeaderTimeout: time.Second,
		DiscoverTimeout:       2 * time.Second,
		DiscoverRetries:       2,
	})
	models, err := c.fetchModelsWithRetry(context.Background(), discoverAttempt{
		protocol: model.ProtocolOpenAI,
		label:    "test",
		url:      srv.URL + "/v1/models",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "gpt-test" {
		t.Fatalf("unexpected models: %+v", models)
	}
	if got := atomic.LoadInt32(&hits); got != 3 {
		t.Fatalf("hits=%d want 3", got)
	}
}

func TestFetchModelsDoesNotRetryAuthFailure(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key","code":"invalid_api_key"}}`))
	}))
	defer srv.Close()

	c := NewClientWithOptions(ClientOptions{DiscoverTimeout: 2 * time.Second, DiscoverRetries: 3})
	_, err := c.fetchModelsWithRetry(context.Background(), discoverAttempt{
		protocol: model.ProtocolOpenAI,
		label:    "test",
		url:      srv.URL + "/v1/models",
	})
	if err == nil {
		t.Fatal("expected auth error")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("hits=%d want 1", got)
	}
	var se *httpStatusError
	if !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected error: %v", err)
	}
}

// 生图等非聊天模型也应出现在模型列表中，不能被静默过滤掉。
func TestFetchModelsKeepsImageModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"gpt-image-2","owned_by":"openai"},
			{"id":"gpt-4o","owned_by":"openai"},
			{"id":"text-embedding-3-small","owned_by":"openai"}
		]}`))
	}))
	defer srv.Close()

	models, err := NewClientWithOptions(ClientOptions{DiscoverTimeout: 2 * time.Second}).
		fetchModels(context.Background(), discoverAttempt{
			protocol: model.ProtocolOpenAI,
			label:    "test",
			url:      srv.URL + "/v1/models",
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("unexpected models: %+v", models)
	}
}

func TestDiscoverModelsCustomPath(t *testing.T) {
	var gotPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"custom-model"}]}`))
	}))
	defer srv.Close()

	res, err := NewClientWithOptions(ClientOptions{DiscoverTimeout: 2 * time.Second}).DiscoverModels(
		context.Background(), TargetInfo{
			BaseURL: srv.URL, APIKey: "sk-test",
			Protocol: model.ProtocolOpenAI, ModelsPath: "custom/models",
		})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath.Load() != "/custom/models" {
		t.Fatalf("path=%v want /custom/models", gotPath.Load())
	}
	if res.Endpoint != srv.URL+"/custom/models" || len(res.Models) != 1 || res.Models[0].ID != "custom-model" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestResolveModelsURL(t *testing.T) {
	cases := []struct{ root, raw, want string }{
		{"https://api.example.com", "", ""},
		{"https://api.example.com", "/v1/models", "https://api.example.com/v1/models"},
		{"https://api.example.com/prefix", "v1/models", "https://api.example.com/prefix/v1/models"},
		{"https://api.example.com", "https://other.example.com/models", "https://other.example.com/models"},
	}
	for _, c := range cases {
		if got := resolveModelsURL(c.root, c.raw); got != c.want {
			t.Fatalf("resolveModelsURL(%q,%q)=%q want %q", c.root, c.raw, got, c.want)
		}
	}
}

func TestDiscoveryNetworkHelpers(t *testing.T) {
	tlsErr := errors.New(`Get "https://example.com/v1/models": net/http: TLS handshake timeout`)
	if !isNetworkErr(tlsErr) {
		t.Fatal("TLS handshake timeout should be treated as a network error")
	}
	if !isTransientDiscoveryErr(tlsErr) {
		t.Fatal("TLS handshake timeout should be retryable")
	}
	authErr := &httpStatusError{Status: 401, Code: "invalid_api_key", Message: "bad key"}
	if isNetworkErr(authErr) || isTransientDiscoveryErr(authErr) {
		t.Fatal("auth errors must not be retried")
	}
	if networkHint([]string{"OpenAI /v1/models：" + tlsErr.Error()}) == "" {
		t.Fatal("expected a network hint")
	}
	if networkHint([]string{"OpenAI /v1/models：HTTP 401 invalid_api_key"}) != "" {
		t.Fatal("did not expect a network hint for auth errors")
	}
}

func TestParseOpenAIStreamMultiLine(t *testing.T) {
	stream := "data: {\"id\":\"x\",\"model\":\"m\",\"choices\":[{\"delta\":{\"content\":\"he\"}}]}\n\n" +
		"data: {\"id\":\"x\",\"choices\":[{\"delta\":{\"content\":\"llo\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n" +
		"data: [DONE]\n\n"
	out := &Outcome{}
	has, err := parseStream(model.ProtocolOpenAI, strings.NewReader(stream), out, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !has || out.Text != "hello" || out.Usage.Prompt != 3 || out.Usage.Completion != 2 {
		t.Errorf("unexpected outcome: %+v", out)
	}
	if out.TTFTMs < 0 || out.GenerationMs < 0 {
		t.Errorf("bad timings: %+v", out)
	}
}
