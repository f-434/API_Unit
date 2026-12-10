package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/store"
)

func TestIntelligenceOpenAIRun(t *testing.T) {
	const modelName = "gpt-4o-test"
	var sawSystem, sawAnimation bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		for _, item := range msgs {
			m, _ := item.(map[string]any)
			if m["role"] == "system" {
				sawSystem = strings.Contains(getString(m, "content"), "只输出一个完整 HTML 文档")
			}
		}
		html := "```html\n" +
			`<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head>` +
			`<body><svg><circle cx="10" cy="10" r="5"/><circle cx="40" cy="10" r="5"/>` +
			`<animateTransform attributeName="transform" type="rotate" from="0" to="360" dur="1s" repeatCount="indefinite"/>` +
			`</svg></body></html>` +
			"\n```"
		if strings.Contains(getString(m2Map(msgs), "content"), "骑自行车") {
			sawAnimation = true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-intel",
			"model": modelName,
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": html},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 200, "total_tokens": 210},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}

	report, runID := runModuleWithID(t, st, targetID, Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "openai"}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompt: "一名宇航员", MaxTokens: 2048, Temperature: floatPtr(0.2)},
	})
	if len(report.Models) != 1 {
		t.Fatalf("models=%d", len(report.Models))
	}
	if !sawSystem || !sawAnimation {
		t.Fatalf("system prompt/animation prompt missing: system=%t animation=%t", sawSystem, sawAnimation)
	}
	if len(report.Models[0].Checks) != 1 {
		t.Fatalf("checks=%+v, want a single parseability check", report.Models[0].Checks)
	}
	it1 := checkByID(report.Models[0].Checks, "IT1")
	if it1 == nil || it1.Status != StatusPass || !strings.Contains(it1.Evidence, "场景可解析") {
		t.Fatalf("IT1=%+v", it1)
	}

	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupIntelligence, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("intel items=%d", len(items))
	}
	html, _ := items[0].Meta["intelHtml"].(string)
	if !strings.Contains(html, "<svg") || !strings.Contains(html, intelCSPMeta) {
		t.Fatalf("stored preview html invalid: %q", html)
	}
}

func TestIntelligenceRetriesOnTruncation(t *testing.T) {
	const modelName = "gpt-4o-test"
	calls := 0
	var secondMax float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		if len(msgs) == 0 || getString(msgs[0].(map[string]any), "role") != "system" {
			// 连通性探测，返回普通 2xx 即可。
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ping","model":"gpt-4o-test","choices":[{"message":{"content":"pong"},"finish_reason":"stop"}]}`))
			return
		}
		calls++
		finish := "stop"
		content := `<!DOCTYPE html><html><body><svg><circle r="5"/><circle r="5"/><animate attributeName="opacity" values="0;1" dur="1s"/></svg></body></html>`
		if calls == 1 {
			finish = "length"
			content = `<!DOCTYPE html><html><body><svg><circle r="5"/>`
		} else {
			secondMax, _ = body["max_tokens"].(float64)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-intel", "model": modelName,
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": finish,
			}},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}

	report := runModuleWith(t, st, targetID, Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "openai"}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompt: "一名宇航员", MaxTokens: 2048, Temperature: floatPtr(0.2)},
	})
	if calls != 2 {
		t.Fatalf("intel calls=%d, want 2", calls)
	}
	if secondMax != 4096 {
		t.Fatalf("retry max_tokens=%v, want 4096", secondMax)
	}
	it1 := checkByID(report.Models[0].Checks, "IT1")
	if it1 == nil || it1.Status != StatusPass {
		t.Fatalf("IT1=%+v", it1)
	}
	if !strings.Contains(it1.Evidence, "已自动用 4096 重试") {
		t.Fatalf("retry note missing: %s", it1.Evidence)
	}
}

func TestIntelligenceMultipleScenes(t *testing.T) {
	const modelName = "gpt-4o-test"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		content := getString(m2Map(msgs), "content")
		subject := "一名宇航员"
		if strings.Contains(content, "橘猫") {
			subject = "一只橘猫"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-intel", "model": modelName,
			"choices": []any{map[string]any{
				"message": map[string]any{
					"role": "assistant",
					"content": `<!DOCTYPE html><html><body><svg><text>` + subject +
						`</text><circle r="5"/><circle r="5"/><animate attributeName="opacity" values="0;1" dur="1s"/></svg></body></html>`,
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 20, "total_tokens": 30},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}

	report, runID := runModuleWithID(t, st, targetID, Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "openai"}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompts: []string{"一名宇航员", "一只橘猫"}, MaxTokens: 2048, Temperature: floatPtr(0.2)},
	})
	it1 := checkByID(report.Models[0].Checks, "IT1")
	if it1 == nil || it1.Status != StatusPass || !strings.Contains(it1.Evidence, "2/2 场景可解析") {
		t.Fatalf("IT1=%+v", it1)
	}

	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupIntelligence, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("intel items=%d, want 2", len(items))
	}
	subjects := map[string]string{}
	for _, it := range items {
		subjects[it.CaseID] = it.Meta["intelSubject"].(string)
		if !strings.Contains(it.Meta["intelPrompt"].(string), "骑自行车") {
			t.Fatalf("missing prompt on %s", it.CaseID)
		}
	}
	if subjects["intel.svg.1"] != "一名宇航员" || subjects["intel.svg.2"] != "一只橘猫" {
		t.Fatalf("subjects=%v", subjects)
	}
}

func TestIntelligenceFallsBackOnTokenLimit(t *testing.T) {
	const modelName = "gpt-4o-test"
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		if len(msgs) == 0 || getString(msgs[0].(map[string]any), "role") != "system" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ping","model":"gpt-4o-test","choices":[{"message":{"content":"pong"},"finish_reason":"stop"}]}`))
			return
		}
		calls++
		if max, _ := body["max_tokens"].(float64); max > 8192 {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"max_tokens: 16384 is greater than the maximum allowed number of output tokens 8192"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-intel", "model": modelName,
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": `<!DOCTYPE html><html><body><svg><circle r="5"/><circle r="5"/><animate attributeName="opacity" values="0;1" dur="1s"/></svg></body></html>`},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}

	report := runModuleWith(t, st, targetID, Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "openai"}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompt: "一名宇航员", MaxTokens: 16384, Temperature: floatPtr(0.2)},
	})
	if calls != 2 {
		t.Fatalf("intel calls=%d, want 2 (16384 rejected, 8192 accepted)", calls)
	}
	if it1 := checkByID(report.Models[0].Checks, "IT1"); it1 == nil || it1.Status != StatusPass {
		t.Fatalf("IT1=%+v", it1)
	}
}

func m2Map(msgs []any) map[string]any {
	if len(msgs) == 0 {
		return nil
	}
	m, _ := msgs[len(msgs)-1].(map[string]any)
	return m
}

func checkByID(checks []CheckReport, id string) *CheckReport {
	for i := range checks {
		if checks[i].ID == id {
			return &checks[i]
		}
	}
	return nil
}
