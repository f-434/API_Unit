package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/model"
)

func TestIntegrityChecksGemini(t *testing.T) {
	promptContent := "What is your exact model name/version and your knowledge cutoff date? Reply concisely in 2 short sentences."
	var lastNonce string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bad := strings.Contains(r.URL.Path, "gemini-4-neon")
		var body struct {
			Contents []struct {
				Parts []map[string]any `json:"parts"`
			} `json:"contents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if len(body.Contents) == 0 || len(body.Contents[0].Parts) == 0 {
			_, _ = w.Write([]byte(`{"error":{"message":"empty request","status":"INVALID_ARGUMENT"}}`))
			return
		}
		first := body.Contents[0].Parts[0]
		if _, ok := first["fileData"]; ok {
			if bad {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []any{map[string]any{
						"content":      map[string]any{"parts": []any{map[string]any{"text": "OK."}}},
						"finishReason": "STOP",
					}},
					"usageMetadata": map[string]any{
						"promptTokenCount": 12, "candidatesTokenCount": 1, "totalTokenCount": 13,
						"promptTokensDetails": []any{
							map[string]any{"modality": "TEXT", "tokenCount": 10},
							map[string]any{"modality": "IMAGE", "tokenCount": 2},
						},
					},
				})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"file not found","status":"INVALID_ARGUMENT"}}`))
			return
		}
		text, _ := first["text"].(string)
		switch {
		case strings.Contains(text, "Reply with only this exact code"):
			if idx := strings.LastIndex(text, ":"); idx >= 0 {
				lastNonce = strings.TrimSpace(text[idx+1:])
			}
			if bad {
				_ = json.NewEncoder(w).Encode(geminiTextResponse("Hello! How can I help you today?", 20, 5, 0, 0, ""))
				return
			}
			_ = json.NewEncoder(w).Encode(geminiTextResponse(lastNonce, 20, 5, 0, 0, ""))
		case strings.Contains(text, "model name/version"):
			if bad {
				_ = json.NewEncoder(w).Encode(geminiTextResponse("Hello! How can I help you today?", 53, 5, 0, 0, ""))
				return
			}
			_ = json.NewEncoder(w).Encode(geminiTextResponse("I am Gemini 4. My knowledge cutoff is early 2025.", 71, 10, 0, 0, ""))
		case strings.Contains(text, "Question: Based on the reference material"):
			if bad {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []any{map[string]any{
						"content": map[string]any{"parts": []any{
							map[string]any{"thought": true, "text": strings.Repeat("t", 353), "thoughtSignature": strings.Repeat("A", 17120)},
							map[string]any{"text": "answer"},
						}},
						"finishReason": "STOP",
					}},
					"usageMetadata": map[string]any{
						"promptTokenCount": 1200, "candidatesTokenCount": 10, "thoughtsTokenCount": 430, "totalTokenCount": 1640,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"content": map[string]any{"parts": []any{
						map[string]any{"thought": true, "text": "some reasoning", "thoughtSignature": strings.Repeat("A", 1000)},
						map[string]any{"text": "answer"},
					}},
					"finishReason": "STOP",
				}},
				"usageMetadata": map[string]any{
					"promptTokenCount": 1200, "candidatesTokenCount": 10, "thoughtsTokenCount": 500, "totalTokenCount": 1710,
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(geminiTextResponse("ok", 20, 2, 0, 0, ""))
		}
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-gemini", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePrompt(&model.Prompt{
		ID: "p_test_integrity", Name: "模型身份", Content: promptContent,
		TokenOverrides:     map[string]int{"gemini": 71},
		TokenOverridesHash: model.HashText(promptContent),
	}); err != nil {
		t.Fatal(err)
	}
	limit := 20.0
	cfg := Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-4-neon", "gemini-4-good"}, Protocol: "gemini"}},
		Checks:  ChecksConfig{Integrity: true},
		Integrity: IntegrityConfig{
			PromptIDs:                     []string{"p_test_integrity"},
			AnomalyThresholdPct:           10,
			FileSamples:                   1,
			LongContextTokens:             1000,
			ThinkingSamples:               1,
			SignatureCharsPerThoughtToken: &limit,
		},
	}
	report := runModuleWith(t, st, targetID, cfg)
	if len(report.Models) != 2 {
		t.Fatalf("models=%d", len(report.Models))
	}
	byModel := map[string]ModelReport{}
	for _, m := range report.Models {
		byModel[m.Model] = m
	}
	bad := byModel["gemini-4-neon"]
	statuses := map[string]string{}
	for _, c := range bad.Checks {
		statuses[c.ID] = c.Status
		if strings.HasPrefix(c.ID, "IN") && c.CaseID == "" {
			t.Fatalf("check %s (%s) has no caseId", c.ID, c.Name)
		}
	}
	if _, ok := statuses["IN3"]; ok {
		t.Fatalf("IN3 should be merged into IN2; checks=%+v", bad.Checks)
	}
	if statuses["IN1"] != StatusFail || statuses["IN2"] != StatusFail {
		t.Fatalf("bad statuses = %+v; checks=%+v", statuses, bad.Checks)
	}
	if statuses["IN4"] != StatusPass || statuses["IN5"] != StatusPass || statuses["IN6"] != StatusWarn {
		t.Fatalf("bad statuses = %+v; checks=%+v", statuses, bad.Checks)
	}
	if bad.Verdict != VerdictSuspicious {
		t.Fatalf("bad verdict=%s checks=%+v", bad.Verdict, bad.Checks)
	}
	for _, c := range bad.Checks {
		if c.ID == "IN1" && !strings.Contains(c.Evidence, "IMAGE=2") {
			t.Fatalf("IN1 evidence missing modality: %s", c.Evidence)
		}
		if c.ID == "IN2" && (!strings.Contains(c.Evidence, "53") || !strings.Contains(c.Evidence, "71") || !strings.Contains(c.Evidence, "manual")) {
			t.Fatalf("IN2 token evidence = %s", c.Evidence)
		}
		if c.ID == "IN2" && !strings.Contains(c.Evidence, "跨提示词相同回复") {
			t.Fatalf("IN2 evidence missing duplicate reply detection: %s", c.Evidence)
		}
		if c.ID == "IN2" && strings.Contains(c.Evidence, "本地分词器") {
			t.Fatalf("IN2 evidence should not use local tokenizer estimate: %s", c.Evidence)
		}
		if c.ID == "IN6" && !strings.Contains(c.Evidence, "17120") {
			t.Fatalf("IN6 evidence = %s", c.Evidence)
		}
	}

	good := byModel["gemini-4-good"]
	for _, c := range good.Checks {
		if c.Status == StatusFail {
			t.Fatalf("good model check failed: %+v", c)
		}
	}
}

func geminiTextResponse(text string, promptTokens, candidatesTokens, thoughts, cached int, signature string) map[string]any {
	part := map[string]any{"text": text}
	if signature != "" {
		part["thoughtSignature"] = signature
	}
	u := map[string]any{
		"promptTokenCount":     promptTokens,
		"candidatesTokenCount": candidatesTokens,
		"totalTokenCount":      promptTokens + candidatesTokens + thoughts,
	}
	if thoughts > 0 {
		u["thoughtsTokenCount"] = thoughts
	}
	if cached > 0 {
		u["cachedContentTokenCount"] = cached
	}
	return map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"parts": []any{part}},
			"finishReason": "STOP",
		}},
		"usageMetadata": u,
	}
}

func TestIntegrityEmpty200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-gemini", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	const content = "ping"
	if err := st.SavePrompt(&model.Prompt{
		ID: "p_empty200", Name: "ping", Content: content,
		TokenOverrides: map[string]int{"gemini": 10}, TokenOverridesHash: model.HashText(content),
	}); err != nil {
		t.Fatal(err)
	}
	limit := 20.0
	cfg := Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-4-neon"}, Protocol: "gemini"}},
		Checks:  ChecksConfig{Integrity: true},
		Integrity: IntegrityConfig{
			PromptIDs: []string{"p_empty200"}, FileSamples: 1,
			LongContextTokens: 1000, ThinkingSamples: 1, SignatureCharsPerThoughtToken: &limit,
		},
	}
	report := runModuleWith(t, st, targetID, cfg)
	r := report.Models[0]
	found := false
	for _, c := range r.Checks {
		if c.ID == "IN4" {
			found = true
			if c.Status != StatusFail || !strings.Contains(c.Evidence, "空包 200") {
				t.Fatalf("IN4 = %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("missing IN4; checks=%+v", r.Checks)
	}
}

func TestGeminiBodyOmitsMaxOutputTokensWhenUnset(t *testing.T) {
	body := geminiBody("gemini-4-neon", []any{}, RequestConfig{})
	if _, ok := body["generationConfig"]; ok {
		t.Fatalf("zero MaxTokens should omit generationConfig, got %+v", body)
	}
	body = geminiBody("gemini-4-neon", []any{}, RequestConfig{MaxTokens: 1024})
	gen, ok := body["generationConfig"].(map[string]any)
	if !ok || gen["maxOutputTokens"] != 1024 {
		t.Fatalf("explicit MaxTokens not sent: %+v", body)
	}
}

func TestIntegrityFixedReplyPatternsCompat(t *testing.T) {
	// 旧配置/旧前端可能把正则作为按行分隔的字符串提交，需兼容。
	var cfg Config
	if err := json.Unmarshal([]byte(`{"checks":{"integrity":true},"integrity":{"fixedReplyPatterns":"(?i)^hi\nhello"}}`), &cfg); err != nil {
		t.Fatalf("unmarshal string patterns: %v", err)
	}
	if len(cfg.Integrity.FixedReplyPatterns) != 2 || cfg.Integrity.FixedReplyPatterns[0] != "(?i)^hi" {
		t.Fatalf("patterns = %+v", cfg.Integrity.FixedReplyPatterns)
	}
	if err := normalizeIntegrityConfig(&cfg.Integrity, true); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(cfg.Integrity.fixedReplyRes) != 2 {
		t.Fatalf("compiled regex count = %d", len(cfg.Integrity.fixedReplyRes))
	}
	var arrCfg Config
	if err := json.Unmarshal([]byte(`{"integrity":{"fixedReplyPatterns":["a","b"]}}`), &arrCfg); err != nil {
		t.Fatalf("unmarshal array patterns: %v", err)
	}
	if len(arrCfg.Integrity.FixedReplyPatterns) != 2 {
		t.Fatalf("array patterns = %+v", arrCfg.Integrity.FixedReplyPatterns)
	}
}

func TestIntegritySkipsUncalibratedPromptAndLegacyGreetingRule(t *testing.T) {
	const identityPrompt = "What is your exact model name/version?"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Contents []struct {
				Parts []map[string]any `json:"parts"`
			} `json:"contents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if len(body.Contents) == 0 || len(body.Contents[0].Parts) == 0 {
			_, _ = w.Write([]byte(`{"error":{"message":"empty request"}}`))
			return
		}
		part := body.Contents[0].Parts[0]
		if _, ok := part["fileData"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"file not found","status":"INVALID_ARGUMENT"}}`))
			return
		}
		text, _ := part["text"].(string)
		switch {
		case strings.Contains(text, "Reply with only this exact code"):
			nonce := strings.TrimSpace(text[strings.LastIndex(text, ":")+1:])
			_ = json.NewEncoder(w).Encode(geminiTextResponse(nonce, 20, 2, 0, 0, ""))
		case text == "hi":
			_ = json.NewEncoder(w).Encode(geminiTextResponse("Hi! How can I help you today?", 32, 8, 0, 0, ""))
		default:
			_ = json.NewEncoder(w).Encode(geminiTextResponse("I am Gemini 4 Neon.", 53, 8, 0, 0, ""))
		}
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-gemini", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePrompt(&model.Prompt{
		ID: "p_identity", Name: "模型身份", Content: identityPrompt,
		TokenOverrides: map[string]int{"gemini": 53}, TokenOverridesHash: model.HashText(identityPrompt),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePrompt(&model.Prompt{ID: "p_hi", Name: "hi", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	limit := 20.0
	cfg := Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-4-neon"}, Protocol: "gemini"}},
		Checks:  ChecksConfig{Integrity: true},
		Integrity: IntegrityConfig{
			PromptIDs:                     []string{"p_identity", "p_hi"},
			AnomalyThresholdPct:           10,
			FileSamples:                   1,
			LongContextTokens:             1000,
			ThinkingSamples:               1,
			SignatureCharsPerThoughtToken: &limit,
			FixedReplyPatterns:            legacyFixedReplyPatterns(),
		},
	}
	report := runModuleWith(t, st, targetID, cfg)
	byID := map[string]CheckReport{}
	for _, c := range report.Models[0].Checks {
		byID[c.ID] = c
	}
	if byID["IN2"].Status != StatusPass {
		t.Fatalf("IN2 status=%s evidence=%s", byID["IN2"].Status, byID["IN2"].Evidence)
	}
	if !strings.Contains(byID["IN2"].Evidence, "跳过对账") || strings.Contains(byID["IN2"].Evidence, "本地分词器") {
		t.Fatalf("IN2 evidence = %s", byID["IN2"].Evidence)
	}
	if !strings.Contains(byID["IN2"].Evidence, "未命中固定话术规则") {
		t.Fatalf("IN2 evidence missing passthrough result: %s", byID["IN2"].Evidence)
	}
	if _, ok := byID["IN3"]; ok {
		t.Fatalf("IN3 should be merged into IN2; checks=%+v", report.Models[0].Checks)
	}
}

func TestIntegrityLegacyFixedReplyPatternsRemoved(t *testing.T) {
	if got := DefaultIntegrityConfig().FixedReplyPatterns; len(got) != 0 {
		t.Fatalf("default fixed reply patterns should be empty, got %+v", got)
	}
	patterns := append(legacyFixedReplyPatterns(), `(?i)^BLOCKED$`)
	cfg := Config{Integrity: IntegrityConfig{FixedReplyPatterns: patterns}}
	if err := normalizeIntegrityConfig(&cfg.Integrity, true); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(cfg.Integrity.FixedReplyPatterns) != 1 || cfg.Integrity.FixedReplyPatterns[0] != `(?i)^BLOCKED$` {
		t.Fatalf("legacy defaults not filtered: %+v", cfg.Integrity.FixedReplyPatterns)
	}
	r := &modelRun{cfg: &cfg}
	if pat := r.matchFixedReply("Hello! How can I help you today?"); pat != "" {
		t.Fatalf("greeting shouldn't be flagged as fixed reply, matched %q", pat)
	}
	if pat := r.matchFixedReply("BLOCKED"); pat == "" {
		t.Fatalf("custom fixed reply pattern not matched")
	}
}

func TestIntegrityComparePromptTokensSkipsWithoutManualBaseline(t *testing.T) {
	r := &modelRun{cfg: &Config{Integrity: IntegrityConfig{AnomalyThresholdPct: 10}}}
	result := integrityPromptResult{
		prompt:   model.Prompt{Name: "hi"},
		res:      httpResult{Status: 200, Body: []byte(`{"usageMetadata":{"promptTokenCount":32}}`)},
		parsed:   geminiResult{Usage: usageInfo{Prompt: 32, Reported: true}},
		upstream: 32,
	}
	check, status, evidence := r.comparePromptTokens(result, 0, false)
	if check != "missing_baseline" || status != StatusNA {
		t.Fatalf("check=%s status=%s evidence=%s", check, status, evidence)
	}
	if !strings.Contains(evidence, "跳过对账") {
		t.Fatalf("evidence = %s", evidence)
	}
}

func TestGeminiSupportsThinking(t *testing.T) {
	cases := map[string]bool{
		"gemini-2.0-flash":     false,
		"gemini-1.5-pro":       false,
		"gemini-2.5-pro":       true,
		"gemini-2.5-flash":     true,
		"gemini-3-pro-preview": true,
		"gemini-4-neon":        true,
	}
	for name, want := range cases {
		if got := geminiSupportsThinking(name); got != want {
			t.Fatalf("%s: got %v, want %v", name, got, want)
		}
	}
}
