package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

func TestAggregateCalibrationSamples(t *testing.T) {
	cases := []struct {
		name        string
		samples     []int
		aggregation string
		want        int
	}{
		{"median odd", []int{30, 10, 20}, "median", 20},
		{"median even", []int{10, 20, 30, 40}, "median", 25},
		{"average", []int{10, 20, 31}, "average", 20},
		{"raw first", []int{30, 10, 20}, "raw", 30},
		{"empty", nil, "median", 0},
	}
	for _, tc := range cases {
		got, _ := aggregateCalibrationSamples(tc.samples, tc.aggregation)
		if got != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestPromptCalibrationFlow(t *testing.T) {
	var calls int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(body.Messages) == 0 || body.Messages[0].Content == "" {
			http.Error(w, "empty prompt", http.StatusBadRequest)
			return
		}
		n := atomic.AddInt64(&calls, 1)
		promptTokens := 10 * int(n) // 10 / 20 / 30，中位数 20
		if promptTokens > 30 {
			promptTokens = 30
		}
		content, finish := "OK", "stop"
		switch body.Model {
		case "gpt-reasoning":
			// 模拟推理模型耗尽输出预算：2xx 且带 usage，但没有可见内容。
			promptTokens = 42
			content, finish = "", "length"
		case "gemini-2.5-flash":
			promptTokens = 55
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-cal", "object": "chat.completion", "model": body.Model,
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": finish}},
			"usage": map[string]any{
				"prompt_tokens": promptTokens, "completion_tokens": 1, "total_tokens": promptTokens + 1,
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

	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 1, MaxBodyBytes: 8 << 20}
	client := protocol.NewClient()
	ts := httptest.NewServer(New(cfg, st, engine.NewManager(st, nil, nil, 1), tokens.New(dir, true), client, box).Router())
	defer ts.Close()

	var targetResp struct {
		Item model.Target `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "mock", "baseUrl": upstream.URL, "protocol": "openai",
		"apiKey": "sk-test", "tokenFamily": "gemini/vt",
	}, &targetResp); code != http.StatusCreated {
		t.Fatalf("create target HTTP %d", code)
	}
	var promptResp struct {
		Item model.Prompt `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts", map[string]any{
		"name": "校准提示词", "category": "custom", "content": "hello calibration",
	}, &promptResp); code != http.StatusCreated {
		t.Fatalf("create prompt HTTP %d", code)
	}
	promptID := promptResp.Item.ID

	// 校验必填项与未知模型家族。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations", map[string]any{
		"targetId": targetResp.Item.ID, "promptIds": []string{promptID},
		"model": "gemini-2.5-pro", "tokenFamily": "gemini/nope",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("未知模型家族应返回 400，得到 %d", code)
	}

	var started struct {
		ID  string             `json:"id"`
		Job calibrationJobView `json:"job"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations", map[string]any{
		"targetId": targetResp.Item.ID, "promptIds": []string{promptID},
		"requests": 3, "aggregation": "median",
		"tokenFamily": "gemini/vt", "model": "gemini-2.5-pro",
	}, &started); code != http.StatusCreated {
		t.Fatalf("start calibration HTTP %d", code)
	}
	if started.ID == "" {
		t.Fatal("start response missing id")
	}

	var view struct {
		Job calibrationJobView `json:"job"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if code := doJSON(t, http.MethodGet, ts.URL+"/api/prompts/calibrations/"+started.ID, nil, &view); code != http.StatusOK {
			t.Fatalf("get calibration HTTP %d", code)
		}
		if view.Job.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("校准任务未在预期时间内完成")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if view.Job.Status != "completed" {
		t.Fatalf("status = %s, error = %s", view.Job.Status, view.Job.Error)
	}
	if view.Job.Total != 3 || view.Job.Done != 3 || view.Job.Success != 3 {
		t.Fatalf("progress = %+v", view.Job)
	}
	if len(view.Job.Results) != 1 {
		t.Fatalf("results = %+v", view.Job.Results)
	}
	res := view.Job.Results[0]
	if res.Tokens != 20 || res.PromptID != promptID || res.TokenFamily != "gemini/vt" || res.Model != "gemini-2.5-pro" {
		t.Fatalf("result = %+v", res)
	}
	if res.Path != "gemini/vt/gemini-2.5-pro" {
		t.Fatalf("path = %q", res.Path)
	}

	// 人工审核后修改 Token 数并确认，结果应写入提示词基准与口径树。
	var confirmed struct {
		Items []model.Prompt `json:"items"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations/"+started.ID+"/confirm", map[string]any{
		"items": []map[string]any{{
			"promptId": promptID, "family": "gemini/vt", "model": "gemini-2.5-pro", "tokens": 25,
		}},
	}, &confirmed); code != http.StatusOK {
		t.Fatalf("confirm HTTP %d", code)
	}
	if len(confirmed.Items) != 1 || confirmed.Items[0].TokenOverrides["gemini/vt/gemini-2.5-pro"] != 25 {
		t.Fatalf("confirmed = %+v", confirmed.Items)
	}
	if confirmed.Items[0].TokenOverridesStale {
		t.Fatal("确认后的基准不应失效")
	}
	// 写入的模型级路径应自动登记到口径树。
	raw, _ := json.Marshal(tokenFamiliesOf(t, ts.URL))
	if !containsString(string(raw), "gemini-2.5-pro") {
		t.Fatalf("模型路径未登记到口径树: %s", raw)
	}

	// 非法 Token 数应被拒绝。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations/"+started.ID+"/confirm", map[string]any{
		"items": []map[string]any{{
			"promptId": promptID, "family": "gemini/vt", "model": "gemini-2.5-pro", "tokens": 0,
		}},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("Token 数为 0 应返回 400，得到 %d", code)
	}
	// 规范化后为空的模型 ID 不能写入，避免退化成平台级基准。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations/"+started.ID+"/confirm", map[string]any{
		"items": []map[string]any{{
			"promptId": promptID, "family": "gemini/vt", "model": "!!!", "tokens": 30,
		}},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("无效模型 ID 应返回 400，得到 %d", code)
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations", map[string]any{
		"targetId": targetResp.Item.ID, "promptIds": []string{promptID},
		"requests": 1, "tokenFamily": "gemini/vt", "models": []string{"!!!"},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("启动时无效模型 ID 应返回 400，得到 %d", code)
	}
	// 模型家族必须是已手动创建的平台级口径，不能只选家族根节点。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations", map[string]any{
		"targetId": targetResp.Item.ID, "promptIds": []string{promptID},
		"requests": 1, "tokenFamily": "gemini", "models": []string{"gemini-2.5-pro"},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("模型家族仅选根节点应返回 400，得到 %d", code)
	}

	// 推理模型只返回 usage、没有可见文本时也应采用其输入 Token。
	var reasoning struct {
		ID  string             `json:"id"`
		Job calibrationJobView `json:"job"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations", map[string]any{
		"targetId": targetResp.Item.ID, "promptIds": []string{promptID},
		"requests": 1, "aggregation": "raw",
		"tokenFamily": "gpt/openai", "model": "gpt-reasoning",
	}, &reasoning); code != http.StatusCreated {
		t.Fatalf("start reasoning calibration HTTP %d", code)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if code := doJSON(t, http.MethodGet, ts.URL+"/api/prompts/calibrations/"+reasoning.ID, nil, &view); code != http.StatusOK {
			t.Fatalf("get reasoning calibration HTTP %d", code)
		}
		if view.Job.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("推理模型校准未在预期时间内完成")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if view.Job.Status != "completed" || view.Job.Success != 1 || len(view.Job.Results) != 1 || view.Job.Results[0].Tokens != 42 {
		t.Fatalf("reasoning result = %+v", view.Job)
	}

	// 校准完成后提示词内容被改动，确认时必须拒绝旧内容的结果。
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/prompts/"+promptID, map[string]any{
		"name": "校准提示词", "category": "custom", "content": "hello calibration v2",
	}, &promptResp); code != http.StatusOK {
		t.Fatalf("update prompt HTTP %d", code)
	}
	var staleErr struct {
		Error string `json:"error"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations/"+started.ID+"/confirm", map[string]any{
		"items": []map[string]any{{
			"promptId": promptID, "family": "gemini/vt", "model": "gemini-2.5-pro", "tokens": 30,
		}},
	}, &staleErr); code != http.StatusBadRequest || !strings.Contains(staleErr.Error, "内容") {
		t.Fatalf("内容变更后确认应返回 400 并说明内容已变更，得到 %d %q", code, staleErr.Error)
	}

	// 多模型一次性校准：已有基准覆盖、新模型路径新增，并自动登记到口径树。
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/prompts/"+promptID, map[string]any{
		"name": "校准提示词", "category": "custom", "content": "hello calibration v2",
		"tokenOverrides": map[string]int{"gemini/vt/gemini-2.5-pro": 99},
	}, &promptResp); code != http.StatusOK {
		t.Fatalf("reset prompt overrides HTTP %d", code)
	}
	var multi struct {
		ID  string             `json:"id"`
		Job calibrationJobView `json:"job"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations", map[string]any{
		"targetId": targetResp.Item.ID, "promptIds": []string{promptID},
		"requests": 1, "aggregation": "raw",
		"tokenFamily": "gemini/vt", "models": []string{"gemini-2.5-pro", "gemini-2.5-flash"},
	}, &multi); code != http.StatusCreated {
		t.Fatalf("start multi-model calibration HTTP %d", code)
	}
	if multi.Job.Total != 2 {
		t.Fatalf("multi total = %d, want 2", multi.Job.Total)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if code := doJSON(t, http.MethodGet, ts.URL+"/api/prompts/calibrations/"+multi.ID, nil, &view); code != http.StatusOK {
			t.Fatalf("get multi calibration HTTP %d", code)
		}
		if view.Job.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("多模型校准未在预期时间内完成")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if view.Job.Status != "completed" || len(view.Job.Results) != 2 || len(view.Job.Models) != 2 {
		t.Fatalf("multi job = %+v", view.Job)
	}
	byModel := map[string]int{}
	for _, res := range view.Job.Results {
		byModel[res.Model] = res.Tokens
	}
	if byModel["gemini-2.5-flash"] != 55 || byModel["gemini-2.5-pro"] == 0 {
		t.Fatalf("multi results = %+v", view.Job.Results)
	}
	proTokens := byModel["gemini-2.5-pro"]
	var multiConfirm struct {
		Items []model.Prompt `json:"items"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/calibrations/"+multi.ID+"/confirm", map[string]any{
		"items": []map[string]any{
			{"promptId": promptID, "family": "gemini/vt", "model": "gemini-2.5-pro", "tokens": 33},
			{"promptId": promptID, "family": "gemini/vt", "model": "gemini-2.5-flash", "tokens": 44},
		},
	}, &multiConfirm); code != http.StatusOK {
		t.Fatalf("multi confirm HTTP %d", code)
	}
	if len(multiConfirm.Items) != 1 {
		t.Fatalf("multi confirm items = %+v", multiConfirm.Items)
	}
	overrides := multiConfirm.Items[0].TokenOverrides
	if overrides["gemini/vt/gemini-2.5-pro"] != 33 || overrides["gemini/vt/gemini-2.5-flash"] != 44 {
		t.Fatalf("multi overrides = %+v (pro measured %d)", overrides, proTokens)
	}
	if multiConfirm.Items[0].TokenOverridesStale {
		t.Fatal("多模型确认后的基准不应失效")
	}
	rawMulti, _ := json.Marshal(tokenFamiliesOf(t, ts.URL))
	if !strings.Contains(string(rawMulti), "gemini-2.5-flash") {
		t.Fatalf("新模型路径未登记到口径树: %s", rawMulti)
	}
}

func tokenFamiliesOf(t *testing.T, base string) []map[string]any {
	t.Helper()
	var resp struct {
		Items []map[string]any `json:"items"`
	}
	if code := doJSON(t, http.MethodGet, base+"/api/token-families", nil, &resp); code != http.StatusOK {
		t.Fatalf("families HTTP %d", code)
	}
	return resp.Items
}

func containsString(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
