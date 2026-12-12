package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

// TestTargetTestDoesNotLeakSavedKey 验证测试连接不会把已保存的 Key 发往另一个地址。
func TestTargetTestDoesNotLeakSavedKey(t *testing.T) {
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
	ts := httptest.NewServer(New(cfg, st, engine.NewManager(st, nil, nil, 1), tokens.New(dir, true), protocol.NewClient(), box).Router())
	defer ts.Close()

	var created struct {
		Item model.Target `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "saved", "baseUrl": "https://example.com", "protocol": "openai", "apiKey": "sk-secret",
	}, &created); code != http.StatusCreated {
		t.Fatalf("create target HTTP %d", code)
	}

	var hits int32
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer attacker.Close()

	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets/test", map[string]any{
		"targetId": created.Item.ID, "baseUrl": attacker.URL, "protocol": "openai",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("更换测试地址应返回 400，得到 %d", code)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("已保存的 Key 被发往了其他地址（收到 %d 次请求）", got)
	}

	// 地址不变但模型列表接口被换成绝对 URL 时也不能复用 Key。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets/test", map[string]any{
		"targetId": created.Item.ID, "baseUrl": "https://example.com",
		"modelsPath": attacker.URL + "/models", "protocol": "openai",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("更换 modelsPath 应返回 400，得到 %d", code)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("已保存的 Key 被 modelsPath 发往了其他地址（收到 %d 次请求）", got)
	}

	// 编辑时更换 Base URL 也必须重新输入 Key，避免把旧密钥带到新地址。
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/targets/"+created.Item.ID, map[string]any{
		"name": "saved", "baseUrl": "https://other.example.com", "protocol": "openai",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("更换 Base URL 且未输入 Key 应返回 400，得到 %d", code)
	}
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/targets/"+created.Item.ID, map[string]any{
		"name": "saved", "baseUrl": "https://example.com", "protocol": "openai",
		"modelsPath": attacker.URL + "/models",
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("更换 modelsPath 且未输入 Key 应返回 400，得到 %d", code)
	}
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/targets/"+created.Item.ID, map[string]any{
		"name": "saved", "baseUrl": "https://other.example.com", "protocol": "openai", "apiKey": "sk-new",
	}, nil); code != http.StatusOK {
		t.Fatalf("更换 Base URL 并提供新 Key 应返回 200，得到 %d", code)
	}

	// 本身没有保存密钥的渠道更换地址时不应被强制要求输入 Key。
	var noKey struct {
		Item model.Target `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/targets", map[string]any{
		"name": "no-key", "baseUrl": "https://example.com", "protocol": "openai",
	}, &noKey); code != http.StatusCreated {
		t.Fatalf("create no-key target HTTP %d", code)
	}
	if code := doJSON(t, http.MethodPut, ts.URL+"/api/targets/"+noKey.Item.ID, map[string]any{
		"name": "no-key", "baseUrl": "https://other.example.com", "protocol": "openai",
	}, nil); code != http.StatusOK {
		t.Fatalf("无密钥渠道更换地址应返回 200，得到 %d", code)
	}
}
