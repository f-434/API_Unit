package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

// doJSON 发送 JSON 请求并返回状态码，out 非空时解码响应。
func doJSON(t *testing.T, method, url string, body any, out any) int {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode %s %s: %v (%s)", method, url, err, raw)
		}
	}
	return resp.StatusCode
}

// TestPromptTokenReferenceFlow 覆盖“渠道口径 → 提示词手工基准 → 审计计数”
// 的完整链路，包括内容变更后的自动失效与一键回填。
func TestPromptTokenReferenceFlow(t *testing.T) {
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
	manager := engine.NewManager(st, nil, nil, 1)
	ts := httptest.NewServer(New(cfg, st, manager, tokens.New(dir, true), nil, box).Router())
	defer ts.Close()

	var targetResp struct {
		Item model.Target `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "gemini-vt", "baseUrl": "https://example.com", "protocol": "openai",
		"apiKey": "sk-test", "tokenFamily": "gemini/vt", "modelsPath": "/custom/models",
	}, &targetResp); code != http.StatusCreated {
		t.Fatalf("create target HTTP %d", code)
	}
	if targetResp.Item.TokenFamily != "gemini/vt" || targetResp.Item.ModelsPath != "/custom/models" {
		t.Fatalf("target = %+v", targetResp.Item)
	}
	targetID := targetResp.Item.ID

	var promptResp struct {
		Item model.Prompt `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts", map[string]any{
		"name": "审计提示词", "category": "custom", "content": "审计提示词",
		"tokenOverrides": map[string]int{
			"gemini": 20, "gemini/vt": 30, "gemini/vt/gemini-2.5-pro": 40,
		},
	}, &promptResp); code != http.StatusCreated {
		t.Fatalf("create prompt HTTP %d", code)
	}
	promptID := promptResp.Item.ID
	if promptResp.Item.TokenOverridesStale {
		t.Fatal("新建提示词的基准不应失效")
	}

	// 提示词库内新增的模型级基准应自动登记到口径树，设置页无需再手动添加模型。
	var famAfterCreate struct {
		Items []map[string]any `json:"items"`
	}
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/token-families", nil, &famAfterCreate); code != http.StatusOK {
		t.Fatalf("families HTTP %d", code)
	}
	rawCreate, _ := json.Marshal(famAfterCreate.Items)
	if !strings.Contains(string(rawCreate), `"gemini-2.5-pro"`) {
		t.Fatalf("提示词新增的模型应登记到口径树: %s", rawCreate)
	}

	count := func(content, modelName string) tokens.Result {
		var res tokens.Result
		if code := doJSON(t, http.MethodPost, ts.URL+"/api/tokenizers/count", map[string]any{
			"model": modelName, "strategy": "auto", "targetId": targetID,
			"promptId": promptID, "messages": []map[string]string{{"role": "user", "content": content}},
		}, &res); code != http.StatusOK {
			t.Fatalf("count HTTP %d", code)
		}
		return res
	}

	// 模型级基准优先。
	if res := count("审计提示词", "gemini-2.5-pro"); res.Source != "manual" || res.Tokens != 40 {
		t.Fatalf("应命中模型级基准 40，实际 %+v", res)
	}
	// 模型级未维护时回退平台级。
	if res := count("审计提示词", "gemini-2.5-flash"); res.Source != "manual" || res.Tokens != 30 {
		t.Fatalf("应回退平台级基准 30，实际 %+v", res)
	}

	// 渠道未标注口径时仍按模型名匹配模型级基准，再回退家族级。
	var unlabeled struct {
		Item model.Target `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "unlabeled", "baseUrl": "https://example.com", "protocol": "openai", "apiKey": "sk-test",
	}, &unlabeled); code != http.StatusCreated {
		t.Fatalf("create unlabeled target HTTP %d", code)
	}
	countUnlabeled := func(modelName string) tokens.Result {
		var res tokens.Result
		if code := doJSON(t, http.MethodPost, ts.URL+"/api/tokenizers/count", map[string]any{
			"model": modelName, "strategy": "auto", "targetId": unlabeled.Item.ID,
			"promptId": promptID, "messages": []map[string]string{{"role": "user", "content": "审计提示词"}},
		}, &res); code != http.StatusOK {
			t.Fatalf("count unlabeled HTTP %d", code)
		}
		return res
	}
	if res := countUnlabeled("gemini-2.5-pro"); res.Source != "manual" || res.Tokens != 40 {
		t.Fatalf("未标注口径应命中模型级基准 40，实际 %+v", res)
	}
	if res := countUnlabeled("gemini-2.5-flash"); res.Source != "manual" || res.Tokens != 20 {
		t.Fatalf("未标注口径应回退家族级基准 20，实际 %+v", res)
	}

	// 内容变更但基准数值不变：基准自动失效，回退分词器。
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/prompts/"+promptID, map[string]any{
		"name": "审计提示词", "category": "custom", "content": "审计提示词 v2",
		"tokenOverrides": map[string]int{
			"gemini": 20, "gemini/vt": 30, "gemini/vt/gemini-2.5-pro": 40,
		},
	}, &promptResp); code != http.StatusOK {
		t.Fatalf("update prompt HTTP %d", code)
	}
	if !promptResp.Item.TokenOverridesStale {
		t.Fatal("内容变更后基准应标记失效")
	}
	if res := count("审计提示词 v2", "gemini-2.5-pro"); res.Source == "manual" {
		t.Fatalf("失效基准不应参与计数，实际 %+v", res)
	}

	// 一键回填会按当前内容重新校准，并写入末级模型路径。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/"+promptID+"/token-reference", map[string]any{
		"family": "gemini/vt/gemini-2.5-flash", "tokens": 42,
	}, &promptResp); code != http.StatusOK {
		t.Fatalf("token-reference HTTP %d", code)
	}
	if promptResp.Item.TokenOverridesStale || promptResp.Item.TokenOverrides["gemini/vt/gemini-2.5-flash"] != 42 {
		t.Fatalf("回填后基准 = %+v", promptResp.Item)
	}
	if res := count("审计提示词 v2", "gemini-2.5-flash"); res.Source != "manual" || res.Tokens != 42 {
		t.Fatalf("回填后应命中 42，实际 %+v", res)
	}
	// 失效的旧基准不会因为本次回填被重新启用。
	if res := count("审计提示词 v2", "gemini-2.5-pro"); res.Source == "manual" {
		t.Fatalf("过时的模型基准不应被重新启用，实际 %+v", res)
	}

	// 回填的模型路径会自动登记到口径树。
	var famResp struct {
		Items []map[string]any `json:"items"`
	}
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/token-families", nil, &famResp); code != http.StatusOK {
		t.Fatalf("families HTTP %d", code)
	}
	raw, _ := json.Marshal(famResp.Items)
	if !strings.Contains(string(raw), `"gemini-2.5-flash"`) {
		t.Fatalf("回填的模型应登记到口径树: %s", raw)
	}

	// 编辑了内容但未存入提示词库时，不套用基准。
	if res := count("临时改写的内容", "gemini-2.5-pro"); res.Source == "manual" {
		t.Fatalf("内容不一致时不应套用基准，实际 %+v", res)
	}

	// 未知口径路径应在保存渠道时拒绝。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "bad", "baseUrl": "https://example.com", "protocol": "openai",
		"apiKey": "sk-test", "tokenFamily": "gemini/unknown",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("未知口径路径 HTTP %d, want 400", code)
	}
	// 渠道不能标注到模型级，模型由审计请求自动拼接。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "too-deep", "baseUrl": "https://example.com", "protocol": "openai",
		"apiKey": "sk-test", "tokenFamily": "gemini/vt/gemini-2.5-pro",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("模型级渠道口径 HTTP %d, want 400", code)
	}
	// 超过三级的回填路径应拒绝。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/prompts/"+promptID+"/token-reference", map[string]any{
		"family": "gemini/vt/gemini-2.5-pro/extra", "tokens": 50,
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("超深口径 HTTP %d, want 400", code)
	}
}

func TestTokenFamiliesSave(t *testing.T) {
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
	ts := httptest.NewServer(New(cfg, st, engine.NewManager(st, nil, nil, 1), tokens.New(dir, true), nil, box).Router())
	defer ts.Close()

	var out struct {
		Items []map[string]any `json:"items"`
	}
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/token-families", map[string]any{
		"items": []map[string]any{{
			"key": "gemini", "label": "Gemini",
			"children": []map[string]any{{"key": "as", "label": "AI Studio"}},
		}},
	}, &out); code != http.StatusOK {
		t.Fatalf("save families HTTP %d", code)
	}
	if len(out.Items) != 1 {
		t.Fatalf("families = %+v", out.Items)
	}

	// 同级重复键必须被拒绝，避免路径歧义。
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/token-families", map[string]any{
		"items": []map[string]any{{
			"key": "gemini", "label": "Gemini",
			"children": []map[string]any{{"key": "as", "label": "A"}, {"key": "as", "label": "B"}},
		}},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("重复键 HTTP %d, want 400", code)
	}

	// meta 应返回当前口径树。
	var meta struct {
		TokenFamilies []map[string]any `json:"tokenFamilies"`
	}
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/meta", nil, &meta); code != http.StatusOK {
		t.Fatalf("meta HTTP %d", code)
	}
	if len(meta.TokenFamilies) != 1 {
		t.Fatalf("meta.tokenFamilies = %+v", meta.TokenFamilies)
	}
}
