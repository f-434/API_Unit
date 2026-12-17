package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/modules/authenticity"
	"apiunit/internal/modules/claudesignature"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

func TestSchedulesAPIAndEmailSettings(t *testing.T) {
	dir := t.TempDir()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "apiunit.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	target := &model.Target{Name: "mock", BaseURL: "https://example.com", Protocol: model.ProtocolOpenAI}
	if err := st.SaveTarget(target, "sk-test"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 1, MaxBodyBytes: 8 << 20}
	manager := engine.NewManager(st, nil, nil, 1)
	manager.Register(authenticity.New(st))
	manager.Register(claudesignature.New(st))
	ts := httptest.NewServer(New(cfg, st, manager, tokens.New(dir, true), protocol.NewClient(), box).Router())
	defer ts.Close()

	var created struct {
		Item model.ScheduledTask `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/schedules", map[string]any{
		"name":        "每日巡检",
		"schedule":    "0 9 * * *",
		"targets":     []any{map[string]any{"targetId": target.ID, "models": []string{"gpt-4o-test"}}},
		"modules":     []string{"authenticity"},
		"notifyEmail": true,
	}, &created); code != http.StatusCreated {
		t.Fatalf("create schedule HTTP %d", code)
	}
	if created.Item.ID == "" || created.Item.Enabled || len(created.Item.Targets) != 1 {
		t.Fatalf("created = %+v", created.Item)
	}
	if created.Item.Targets[0].TargetName != "mock" {
		t.Fatalf("target name not enriched: %+v", created.Item.Targets)
	}

	if code := doJSON(t, http.MethodPost, ts.URL+"/api/schedules/"+created.Item.ID+"/start", map[string]any{}, &created); code != http.StatusOK {
		t.Fatalf("start schedule HTTP %d", code)
	}
	if !created.Item.Enabled || created.Item.NextRunAt <= 0 {
		t.Fatalf("started task = %+v", created.Item)
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/schedules/"+created.Item.ID+"/stop", map[string]any{}, &created); code != http.StatusOK {
		t.Fatalf("stop schedule HTTP %d", code)
	}
	if created.Item.Enabled || created.Item.NextRunAt != 0 {
		t.Fatalf("stopped task = %+v", created.Item)
	}

	if code := doJSON(t, http.MethodPut, ts.URL+"/api/schedules/"+created.Item.ID, map[string]any{
		"name":        "每日巡检-改",
		"schedule":    "0 10 * * *",
		"targets":     []any{map[string]any{"targetId": target.ID, "models": []string{"gpt-4o-test", "gpt-4o-mini"}}},
		"modules":     []string{"authenticity", "claude_signature"},
		"notifyEmail": false,
	}, &created); code != http.StatusOK {
		t.Fatalf("update schedule HTTP %d", code)
	}
	if created.Item.Name != "每日巡检-改" || len(created.Item.Targets[0].Models) != 2 || created.Item.NotifyEmail {
		t.Fatalf("updated = %+v", created.Item)
	}

	if code := doJSON(t, http.MethodPost, ts.URL+"/api/schedules", map[string]any{
		"name": "bad", "schedule": "not cron",
		"targets": []any{map[string]any{"targetId": target.ID, "models": []string{"m"}}},
		"modules": []string{"authenticity"},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("invalid cron HTTP %d", code)
	}
	// 模块配置非法时保存阶段就应拒绝，而不是等定时触发才失败。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/schedules", map[string]any{
		"name": "invalid-module-config", "schedule": "0 9 * * *",
		"targets": []any{map[string]any{"targetId": target.ID, "models": []string{"gpt-4o-test"}}},
		"modules": []string{"authenticity"},
		"moduleConfigs": map[string]any{"authenticity": map[string]any{"checks": map[string]any{
			"fingerprint": false, "source": false, "capability": false, "identity": false,
			"consistency": false, "signature": false, "tokenizer": false,
			"intelligence": false, "advisor": false,
		}}},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("invalid module config HTTP %d", code)
	}

	// 邮件密码只加密保存，接口只返回是否已配置。
	var emailRes struct {
		Settings struct {
			HasPassword bool   `json:"hasPassword"`
			Password    string `json:"password"`
		} `json:"settings"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/email/config", map[string]any{
		"enabled": false, "host": "smtp.example.com", "port": 465, "security": "ssl",
		"username": "u", "password": "secret-token", "from": "a@example.com", "to": []string{"b@example.com"},
	}, &emailRes); code != http.StatusOK {
		t.Fatalf("save email HTTP %d", code)
	}
	if !emailRes.Settings.HasPassword || emailRes.Settings.Password != "" {
		t.Fatalf("email response leaked password: %+v", emailRes.Settings)
	}
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/email/config", nil, &emailRes); code != http.StatusOK || !emailRes.Settings.HasPassword {
		t.Fatalf("get email HTTP %d settings=%+v", code, emailRes.Settings)
	}
	// 留空密码保存时应保留原密码。
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/email/config", map[string]any{
		"enabled": false, "host": "smtp.example.com", "port": 465, "security": "ssl",
		"username": "u", "password": "", "from": "a@example.com", "to": []string{"b@example.com"},
	}, &emailRes); code != http.StatusOK || !emailRes.Settings.HasPassword {
		t.Fatalf("keep password failed HTTP %d settings=%+v", code, emailRes.Settings)
	}

	if code := doJSON(t, http.MethodDelete, ts.URL+"/api/schedules/"+created.Item.ID, nil, nil); code != http.StatusOK {
		t.Fatalf("delete schedule HTTP %d", code)
	}
}
