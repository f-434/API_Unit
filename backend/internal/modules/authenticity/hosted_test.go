package authenticity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProofDomainFallsBackToBaseURL(t *testing.T) {
	r := &modelRun{hosted: HostedSettings{
		Proof: ProofConfig{BaseURL: "https://proof.example.com/base"},
	}}
	if got := r.proofDomain(false); got != "proof.example.com" {
		t.Fatalf("proofDomain=%q", got)
	}
	// 显式配置 domain 时优先使用显式值。
	r.hosted.Proof.Domain = "explicit.example.com"
	if got := r.proofDomain(false); got != "explicit.example.com" {
		t.Fatalf("proofDomain=%q", got)
	}
	// 旧契约可从 Legacy.Domain 回落。
	legacy := &modelRun{hosted: HostedSettings{
		Proof:  ProofConfig{BaseURL: "https://proof.example.com"},
		Legacy: LegacyConfig{Domain: "legacy.example.com"},
	}}
	if got := legacy.proofDomain(true); got != "legacy.example.com" {
		t.Fatalf("legacy proofDomain=%q", got)
	}
}

func TestGeminiHostedGenerationConfig(t *testing.T) {
	gen := geminiHostedGenerationConfig("gemini-3.1-pro-preview")
	if gen["maxOutputTokens"] != 4096 {
		t.Fatalf("maxOutputTokens=%v", gen["maxOutputTokens"])
	}
	if _, ok := gen["temperature"]; ok {
		t.Fatalf("Gemini 3.x 不应发送 temperature: %v", gen)
	}
	if _, ok := gen["thinkingConfig"]; ok {
		t.Fatalf("Gemini 3.x 不应设置 thinkingBudget: %v", gen)
	}
	flash := geminiHostedGenerationConfig("gemini-2.5-flash")
	if flash["temperature"] != 0 {
		t.Fatalf("2.5 flash temperature=%v", flash["temperature"])
	}
	cfg, ok := flash["thinkingConfig"].(map[string]any)
	if !ok || cfg["thinkingBudget"] != 0 {
		t.Fatalf("2.5 flash 应关闭思考: %v", flash)
	}
}

func TestHostedUpstreamUnavailable(t *testing.T) {
	if skip, _ := hostedUpstreamUnavailable(httpResult{Status: 200}); skip {
		t.Fatal("HTTP 200 不应跳过")
	}
	for _, status := range []int{401, 403, 404, 429, 500, 503} {
		skip, evidence := hostedUpstreamUnavailable(httpResult{Status: status})
		if !skip || evidence == "" {
			t.Fatalf("HTTP %d 应跳过工具调用判定", status)
		}
	}
	// Gemini 无效 API Key 返回 400，应识别为鉴权失败。
	authBody := []byte(`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}`)
	if skip, _ := hostedUpstreamUnavailable(httpResult{Status: 400, Body: authBody}); !skip {
		t.Fatal("HTTP 400 鉴权失败应跳过工具调用判定")
	}
	if skip, _ := hostedUpstreamUnavailable(httpResult{Status: 400, Body: []byte(`{"error":{"message":"bad tools"}}`)}); skip {
		t.Fatal("普通 HTTP 400 不应跳过")
	}
}

func TestCaptureGeminiClearsStaleOutput(t *testing.T) {
	r := &modelRun{lastText: "航班 AA100 当前的状态为延误", lastFinish: "STOP"}
	parsed := parseGemini([]byte(`{"candidates":[{"content":{"parts":[{"text":""}]},"finishReason":"MAX_TOKENS"}]}`))
	r.captureGemini(parsed)
	if r.lastText != "" {
		t.Fatalf("空正文应覆盖旧文本，got %q", r.lastText)
	}
	if r.lastFinish != "MAX_TOKENS" {
		t.Fatalf("finish=%q", r.lastFinish)
	}
}

func TestLegacyKeywordResultRejectsEmptyKeyword(t *testing.T) {
	if ok, _ := legacyKeywordResult("anything", "  "); ok {
		t.Fatal("空关键字不应判通过")
	}
	if ok, _ := legacyKeywordResult("包含 t1yOS", "t1yos"); !ok {
		t.Fatal("关键字匹配应忽略大小写")
	}
}

func TestGeminiHostedRetriesWithoutGrounding(t *testing.T) {
	calls := 0
	var secondPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		raw, _ := io.ReadAll(req.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		if calls == 2 {
			if contents, ok := body["contents"].([]any); ok && len(contents) > 0 {
				if parts, ok := contents[0].(map[string]any)["parts"].([]any); ok && len(parts) > 0 {
					secondPrompt, _ = parts[0].(map[string]any)["text"].(string)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"凭记忆回答"}]},"finishReason":"STOP"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"搜索完成"}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["example.com"]}}]}`))
	}))
	defer srv.Close()

	r := &modelRun{
		ctx:      context.Background(),
		cfg:      &Config{},
		job:      job{model: "gemini-3.1-pro-preview"},
		endpoint: srv.URL,
		headers:  map[string]string{"Content-Type": "application/json"},
	}
	body := r.geminiHostedBody("请搜索 example.com")
	res, parsed, retried := r.geminiHostedRequest(body)
	if calls != 2 || !retried {
		t.Fatalf("calls=%d retried=%v", calls, retried)
	}
	if res.Status != 200 || len(parsed.WebQueries) == 0 {
		t.Fatalf("status=%d queries=%v", res.Status, parsed.WebQueries)
	}
	if !strings.Contains(secondPrompt, "必须实际发起 google_search") {
		t.Fatalf("重试提示未强化: %q", secondPrompt)
	}
}
