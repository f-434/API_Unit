package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"apiunit/internal/engine"
	"apiunit/internal/model"
)

func TestBuiltinToolConfigDefaults(t *testing.T) {
	st, _ := testStore(t)
	raw, _ := json.Marshal(map[string]any{
		"targets": []map[string]any{{"targetId": "t", "models": []string{"m"}, "protocol": "auto"}},
		"checks":  map[string]any{"builtinTool": true},
	})
	cfgAny, err := New(st).Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgAny.(*Config)
	if cfg.BuiltinTool.Prompt != builtinToolDefaultPrompt ||
		cfg.BuiltinTool.Expected != builtinToolDefaultExpected ||
		cfg.BuiltinTool.MaxTokens != builtinToolDefaultMaxToken ||
		builtinThinkingLevel(cfg.BuiltinTool) != intelThinkLow ||
		cfg.BuiltinTool.TimeoutMs != builtinToolDefaultTimeout {
		t.Fatalf("defaults = %+v", cfg.BuiltinTool)
	}
}

func TestBuiltinMatchesExpected(t *testing.T) {
	if !builtinMatchesExpected("sum = 320988850\n", "320988850") {
		t.Fatal("应匹配独立整数")
	}
	if !builtinMatchesExpected("{\"output\": \"320,988,850\"}", "320988850") {
		t.Fatal("应忽略千位分隔符")
	}
	if builtinMatchesExpected("13209888500", "320988850") {
		t.Fatal("不应匹配数字子串")
	}
	if !builtinMatchesExpected("Result: TOKEN-abc", "token-abc") {
		t.Fatal("文本期望应忽略大小写")
	}
}

func TestBuiltinGeminiCodeExecution(t *testing.T) {
	var sawRequest atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v1beta/models/gemini-3.1-pro-preview:generateContent") {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tools, _ := body["tools"].([]any)
		if len(tools) != 1 {
			t.Fatalf("tools=%v", body["tools"])
		}
		tool, _ := tools[0].(map[string]any)
		if _, ok := tool["codeExecution"]; !ok {
			t.Fatalf("缺少 codeExecution 工具: %v", tool)
		}
		gen, _ := body["generationConfig"].(map[string]any)
		if gen["maxOutputTokens"] != float64(2048) {
			t.Fatalf("maxOutputTokens=%v", gen["maxOutputTokens"])
		}
		thinking, _ := gen["thinkingConfig"].(map[string]any)
		if thinking["thinkingLevel"] != "LOW" {
			t.Fatalf("thinkingConfig=%v", gen["thinkingConfig"])
		}
		contents, _ := body["contents"].([]any)
		part := contents[0].(map[string]any)["parts"].([]any)[0].(map[string]any)
		if !strings.Contains(part["text"].(string), "987") {
			t.Fatalf("prompt=%v", part["text"])
		}
		sawRequest.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"responseId":"resp_gem",
			"modelVersion":"gemini-3.1-pro-preview",
			"candidates":[{
				"content":{"role":"model","parts":[
					{"executableCode":{"language":"PYTHON","code":"print(sum(i*i for i in range(1, 988)))"}},
					{"codeExecutionResult":{"outcome":"OUTCOME_OK","output":"320988850\n"}},
					{"text":"320988850"}
				]},
				"finishReason":"STOP"
			}],
			"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":10,"totalTokenCount":40}
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-gemini", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-3.1-pro-preview"}, Protocol: "gemini"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	if !sawRequest.Load() {
		t.Fatal("未发送 Gemini 内置工具调用请求")
	}
	assertBuiltinChecksPassed(t, report)
}

func TestBuiltinOpenAICodeInterpreter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tools, _ := body["tools"].([]any)
		if len(tools) != 1 {
			t.Fatalf("tools=%v", body["tools"])
		}
		tool, _ := tools[0].(map[string]any)
		if tool["type"] != "code_interpreter" {
			t.Fatalf("tool=%v", tool)
		}
		container, _ := tool["container"].(map[string]any)
		if container["type"] != "auto" {
			t.Fatalf("container=%v", tool["container"])
		}
		include, _ := body["include"].([]any)
		foundInclude := false
		for _, v := range include {
			if v == "code_interpreter_call.outputs" {
				foundInclude = true
			}
		}
		if !foundInclude {
			t.Fatalf("include=%v", body["include"])
		}
		if body["tool_choice"] != "required" {
			t.Fatalf("tool_choice=%v", body["tool_choice"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"resp_1","model":"gpt-6.3-astra","status":"completed",
			"output":[
				{"type":"code_interpreter_call","id":"ci_1","code":"print(sum(i*i for i in range(1,988)))","container_id":"cntr_1","status":"completed","outputs":[{"type":"logs","logs":"320988850\n"}]},
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"320988850"}]}
			],
			"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-openai", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6.3-astra"}, Protocol: "openai"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	assertBuiltinChecksPassed(t, report)
}

func TestBuiltinOpenAIResponsesUnsupportedIsNA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-openai", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6.3-astra"}, Protocol: "openai"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	check := findCheck(report.Models[0].Checks, "BT1")
	if check == nil || check.Status != StatusNA || !strings.Contains(check.Evidence, "Responses") {
		t.Fatalf("BT1=%+v", check)
	}
}

func TestBuiltinClaudeCodeExecutionFallback(t *testing.T) {
	var calls int
	var versions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("anthropic-beta") != "" {
			t.Fatalf("code_execution 不应强制发送 beta header: %s", r.Header.Get("anthropic-beta"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tools, _ := body["tools"].([]any)
		tool, _ := tools[0].(map[string]any)
		version, _ := tool["type"].(string)
		versions = append(versions, version)
		if tool["name"] != "code_execution" {
			t.Fatalf("tool=%v", tool)
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"tools.0.type: code_execution_20260521 is not supported"}}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"id":"msg_1","model":"claude-opus-5-5","stop_reason":"end_turn",
			"content":[
				{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution"},
				{"type":"bash_code_execution_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"bash_code_execution_result","stdout":"320988850\n","stderr":"","return_code":0}},
				{"type":"text","text":"320988850"}
			],
			"usage":{"input_tokens":10,"output_tokens":20}
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-claude", BaseURL: srv.URL, Protocol: model.ProtocolClaude}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	if len(versions) != 2 || versions[0] != "code_execution_20260521" || versions[1] != "code_execution_20260120" {
		t.Fatalf("versions=%v", versions)
	}
	assertBuiltinChecksPassed(t, report)
	bt2 := findCheck(report.Models[0].Checks, "BT2")
	if bt2 == nil || !strings.Contains(bt2.Evidence, "code_execution_20260120") {
		t.Fatalf("BT2=%+v", bt2)
	}
}

func assertBuiltinChecksPassed(t *testing.T, report *Report) {
	t.Helper()
	if len(report.Models) != 1 {
		t.Fatalf("models=%d", len(report.Models))
	}
	for _, id := range []string{"BT1", "BT2", "BT3", "BT4"} {
		check := findCheck(report.Models[0].Checks, id)
		if check == nil {
			t.Fatalf("缺少检查项 %s: %+v", id, report.Models[0].Checks)
		}
		if check.Status != StatusPass {
			t.Fatalf("%s status=%s evidence=%s", id, check.Status, check.Evidence)
		}
		if check.CaseID == "" {
			t.Fatalf("%s 缺少 caseId", id)
		}
	}
}

func findCheck(checks []CheckReport, id string) *CheckReport {
	for i := range checks {
		if checks[i].ID == id {
			return &checks[i]
		}
	}
	return nil
}

func TestBuiltinExplicitEmptyThinkingLevel(t *testing.T) {
	st, _ := testStore(t)
	raw, _ := json.Marshal(map[string]any{
		"targets":     []map[string]any{{"targetId": "t", "models": []string{"m"}, "protocol": "auto"}},
		"checks":      map[string]any{"builtinTool": true},
		"builtinTool": map[string]any{"thinkingLevel": ""},
	})
	cfgAny, err := New(st).Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgAny.(*Config)
	if cfg.BuiltinTool.ThinkingLevel == nil || builtinThinkingLevel(cfg.BuiltinTool) != "" {
		t.Fatalf("显式空思考等级应保留: %+v", cfg.BuiltinTool.ThinkingLevel)
	}
	if cfg.BuiltinTool.Expected != builtinToolDefaultExpected {
		t.Fatalf("未提供期望结果时应回落默认值: %+v", cfg.BuiltinTool)
	}
}

func TestBuiltinOpenAIIncludeFallbackMarksOutputNA(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"Unknown parameter: include"}}`))
			return
		}
		if _, ok := body["include"]; ok {
			t.Fatalf("重试请求不应再发送 include: %v", body)
		}
		_, _ = w.Write([]byte(`{
			"id":"resp_2","model":"gpt-6.3-astra","status":"completed",
			"output":[
				{"type":"code_interpreter_call","id":"ci_1","code":"print(320988850)","container_id":"cntr_1","status":"completed"},
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"320988850"}]}
			]
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-openai", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6.3-astra"}, Protocol: "openai"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	if bt3 := findCheck(report.Models[0].Checks, "BT3"); bt3 == nil || bt3.Status != StatusNA {
		t.Fatalf("BT3=%+v", bt3)
	}
	for _, id := range []string{"BT1", "BT2", "BT4"} {
		if c := findCheck(report.Models[0].Checks, id); c == nil || c.Status != StatusPass {
			t.Fatalf("%s=%+v", id, c)
		}
	}
}

func TestBuiltinUpstreamFailureIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream overloaded", http.StatusInternalServerError)
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-gemini", BaseURL: srv.URL, Protocol: model.ProtocolGemini}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gemini-3.1-pro-preview"}, Protocol: "gemini"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	m := report.Models[0]
	if m.Verdict != VerdictError {
		t.Fatalf("verdict=%s error=%s checks=%+v", m.Verdict, m.Error, m.Checks)
	}
	if bt1 := findCheck(m.Checks, "BT1"); bt1 == nil || bt1.Status != StatusFail {
		t.Fatalf("BT1=%+v", bt1)
	}
	if bt2 := findCheck(m.Checks, "BT2"); bt2 == nil || bt2.Status != StatusNA {
		t.Fatalf("BT2=%+v", bt2)
	}
}

func TestBuiltinWrongResultIsSuspicious(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"resp_bad","model":"gpt-6.3-astra","status":"completed",
			"output":[
				{"type":"code_interpreter_call","id":"ci_1","code":"print(123)","container_id":"cntr_1","status":"completed","outputs":[{"type":"logs","logs":"123\n"}]},
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"123"}]}
			]
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-openai", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6.3-astra"}, Protocol: "openai"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	m := report.Models[0]
	if m.Verdict != VerdictSuspicious {
		t.Fatalf("verdict=%s checks=%+v", m.Verdict, m.Checks)
	}
}

func TestBuiltinClaudePauseTurnResume(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = w.Write([]byte(`{
				"id":"msg_1","model":"claude-opus-5-5","stop_reason":"pause_turn",
				"container":{"id":"cntr_pause","expires_at":"2026-12-23T00:00:00Z"},
				"content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution","input":{"command":"python3 -c 'print(320988850)'"}}]
			}`))
			return
		}
		if body["container"] != "cntr_pause" {
			t.Fatalf("续传未携带 container: %v", body["container"])
		}
		msgs, _ := body["messages"].([]any)
		if len(msgs) != 2 {
			t.Fatalf("续传 messages 长度=%d: %v", len(msgs), msgs)
		}
		assistant, _ := msgs[1].(map[string]any)
		if assistant["role"] != "assistant" {
			t.Fatalf("续传消息=%v", assistant)
		}
		_, _ = w.Write([]byte(`{
			"id":"msg_2","model":"claude-opus-5-5","stop_reason":"end_turn",
			"content":[
				{"type":"bash_code_execution_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"bash_code_execution_result","stdout":"320988850\n","stderr":"","return_code":0}},
				{"type":"text","text":"320988850"}
			]
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-claude", BaseURL: srv.URL, Protocol: model.ProtocolClaude}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	if calls != 2 {
		t.Fatalf("calls=%d", calls)
	}
	assertBuiltinChecksPassed(t, report)
}

func TestBuiltinClaudeCodeToolRateLimitRetry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{
				"id":"msg_rl","model":"claude-opus-5-5","stop_reason":"end_turn",
				"content":[
					{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution","input":{"command":"python3 -c 'print(320988850)'"}},
					{"type":"bash_code_execution_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"bash_code_execution_tool_result_error","error_code":"too_many_requests"}},
					{"type":"text","text":"320988850"}
				]
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"id":"msg_ok","model":"claude-opus-5-5","stop_reason":"end_turn",
			"content":[
				{"type":"server_tool_use","id":"srvtoolu_2","name":"bash_code_execution","input":{"command":"python3 -c 'print(320988850)'"}},
				{"type":"bash_code_execution_tool_result","tool_use_id":"srvtoolu_2","content":{"type":"bash_code_execution_result","stdout":"320988850\n","stderr":"","return_code":0}},
				{"type":"text","text":"320988850"}
			]
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-claude", BaseURL: srv.URL, Protocol: model.ProtocolClaude}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Retry:   engine.RetryPolicy{BackoffMs: 1, MaxBackoffMs: 5},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("calls=%d, want 2", got)
	}
	assertBuiltinChecksPassed(t, report)
}

func TestBuiltinClaudeCodeToolNonRetryableError(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"msg_bad","model":"claude-opus-5-5","stop_reason":"end_turn",
			"content":[
				{"type":"server_tool_use","id":"srvtoolu_1","name":"bash_code_execution","input":{"command":"bad"}},
				{"type":"bash_code_execution_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"bash_code_execution_tool_result_error","error_code":"invalid_tool_input"}},
				{"type":"text","text":"320988850"}
			]
		}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock-claude", BaseURL: srv.URL, Protocol: model.ProtocolClaude}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModuleWith(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"claude-opus-5-5"}, Protocol: "claude"}},
		Retry:   engine.RetryPolicy{BackoffMs: 1, MaxBackoffMs: 5},
		Checks:  ChecksConfig{BuiltinTool: true},
	})
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls=%d, want 1", got)
	}
	if bt3 := findCheck(report.Models[0].Checks, "BT3"); bt3 == nil || bt3.Status != StatusFail {
		t.Fatalf("BT3=%+v", bt3)
	}
}
