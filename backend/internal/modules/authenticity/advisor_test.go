package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/model"
	"apiunit/internal/store"
)

func TestValidateAdvisorConfig(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw, _ := json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Advisor: true},
	})
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := validated.(*Config)
	if cfg.Advisor.ToolType != "advisor_20260301" ||
		cfg.Advisor.ToolName != "advisor" ||
		cfg.Advisor.AdvisorModel != "claude-opus-5-5" ||
		cfg.Advisor.MaxUses != 3 ||
		cfg.Advisor.AdvisorMaxTokens != 4096 ||
		cfg.Advisor.MaxTokens != 4096 ||
		cfg.Advisor.BetaHeader != "advisor-tool-2026-03-01" ||
		cfg.Advisor.AnthropicVersion != "2026-10-21" ||
		cfg.Advisor.Prompt == "" {
		t.Fatalf("unexpected advisor defaults: %+v", cfg.Advisor)
	}

	raw, _ = json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Advisor: true},
		Advisor: AdvisorConfig{
			ToolType:         "advisor_20260301",
			ToolName:         "advisor",
			AdvisorModel:     "claude-opus-4-8",
			MaxUses:          5,
			AdvisorMaxTokens: 2048,
			MaxTokens:        8192,
			BetaHeader:       " advisor-tool-2026-03-01 , other-beta ",
			AnthropicVersion: "2026-10-21",
			Prompt:           "custom prompt",
		},
	})
	validated, err = mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg = validated.(*Config)
	if cfg.Advisor.BetaHeader != "advisor-tool-2026-03-01,other-beta" {
		t.Fatalf("beta normalization = %q", cfg.Advisor.BetaHeader)
	}

	bad := []AdvisorConfig{
		{BetaHeader: "advisor-tool-2026-03-01\r\nX-Evil: 1"},
		{AnthropicVersion: "2026-10-21\r\nX-Evil: 1"},
		{ToolName: "bad name"},
		{MaxUses: 99},
		{AdvisorMaxTokens: 512},
		{MaxTokens: 99999},
	}
	for i, c := range bad {
		raw, _ = json.Marshal(Config{
			Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
			Checks:  ChecksConfig{Advisor: true},
			Advisor: c,
		})
		if _, err := mod.Validate(raw); err == nil {
			t.Fatalf("invalid advisor config #%d should be rejected: %+v", i, c)
		}
	}
}

func TestAdvisorToolRunSuccess(t *testing.T) {
	const modelName = "claude-sonnet-5"
	var gotPath string
	var gotHeaders http.Header
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotHeaders = r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_advisor", "type": "message", "role": "assistant", "model": modelName,
			"content": []any{
				map[string]any{"type": "server_tool_use", "id": "srvtoolu_1", "name": "advisor", "input": map[string]any{}},
				map[string]any{
					"type": "advisor_tool_result", "tool_use_id": "srvtoolu_1",
					"content": map[string]any{"type": "advisor_redacted_result", "encrypted_content": "encrypted-blob", "stop_reason": "end_turn"},
				},
				map[string]any{"type": "text", "text": "高并发 Go Worker Pool 设计如下：..."},
			},
			"stop_reason": "end_turn",
			"usage": map[string]any{
				"input_tokens": 100, "output_tokens": 50,
				"iterations": []any{
					map[string]any{"type": "message", "input_tokens": 100, "output_tokens": 20},
					map[string]any{"type": "advisor_message", "model": "claude-opus-5-5", "input_tokens": 80, "output_tokens": 30},
					map[string]any{"type": "message", "input_tokens": 120, "output_tokens": 30},
				},
			},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}

	report, runID := runModuleWithID(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "claude"}},
		Checks:  ChecksConfig{Advisor: true},
	})
	if gotPath != "/v1/messages" {
		t.Fatalf("path=%q, want /v1/messages", gotPath)
	}
	if gotHeaders.Get("anthropic-beta") != "advisor-tool-2026-03-01" {
		t.Fatalf("anthropic-beta=%q", gotHeaders.Get("anthropic-beta"))
	}
	if gotHeaders.Get("anthropic-version") != "2026-10-21" {
		t.Fatalf("anthropic-version=%q", gotHeaders.Get("anthropic-version"))
	}
	if gotHeaders.Get("x-api-key") != "sk-ant-test" {
		t.Fatalf("x-api-key=%q", gotHeaders.Get("x-api-key"))
	}
	if gotBody["model"] != modelName || gotBody["max_tokens"] != float64(4096) {
		t.Fatalf("body model/max_tokens=%v/%v", gotBody["model"], gotBody["max_tokens"])
	}
	tools, _ := gotBody["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools=%v", gotBody["tools"])
	}
	tool, _ := tools[0].(map[string]any)
	if tool["type"] != "advisor_20260301" || tool["name"] != "advisor" || tool["model"] != "claude-opus-5-5" ||
		tool["max_uses"] != float64(3) {
		t.Fatalf("tool=%v", tool)
	}
	if _, ok := tool["max_tokens"]; ok {
		t.Fatalf("advisor tool must not send max_tokens: %v", tool)
	}
	if !strings.Contains(strings.TrimSpace(gotBody["messages"].([]any)[0].(map[string]any)["content"].(string)), "Go Worker Pool") {
		t.Fatalf("unexpected prompt: %v", gotBody["messages"])
	}

	checks := report.Models[0].Checks
	for _, id := range []string{"AD1", "AD2", "AD3", "AD4", "AD5", "AD6"} {
		c := checkByID(checks, id)
		if c == nil || c.Status != StatusPass {
			t.Fatalf("%s=%+v, all=%+v", id, c, checks)
		}
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupAdvisor, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("advisor items=%d, want 1", len(items))
	}
	if items[0].Meta["advisorModel"] != "claude-opus-5-5" || items[0].Meta["advisorResultKind"] != "advisor_redacted_result" {
		t.Fatalf("advisor meta=%+v", items[0].Meta)
	}
}

func TestAdvisorToolCustomParamsAndPlainResult(t *testing.T) {
	const modelName = "claude-haiku-5-5"
	var gotHeaders http.Header
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_advisor_2", "type": "message", "role": "assistant", "model": modelName,
			"content": []any{
				map[string]any{"type": "server_tool_use", "id": "srvtoolu_2", "name": "advisor_v2", "input": map[string]any{}},
				map[string]any{
					"type": "advisor_tool_result", "tool_use_id": "srvtoolu_2",
					"content": map[string]any{"type": "advisor_result", "text": "use a bounded channel queue", "stop_reason": "end_turn"},
				},
				map[string]any{"type": "text", "text": "done"},
			},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-ant-oat-test"); err != nil {
		t.Fatal(err)
	}

	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "claude"}},
		Checks:  ChecksConfig{Advisor: true},
		Advisor: AdvisorConfig{
			ToolType:         "advisor_20260401",
			ToolName:         "advisor_v2",
			AdvisorModel:     "claude-opus-5-5",
			MaxUses:          7,
			AdvisorMaxTokens: 8192,
			MaxTokens:        4096,
			BetaHeader:       "advisor-tool-2026-04-01",
			AnthropicVersion: "2026-11-01",
			Prompt:           "custom advisor prompt",
		},
	})
	if gotHeaders.Get("anthropic-beta") != "oauth-2025-04-20,advisor-tool-2026-04-01" {
		t.Fatalf("oauth beta join=%q", gotHeaders.Get("anthropic-beta"))
	}
	if gotHeaders.Get("anthropic-version") != "2026-11-01" {
		t.Fatalf("anthropic-version=%q", gotHeaders.Get("anthropic-version"))
	}
	tool := gotBody["tools"].([]any)[0].(map[string]any)
	if tool["type"] != "advisor_20260401" || tool["name"] != "advisor_v2" || tool["max_uses"] != float64(7) {
		t.Fatalf("custom tool=%v", tool)
	}
	if _, ok := tool["max_tokens"]; ok {
		t.Fatalf("custom advisor tool must not send max_tokens: %v", tool)
	}
	if gotBody["max_tokens"] != float64(4096) {
		t.Fatalf("max_tokens=%v", gotBody["max_tokens"])
	}
	checks := report.Models[0].Checks
	ad4 := checkByID(checks, "AD4")
	if ad4 == nil || ad4.Status != StatusPass || !strings.Contains(ad4.Evidence, "bounded channel queue") {
		t.Fatalf("AD4=%+v", ad4)
	}
	// 自定义测试没有 iterations，AD6 应为警告而不是失败。
	if ad6 := checkByID(checks, "AD6"); ad6 == nil || ad6.Status != StatusWarn {
		t.Fatalf("AD6=%+v", ad6)
	}
}

func TestAdvisorToolNon200Fails(t *testing.T) {
	for _, status := range []int{201, 400, 500} {
		st, targetID := testStore(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"boom"}}`))
		}))
		target, err := st.GetTarget(targetID, true)
		if err != nil {
			t.Fatal(err)
		}
		target.BaseURL = srv.URL
		target.Protocol = model.ProtocolClaude
		if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
			t.Fatal(err)
		}
		report, runID := runModuleWithID(t, st, targetID, Config{
			Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
			Checks:  ChecksConfig{Advisor: true},
		})
		srv.Close()
		ad1 := checkByID(report.Models[0].Checks, "AD1")
		if ad1 == nil || ad1.Status != StatusFail {
			t.Fatalf("status %d: AD1=%+v", status, ad1)
		}
		if strings.HasPrefix(ad1.Evidence, "HTTP 200") {
			t.Fatalf("status %d: unexpected evidence %q", status, ad1.Evidence)
		}
		items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupAdvisor, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 {
			t.Fatalf("status %d: advisor items=%d", status, len(items))
		}
	}
}

func TestAdvisorToolNonClaudeNA(t *testing.T) {
	st, targetID := testStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","model":"gpt-4o","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolOpenAI
	if err := st.SaveTarget(&target.Target, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-4o"}, Protocol: "openai"}},
		Checks:  ChecksConfig{Advisor: true},
	})
	ad0 := checkByID(report.Models[0].Checks, "AD0")
	if ad0 == nil || ad0.Status != StatusNA {
		t.Fatalf("AD0=%+v", ad0)
	}
	if ad0.CaseID != "" {
		t.Fatalf("AD0 must not carry caseId: %+v", ad0)
	}
}

func TestAdvisorToolResultEdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		content  []any
		wantAD4  string
		wantText string
	}{
		{
			name: "error_then_success",
			content: []any{
				map[string]any{"type": "server_tool_use", "id": "s1", "name": "advisor", "input": map[string]any{}},
				map[string]any{
					"type": "advisor_tool_result", "tool_use_id": "s1",
					"content": map[string]any{"type": "advisor_tool_result_error", "error_code": "max_uses_exceeded"},
				},
				map[string]any{
					"type": "advisor_tool_result", "tool_use_id": "s1",
					"content": map[string]any{"type": "advisor_redacted_result", "encrypted_content": "abc"},
				},
				map[string]any{"type": "text", "text": "ok"},
			},
			wantAD4: StatusPass,
		},
		{
			name: "empty_redacted",
			content: []any{
				map[string]any{"type": "server_tool_use", "id": "s1", "name": "advisor", "input": map[string]any{}},
				map[string]any{
					"type": "advisor_tool_result", "tool_use_id": "s1",
					"content": map[string]any{"type": "advisor_redacted_result"},
				},
				map[string]any{"type": "text", "text": "ok"},
			},
			wantAD4:  StatusFail,
			wantText: "缺少 encrypted_content",
		},
		{
			name: "error_without_code",
			content: []any{
				map[string]any{"type": "server_tool_use", "id": "s1", "name": "advisor", "input": map[string]any{}},
				map[string]any{
					"type": "advisor_tool_result", "tool_use_id": "s1",
					"content": map[string]any{"type": "advisor_tool_result_error"},
				},
				map[string]any{"type": "text", "text": "ok"},
			},
			wantAD4:  StatusFail,
			wantText: "unknown",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, targetID := testStore(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": "msg_edge", "type": "message", "role": "assistant", "model": "claude-sonnet-5",
					"content": tc.content, "stop_reason": "end_turn",
					"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
				})
			}))
			defer srv.Close()
			target, err := st.GetTarget(targetID, true)
			if err != nil {
				t.Fatal(err)
			}
			target.BaseURL = srv.URL
			target.Protocol = model.ProtocolClaude
			if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
				t.Fatal(err)
			}
			report := runModuleWith(t, st, targetID, Config{
				Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
				Checks:  ChecksConfig{Advisor: true},
			})
			ad4 := checkByID(report.Models[0].Checks, "AD4")
			if ad4 == nil || ad4.Status != tc.wantAD4 {
				t.Fatalf("AD4=%+v, want %s", ad4, tc.wantAD4)
			}
			if tc.wantText != "" && !strings.Contains(ad4.Evidence, tc.wantText) {
				t.Fatalf("AD4 evidence=%q, want contains %q", ad4.Evidence, tc.wantText)
			}
		})
	}
}

func TestValidateAdvisorDisabledSkipsValidation(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw, _ := json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Fingerprint: true},
		Advisor: AdvisorConfig{BetaHeader: "invalid beta!", ToolName: "my advisor"},
	})
	if _, err := mod.Validate(raw); err != nil {
		t.Fatalf("disabled advisor config must not block validation: %v", err)
	}
}

func TestAdvisorDefaultPromptUsesCustomToolName(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1}}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	target, err := st.GetTarget(targetID, true)
	if err != nil {
		t.Fatal(err)
	}
	target.BaseURL = srv.URL
	target.Protocol = model.ProtocolClaude
	if err := st.SaveTarget(&target.Target, "sk-ant-test"); err != nil {
		t.Fatal(err)
	}
	_ = runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-sonnet-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{Advisor: true},
		Advisor: AdvisorConfig{ToolName: "advisor_v2"},
	})
	msg, _ := gotBody["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(msg, "advisor_v2") || strings.Contains(msg, "咨询 advisor：") {
		t.Fatalf("default prompt should target custom tool name, got %q", msg)
	}
}
