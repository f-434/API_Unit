package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/modules/cachehit"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

// TestCacheHitEndToEnd 走真实 HTTP API：启动缓存命中测试 → 等待完成 →
// 校验命中率、Token 汇总、Region 与 prompt_cache_key。
func TestCacheHitEndToEnd(t *testing.T) {
	var calls int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		var body struct {
			Model          string `json:"model"`
			PromptCacheKey string `json:"prompt_cache_key"`
			Messages       []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.PromptCacheKey != "test-key" {
			http.Error(w, "missing prompt_cache_key", http.StatusBadRequest)
			return
		}
		if len(body.Messages) < 2 || body.Messages[0].Role != "system" || len(body.Messages[0].Content) < 1000 {
			http.Error(w, "missing long system prefix", http.StatusBadRequest)
			return
		}
		n := atomic.AddInt64(&calls, 1)
		cached := 0
		if n > 1 {
			cached = 1800
		}
		w.Header().Set("X-Region", "us-east-1")
		w.Header().Set("X-Upstream-Node", "azure-east")
		w.Header().Add("X-Multi", "first")
		w.Header().Add("X-Multi", "second")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"model":   "gpt-4o-mini",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "OK"}, "finish_reason": "stop"}},
			"usage": map[string]any{
				"prompt_tokens":         2000,
				"completion_tokens":     1,
				"total_tokens":          2001,
				"prompt_tokens_details": map[string]any{"cached_tokens": cached},
			},
		})
	}))
	defer upstream.Close()

	dir := t.TempDir()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("secret: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "apiunit.db"), box)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer st.Close()

	target := &model.Target{Name: "mock-openai", BaseURL: upstream.URL, Protocol: model.ProtocolOpenAI}
	if err := st.SaveTarget(target, "sk-test"); err != nil {
		t.Fatalf("save target: %v", err)
	}

	counter := tokens.New(filepath.Join(dir, "tokenizers"), true)
	client := protocol.NewClient()
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 2, MaxBodyBytes: 32 << 20}
	manager := engine.NewManager(st, client, counter, 2)
	manager.Register(cachehit.New(st))
	ts := httptest.NewServer(New(cfg, st, manager, counter, client, box).Router())
	defer ts.Close()

	runBody := map[string]any{
		"kind": "cache_hit",
		"config": map[string]any{
			"targets":         []map[string]any{{"targetId": target.ID, "model": "gpt-4o-mini"}},
			"count":           3,
			"concurrency":     2,
			"warmup":          true,
			"warmupWaitMs":    10,
			"cacheKey":        "test-key",
			"maxOutputTokens": 16,
			"timeoutMs":       5000,
		},
	}
	raw, _ := json.Marshal(runBody)
	resp, err := http.Post(ts.URL+"/api/runs", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("create run HTTP %d: %s", resp.StatusCode, data)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.ID == "" {
		t.Fatalf("decode run id: %v", err)
	}

	var view struct {
		Run     model.Run        `json:"run"`
		Summary model.RunSummary `json:"summary"`
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := http.Get(ts.URL + "/api/runs/" + created.ID)
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		_ = json.NewDecoder(res.Body).Decode(&view)
		res.Body.Close()
		if view.Run.Status == model.StatusCompleted {
			break
		}
		if view.Run.Status == model.StatusFailed || view.Run.Status == model.StatusStopped {
			t.Fatalf("run status = %s error = %s", view.Run.Status, view.Run.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish, status = %s", view.Run.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}

	reportRaw, err := json.Marshal(view.Summary.Data)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var report cachehit.Report
	if err := json.Unmarshal(reportRaw, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	s := report.Summary
	if s.Requests != 3 || s.Planned != 3 || s.Warmups != 1 || s.Succeeded != 3 || s.Failed != 0 {
		t.Fatalf("summary counts = %+v", s)
	}
	if s.Hits != 3 || s.HitRate != 100 || s.CacheRate != 90 {
		t.Fatalf("summary rates = %+v", s)
	}
	if s.InputTokens != 6000 || s.CachedTokens != 5400 {
		t.Fatalf("summary tokens = %+v", s)
	}
	if s.Regions["us-east-1"] != 3 {
		t.Fatalf("regions = %+v", s.Regions)
	}
	if len(report.Requests) != 4 {
		t.Fatalf("requests = %d", len(report.Requests))
	}
	var warmups, hits int
	for _, r := range report.Requests {
		if r.Region != "us-east-1" || r.RegionHeader != "X-Region" {
			t.Fatalf("request region = %+v", r)
		}
		if r.Warmup {
			warmups++
			if r.Status != "miss" {
				t.Fatalf("warmup status = %s", r.Status)
			}
			continue
		}
		if r.Status == "hit" {
			hits++
		}
	}
	if warmups != 1 || hits != 3 {
		t.Fatalf("warmups=%d hits=%d", warmups, hits)
	}

	detail := firstCacheHitItem(t, ts.URL, created.ID)
	for _, want := range []string{
		"X-Region: us-east-1\r\n",
		"X-Upstream-Node: azure-east\r\n",
		"X-Multi: first\r\nX-Multi: second\r\n",
	} {
		if !strings.Contains(detail.ResponseHeaders, want) {
			t.Fatalf("responseHeaders = %q, missing %q", detail.ResponseHeaders, want)
		}
	}
}

// firstCacheHitItem 通过单条明细接口读取首条请求结果。
func firstCacheHitItem(t *testing.T, base, runID string) model.ItemDetail {
	t.Helper()
	res, err := http.Get(base + "/api/runs/" + runID + "/items?limit=10")
	if err != nil {
		t.Fatalf("list items: %v", err)
	}
	defer res.Body.Close()
	var list struct {
		Items []model.Item `json:"items"`
	}
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil || len(list.Items) == 0 {
		t.Fatalf("decode items: %v (len=%d)", err, len(list.Items))
	}
	res2, err := http.Get(base + "/api/runs/" + runID + "/items/" + strconv.FormatInt(list.Items[0].ID, 10))
	if err != nil {
		t.Fatalf("get item: %v", err)
	}
	defer res2.Body.Close()
	var detail struct {
		Item model.ItemDetail `json:"item"`
	}
	if err := json.NewDecoder(res2.Body).Decode(&detail); err != nil {
		t.Fatalf("decode item: %v", err)
	}
	return detail.Item
}

func newCacheHitAPI(t *testing.T, upstreamURL string, targetProtocol model.Protocol) (string, *model.Target, func()) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("secret: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "apiunit.db"), box)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	target := &model.Target{Name: "mock", BaseURL: upstreamURL, Protocol: targetProtocol}
	if err := st.SaveTarget(target, "sk-test"); err != nil {
		_ = st.Close()
		t.Fatalf("save target: %v", err)
	}
	counter := tokens.New(filepath.Join(dir, "tokenizers"), true)
	client := protocol.NewClient()
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 2, MaxBodyBytes: 32 << 20}
	manager := engine.NewManager(st, client, counter, 2)
	manager.Register(cachehit.New(st))
	ts := httptest.NewServer(New(cfg, st, manager, counter, client, box).Router())
	return ts.URL, target, func() {
		ts.Close()
		_ = st.Close()
	}
}

func waitCacheHitRun(t *testing.T, base, id string) model.RunSummary {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := http.Get(base + "/api/runs/" + id)
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		var view struct {
			Run     model.Run        `json:"run"`
			Summary model.RunSummary `json:"summary"`
		}
		_ = json.NewDecoder(res.Body).Decode(&view)
		res.Body.Close()
		switch view.Run.Status {
		case model.StatusCompleted:
			return view.Summary
		case model.StatusFailed, model.StatusStopped:
			t.Fatalf("run status = %s error = %s", view.Run.Status, view.Run.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not finish, status = %s", view.Run.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestCacheHitProtocolOverride 验证显式 protocol=openai 能覆盖渠道存储的
// claude 协议，避免把 OpenAI 请求发到 /v1/messages。
func TestCacheHitProtocolOverride(t *testing.T) {
	var calls int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages" {
			http.Error(w, "wrong endpoint", http.StatusNotFound)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt64(&calls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-override",
			"model":   "gpt-4o-mini",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "OK"}, "finish_reason": "stop"}},
			"usage": map[string]any{
				"prompt_tokens": 1000, "completion_tokens": 1, "total_tokens": 1001,
				"prompt_tokens_details": map[string]any{"cached_tokens": 0},
			},
		})
	}))
	defer upstream.Close()

	base, target, cleanup := newCacheHitAPI(t, upstream.URL, model.ProtocolClaude)
	defer cleanup()

	raw, _ := json.Marshal(map[string]any{
		"kind": "cache_hit",
		"config": map[string]any{
			"targets":     []map[string]any{{"targetId": target.ID, "model": "gpt-4o-mini", "protocol": "openai"}},
			"count":       1,
			"concurrency": 1,
			"warmup":      false,
			"timeoutMs":   5000,
		},
	})
	resp, err := http.Post(base+"/api/runs", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("create run HTTP %d: %s", resp.StatusCode, data)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.ID == "" {
		t.Fatalf("decode run id: %v", err)
	}

	summary := waitCacheHitRun(t, base, created.ID)
	rawReport, err := json.Marshal(summary.Data)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var report cachehit.Report
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.Summary.Succeeded != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if len(report.Models) != 1 || report.Models[0].Protocol != "openai" {
		t.Fatalf("models = %+v", report.Models)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

// TestCacheHitGeminiEndToEnd 验证 Gemini generateContent 的请求构造、
// usageMetadata.cachedContentTokenCount 解析与命中率汇总。
func TestCacheHitGeminiEndToEnd(t *testing.T) {
	var calls int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-2.5-flash:generateContent" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("x-goog-api-key"); got != "sk-test" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		var body struct {
			SystemInstruction struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"systemInstruction"`
			Contents []struct {
				Role  string `json:"role"`
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
			PromptCacheKey string `json:"prompt_cache_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.PromptCacheKey != "" {
			http.Error(w, "gemini must not receive prompt_cache_key", http.StatusBadRequest)
			return
		}
		if len(body.SystemInstruction.Parts) == 0 || len(body.SystemInstruction.Parts[0].Text) < 1000 {
			http.Error(w, "missing long system prefix", http.StatusBadRequest)
			return
		}
		if len(body.Contents) == 0 || body.Contents[0].Role != "user" {
			http.Error(w, "missing user content", http.StatusBadRequest)
			return
		}
		n := atomic.AddInt64(&calls, 1)
		cached := 0
		if n > 1 {
			cached = 1800
		}
		w.Header().Set("X-Region", "asia-northeast1")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"responseId":   "gemini-resp-test",
			"modelVersion": "gemini-2.5-flash",
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]any{{"text": "OK"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount":        2000,
				"candidatesTokenCount":    1,
				"totalTokenCount":         2001,
				"cachedContentTokenCount": cached,
			},
		})
	}))
	defer upstream.Close()

	base, target, cleanup := newCacheHitAPI(t, upstream.URL, model.ProtocolGemini)
	defer cleanup()

	raw, _ := json.Marshal(map[string]any{
		"kind": "cache_hit",
		"config": map[string]any{
			"targets":         []map[string]any{{"targetId": target.ID, "model": "gemini-2.5-flash"}},
			"count":           3,
			"concurrency":     2,
			"warmup":          true,
			"warmupWaitMs":    10,
			"cacheKey":        "ignored-for-gemini",
			"maxOutputTokens": 16,
			"timeoutMs":       5000,
		},
	})
	resp, err := http.Post(base+"/api/runs", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("create run HTTP %d: %s", resp.StatusCode, data)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.ID == "" {
		t.Fatalf("decode run id: %v", err)
	}

	summary := waitCacheHitRun(t, base, created.ID)
	rawReport, err := json.Marshal(summary.Data)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var report cachehit.Report
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	s := report.Summary
	if s.Requests != 3 || s.Planned != 3 || s.Warmups != 1 || s.Succeeded != 3 || s.Failed != 0 {
		t.Fatalf("summary counts = %+v", s)
	}
	if s.Hits != 3 || s.HitRate != 100 || s.CacheRate != 90 {
		t.Fatalf("summary rates = %+v", s)
	}
	if s.InputTokens != 6000 || s.CachedTokens != 5400 {
		t.Fatalf("summary tokens = %+v", s)
	}
	if s.Regions["asia-northeast1"] != 3 {
		t.Fatalf("regions = %+v", s.Regions)
	}
	if len(report.Models) != 1 || report.Models[0].Protocol != "gemini" ||
		!strings.HasSuffix(report.Models[0].Endpoint, "/v1beta/models/gemini-2.5-flash:generateContent") {
		t.Fatalf("models = %+v", report.Models)
	}
	if len(report.Requests) != 4 {
		t.Fatalf("requests = %d", len(report.Requests))
	}
	for _, r := range report.Requests {
		if r.Protocol != "gemini" {
			t.Fatalf("request protocol = %+v", r)
		}
	}
	detail := firstCacheHitItem(t, base, created.ID)
	if !strings.Contains(detail.ResponseHeaders, "X-Region: asia-northeast1\r\n") {
		t.Fatalf("responseHeaders = %q", detail.ResponseHeaders)
	}
}

// TestCacheHitResponsesEndToEnd 验证 Responses 接口的请求构造、usage 解析、
// Session.Record 落库与命中率汇总。
func TestCacheHitResponsesEndToEnd(t *testing.T) {
	var calls int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		var body struct {
			Model          string `json:"model"`
			PromptCacheKey string `json:"prompt_cache_key"`
			Input          []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.PromptCacheKey != "test-key" {
			http.Error(w, "missing prompt_cache_key", http.StatusBadRequest)
			return
		}
		if len(body.Input) < 2 || body.Input[0].Role != "developer" || len(body.Input[0].Content) < 1000 {
			http.Error(w, "missing long developer prefix", http.StatusBadRequest)
			return
		}
		n := atomic.AddInt64(&calls, 1)
		cached := 0
		if n > 1 {
			cached = 1800
		}
		w.Header().Set("X-Region", "us-east-1")
		w.Header().Set("X-Upstream-Node", "azure-west")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "resp-test",
			"object": "response",
			"model":  "gpt-4o-mini",
			"output": []map[string]any{{
				"type":    "message",
				"content": []map[string]any{{"type": "output_text", "text": "OK"}},
			}},
			"usage": map[string]any{
				"input_tokens": 2000, "output_tokens": 1, "total_tokens": 2001,
				"input_tokens_details":  map[string]any{"cached_tokens": cached},
				"output_tokens_details": map[string]any{"reasoning_tokens": 123},
			},
		})
	}))
	defer upstream.Close()

	base, target, cleanup := newCacheHitAPI(t, upstream.URL, model.ProtocolOpenAI)
	defer cleanup()

	raw, _ := json.Marshal(map[string]any{
		"kind": "cache_hit",
		"config": map[string]any{
			"targets":         []map[string]any{{"targetId": target.ID, "model": "gpt-4o-mini"}},
			"apiStyle":        "responses",
			"count":           3,
			"concurrency":     2,
			"warmup":          true,
			"warmupWaitMs":    10,
			"cacheKey":        "test-key",
			"maxOutputTokens": 16,
			"timeoutMs":       5000,
		},
	})
	resp, err := http.Post(base+"/api/runs", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("create run HTTP %d: %s", resp.StatusCode, data)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.ID == "" {
		t.Fatalf("decode run id: %v", err)
	}

	summary := waitCacheHitRun(t, base, created.ID)
	rawReport, err := json.Marshal(summary.Data)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var report cachehit.Report
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	s := report.Summary
	if s.Requests != 3 || s.Planned != 3 || s.Warmups != 1 || s.Succeeded != 3 || s.Failed != 0 {
		t.Fatalf("summary counts = %+v", s)
	}
	if s.Hits != 3 || s.HitRate != 100 || s.CacheRate != 90 {
		t.Fatalf("summary rates = %+v", s)
	}
	if s.InputTokens != 6000 || s.CachedTokens != 5400 {
		t.Fatalf("summary tokens = %+v", s)
	}
	if s.Regions["us-east-1"] != 3 {
		t.Fatalf("regions = %+v", s.Regions)
	}
	if len(report.Models) != 1 || !strings.HasSuffix(report.Models[0].Endpoint, "/v1/responses") {
		t.Fatalf("models = %+v", report.Models)
	}
	detail := firstCacheHitItem(t, base, created.ID)
	if !strings.Contains(detail.ResponseHeaders, "X-Upstream-Node: azure-west\r\n") {
		t.Fatalf("responseHeaders = %q", detail.ResponseHeaders)
	}
	if len(report.Requests) != 4 {
		t.Fatalf("requests = %d", len(report.Requests))
	}
	for _, r := range report.Requests {
		if r.ReasoningTokens != 123 {
			t.Fatalf("responses reasoning tokens = %d, want 123", r.ReasoningTokens)
		}
	}
}

// TestCacheHitGeminiFixedRatioAnomaly 验证通用固定比例检测能通过真实 API
// 流程识别“不同输入长度下缓存占比恒定”的行为，而不依赖写死的比例值。
func TestCacheHitGeminiFixedRatioAnomaly(t *testing.T) {
	var calls int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-4-neon:generateContent" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		textLen := 0
		if len(body.Contents) > 0 && len(body.Contents[0].Parts) > 0 {
			textLen = len(body.Contents[0].Parts[0].Text)
		}
		prompt := 4 * (3000 + textLen/10)
		cached := prompt / 4
		n := atomic.AddInt64(&calls, 1)
		if n == 1 {
			cached = 0
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"responseId":   "gemini-fixed-ratio",
			"modelVersion": "gemini-4-neon",
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]any{{"text": "OK"}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount":        prompt,
				"candidatesTokenCount":    1,
				"totalTokenCount":         prompt + 1,
				"cachedContentTokenCount": cached,
			},
		})
	}))
	defer upstream.Close()

	base, target, cleanup := newCacheHitAPI(t, upstream.URL, model.ProtocolGemini)
	defer cleanup()

	raw, _ := json.Marshal(map[string]any{
		"kind": "cache_hit",
		"config": map[string]any{
			"targets":         []map[string]any{{"targetId": target.ID, "model": "gemini-4-neon"}},
			"count":           12,
			"concurrency":     2,
			"warmup":          true,
			"warmupWaitMs":    0,
			"maxOutputTokens": 16,
			"timeoutMs":       5000,
			"anomaly": map[string]any{
				"minSamples":                  10,
				"ratioPrecision":              3,
				"concentrationThresholdPct":   50,
				"minDistinctInputs":           2,
				"maxSimpleDenominator":        20,
				"zeroThinkingMinPromptTokens": 30000,
			},
		},
	})
	resp, err := http.Post(base+"/api/runs", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("create run HTTP %d: %s", resp.StatusCode, data)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.ID == "" {
		t.Fatalf("decode run id: %v", err)
	}
	summary := waitCacheHitRun(t, base, created.ID)
	rawReport, err := json.Marshal(summary.Data)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var report cachehit.Report
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(report.Models) != 1 {
		t.Fatalf("models = %+v", report.Models)
	}
	m := report.Models[0]
	if !m.SuspiciousFixedRatio || m.FixedRatioCount != 12 {
		t.Fatalf("fixed ratio not detected: %+v", m)
	}
	if m.DominantCacheRatioPct < 24.99 || m.DominantCacheRatioPct > 25.01 {
		t.Fatalf("dominant ratio = %v", m.DominantCacheRatioPct)
	}
	if len(m.Groups) == 0 || m.Groups[0].Key != "fixed_ratio" {
		t.Fatalf("groups = %+v", m.Groups)
	}
	for _, r := range report.Requests {
		if r.Warmup {
			continue
		}
		if len(r.Flags) == 0 || r.Flags[0] != "fixed_cache_ratio" {
			t.Fatalf("request missing flag: %+v", r)
		}
	}
}
