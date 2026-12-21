package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"apiunit/internal/model"
	"apiunit/internal/protocol"
)

func TestExecAllowEmptyWithUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-empty", "model": "gpt-4o",
			"choices": []map[string]any{{
				"index": 0, "message": map[string]any{"role": "assistant", "content": ""},
				"finish_reason": "length",
			}},
			"usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 1, "total_tokens": 13},
		})
	}))
	defer srv.Close()

	sess := NewSession("r_test", model.KindTokenAudit, nil, protocol.NewClient(), nil, nil)
	req := ExecRequest{
		Target: protocol.TargetInfo{
			ID: "t_test", Name: "test", BaseURL: srv.URL, APIKey: "k",
			Protocol: model.ProtocolOpenAI,
		},
		Model: "gpt-4o", Protocol: model.ProtocolOpenAI,
		Messages:  []protocol.ChatMessage{{Role: "user", Content: "hello"}},
		MaxTokens: 1, Timeout: 5 * time.Second,
	}
	it, ok := sess.Exec(context.Background(), req)
	if !ok {
		t.Fatal("请求不应被取消")
	}
	if it.OK || it.ErrorType != "empty" {
		t.Fatalf("默认应保持空内容失败: %+v", it)
	}

	req.AllowEmptyWithUsage = true
	it, ok = sess.Exec(context.Background(), req)
	if !ok || !it.OK {
		t.Fatalf("允许空正文时 2xx + prompt usage 应成功: ok=%v item=%+v", ok, it)
	}
	if it.PromptTokens != 12 || it.Meta["promptUsage"] != true || it.Meta["emptyCompletionAllowed"] != true {
		t.Fatalf("应为空正文响应保留 usage 标记: %+v", it)
	}

	// 缺少 prompt usage 或安全拦截时不能放行。
	if allowEmptyOutcomeWithUsage(&protocol.Outcome{Status: 200, ErrorCode: "empty"}, true) {
		t.Fatal("无 prompt usage 不应放行")
	}
	if allowEmptyOutcomeWithUsage(&protocol.Outcome{Status: 200, ErrorCode: "blocked", Usage: protocol.Usage{Prompt: 12, PromptKnown: true}}, true) {
		t.Fatal("blocked 不应放行")
	}
}
