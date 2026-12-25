package scheduler

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/modules/authenticity"
	"apiunit/internal/modules/cachehit"
	"apiunit/internal/modules/claudesignature"
	"apiunit/internal/modules/imagedetection"
	"apiunit/internal/modules/injection"
	"apiunit/internal/modules/stress"
	"apiunit/internal/modules/tokenaudit"
	"apiunit/internal/requestdiff"
	"apiunit/internal/secret"
	"apiunit/internal/store"
)

func TestParseCronNext(t *testing.T) {
	c, err := ParseCron("0 9 * * *")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 17, 8, 59, 0, 0, time.Local)
	next := c.Next(base)
	if next.Hour() != 9 || next.Minute() != 0 || next.Day() != 17 {
		t.Fatalf("next 0 9 * * * = %v", next)
	}
	if _, err := ParseCron("0 25 * * *"); err == nil {
		t.Fatal("invalid hour must be rejected")
	}
	if _, err := ParseCron("* * *"); err == nil {
		t.Fatal("invalid field count must be rejected")
	}
	step, err := ParseCron("*/15 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	if got := step.Next(time.Date(2026, 12, 17, 10, 7, 0, 0, time.Local)).Minute(); got != 15 {
		t.Fatalf("step next minute = %d, want 15", got)
	}
	startStep, err := ParseCron("5/15 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{5, 20, 35, 50} {
		if startStep.minutes&(1<<uint(want)) == 0 {
			t.Fatalf("5/15 missing minute %d", want)
		}
	}
	if got := startStep.Next(time.Date(2026, 12, 17, 10, 6, 0, 0, time.Local)).Minute(); got != 20 {
		t.Fatalf("5/15 next minute = %d, want 20", got)
	}
	weekly, err := ParseCron("0 9 * * 1")
	if err != nil {
		t.Fatal(err)
	}
	mon := weekly.Next(time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)) // 2026-12-17 是周四
	if mon.Weekday() != time.Monday || mon.Hour() != 9 {
		t.Fatalf("weekly next = %v", mon)
	}
}

func testSchedulerStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	target := &model.Target{Name: "mock", BaseURL: "http://127.0.0.1:1", Protocol: model.ProtocolOpenAI}
	if err := st.SaveTarget(target, "sk-test"); err != nil {
		t.Fatal(err)
	}
	return st, target.ID
}

func TestBuildRunConfigsValidate(t *testing.T) {
	st, targetID := testSchedulerStore(t)
	if err := st.SavePrompt(&model.Prompt{Name: "p", Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAttack(&model.Attack{Name: "a", Category: "override", Severity: "high", Prompt: "hi", Checks: []model.Check{{Kind: "contains", Value: "x"}}}); err != nil {
		t.Fatal(err)
	}
	imgDir := t.TempDir()
	modules := map[model.RunKind]engine.Module{
		model.KindStress:          stress.New(st),
		model.KindCacheHit:        cachehit.New(st),
		model.KindTokenAudit:      tokenaudit.New(st),
		model.KindRequestDiff:     requestdiff.New(st),
		model.KindInjection:       injection.New(st, nil),
		model.KindAuthenticity:    authenticity.New(st),
		model.KindImageDetection:  imagedetection.New(st, imgDir),
		model.KindClaudeSignature: claudesignature.New(st),
	}
	manager := engine.NewManager(st, nil, nil, 1)
	for _, mod := range modules {
		manager.Register(mod)
	}
	target := model.ScheduleTaskTarget{TargetID: targetID, Models: []string{"gpt-4o-test"}}
	for kind, mod := range modules {
		raw, err := BuildRunConfig(st, manager, kind, target, nil)
		if err != nil {
			t.Fatalf("%s build config: %v", kind, err)
		}
		if _, err := mod.Validate(raw); err != nil {
			t.Fatalf("%s validate: %v\nconfig=%s", kind, err, string(raw))
		}
	}
	// 模块参数覆盖会深度合并到默认配置，未覆盖字段保持默认值。
	merged, err := BuildRunConfig(st, manager, model.KindStress, target, map[string]any{
		"request": map[string]any{"prompt": "自定义提示词", "maxTokens": float64(123)},
		"load":    map[string]any{"totalRequests": float64(9)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(merged, &cfg); err != nil {
		t.Fatal(err)
	}
	req := cfg["request"].(map[string]any)
	load := cfg["load"].(map[string]any)
	if req["prompt"] != "自定义提示词" || req["maxTokens"] != float64(123) || load["totalRequests"] != float64(9) || load["concurrency"] != float64(2) {
		t.Fatalf("merged config = %v", cfg)
	}
	// 嵌套字段名为 targetId 时也必须允许覆盖（顶层 targetId 仍然忽略）。
	nested, err := BuildRunConfig(st, manager, model.KindInjection, target, map[string]any{
		"judge": map[string]any{"mode": "llm", "targetId": "t_judge", "model": "judge-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var inj struct {
		Judge struct {
			Mode     string `json:"mode"`
			TargetID string `json:"targetId"`
			Model    string `json:"model"`
		} `json:"judge"`
	}
	if err := json.Unmarshal(nested, &inj); err != nil {
		t.Fatal(err)
	}
	if inj.Judge.TargetID != "t_judge" || inj.Judge.Mode != "llm" || inj.Judge.Model != "judge-model" {
		t.Fatalf("nested judge override lost: %s", nested)
	}
}

func TestBuildRunConfigTargetOptions(t *testing.T) {
	st, targetID := testSchedulerStore(t)
	manager := engine.NewManager(st, nil, nil, 1)
	authMod := authenticity.New(st)
	imgMod := imagedetection.New(st, t.TempDir())
	sigMod := claudesignature.New(st)
	manager.Register(authMod)
	manager.Register(imgMod)
	manager.Register(sigMod)
	target := model.ScheduleTaskTarget{TargetID: targetID, Models: []string{"claude-opus-4-6"}}

	// Claude 签名核验：认证方式覆盖到目标上。
	raw, err := BuildRunConfig(st, manager, model.KindClaudeSignature, target, map[string]any{
		"targetOptions": map[string]any{"authMode": "bearer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var sig struct {
		Targets []struct {
			AuthMode string `json:"authMode"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(raw, &sig); err != nil {
		t.Fatal(err)
	}
	if len(sig.Targets) != 1 || sig.Targets[0].AuthMode != "bearer" {
		t.Fatalf("claude signature targetOptions lost: %s", raw)
	}
	if _, err := sigMod.Validate(raw); err != nil {
		t.Fatalf("claude signature validate: %v", err)
	}

	// 模型真实性：协议、探针接口与认证方式覆盖到目标上。
	raw, err = BuildRunConfig(st, manager, model.KindAuthenticity, target, map[string]any{
		"targetOptions": map[string]any{"protocol": "claude", "authMode": "bearer", "apiStyle": "responses"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var auth struct {
		Targets []struct {
			Protocol string `json:"protocol"`
			AuthMode string `json:"authMode"`
			APIStyle string `json:"apiStyle"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(raw, &auth); err != nil {
		t.Fatal(err)
	}
	if len(auth.Targets) != 1 || auth.Targets[0].Protocol != "claude" ||
		auth.Targets[0].AuthMode != "bearer" || auth.Targets[0].APIStyle != "responses" {
		t.Fatalf("authenticity targetOptions lost: %s", raw)
	}
	if _, err := authMod.Validate(raw); err != nil {
		t.Fatalf("authenticity validate: %v", err)
	}

	// 生图检测：模型类型与尺寸覆盖到每个模型上。
	raw, err = BuildRunConfig(st, manager, model.KindImageDetection, target, map[string]any{
		"targetOptions": map[string]any{"protocol": "auto", "modelKind": "chat", "size": "2048x2048"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var img struct {
		Targets []struct {
			Protocol string `json:"protocol"`
			Models   []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
				Size string `json:"size"`
			} `json:"models"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(raw, &img); err != nil {
		t.Fatal(err)
	}
	if len(img.Targets) != 1 || img.Targets[0].Protocol != "auto" || len(img.Targets[0].Models) != 1 ||
		img.Targets[0].Models[0].Kind != "chat" || img.Targets[0].Models[0].Size != "2048x2048" {
		t.Fatalf("image detection targetOptions lost: %s", raw)
	}
	if _, err := imgMod.Validate(raw); err != nil {
		t.Fatalf("image detection validate: %v", err)
	}
}

func TestEmailConfigAndMessage(t *testing.T) {
	cfg := DefaultEmailConfig()
	cfg.Host = "smtp.example.com"
	cfg.From = "API Unit <noreply@example.com>"
	cfg.To = []string{"a@example.com", "b@example.com", "a@example.com"}
	cfg.SiteURL = "https://apiunit.example.com/?env=prod#frag"
	if err := normalizeEmailConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.To) != 2 {
		t.Fatalf("to dedupe = %v", cfg.To)
	}
	if cfg.SiteURL != "https://apiunit.example.com" {
		t.Fatalf("site url normalized = %q", cfg.SiteURL)
	}
	if err := normalizeEmailConfig(&EmailConfig{Host: "smtp.example.com", From: "bad\r\n", To: []string{"a@example.com"}}); err == nil {
		t.Fatal("invalid from must be rejected")
	}
	msg := string(buildEmailMessage(cfg, "noreply@example.com", "测试主题", "<p>hello</p>", "hello"))
	for _, want := range []string{"Subject:", "multipart/alternative", "text/plain", "text/html"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message missing %q", want)
		}
	}
}

func TestBuildTaskEmailAndBrief(t *testing.T) {
	task := model.ScheduledTask{
		Name:    "巡检<test>",
		Modules: []model.RunKind{model.KindClaudeSignature},
		Targets: []model.ScheduleTaskTarget{{TargetID: "t1", TargetName: "上游A", Models: []string{"claude-sonnet-5"}}},
	}
	results := []model.ScheduleRunResult{{
		Kind: model.KindClaudeSignature, Title: "signature 签名核验", RunID: "r1",
		TargetID: "t1", TargetName: "上游A", Models: []string{"claude-sonnet-5"},
		Status: "completed", Brief: "通过 2，可疑 0；时间戳：有 2，当前 2",
	}}
	subject, htmlBody, textBody := BuildTaskEmail(task, results, time.Now(), "https://apiunit.example.com", nil)
	if !strings.Contains(subject, "巡检<test>") || !strings.Contains(subject, "完成") {
		t.Fatalf("subject=%q", subject)
	}
	if strings.Contains(htmlBody, "<test>") || !strings.Contains(htmlBody, "&lt;test&gt;") {
		t.Fatalf("html not escaped: %s", htmlBody)
	}
	if !strings.Contains(textBody, "上游A") || !strings.Contains(htmlBody, "时间戳：有 2") {
		t.Fatalf("email body missing brief: %s", textBody)
	}
	if !strings.Contains(htmlBody, "https://apiunit.example.com/runs/r1") || !strings.Contains(htmlBody, "查看报告") {
		t.Fatalf("email missing report link: %s", htmlBody)
	}
	if !strings.Contains(textBody, "https://apiunit.example.com/runs/r1") {
		t.Fatalf("text email missing report link: %s", textBody)
	}
	brief := BuildBrief(model.KindClaudeSignature, model.RunSummary{
		Total: 2, Success: 2, SuccessRate: 100, ElapsedMs: 1500,
		Data: map[string]any{"summary": map[string]any{
			"passed": float64(2), "withTimestamp": float64(2), "timestampCurrent": float64(2),
		}},
	})
	if !strings.Contains(brief, "通过 2") || !strings.Contains(brief, "当前 2") {
		t.Fatalf("brief=%q", brief)
	}
	cacheBrief := BuildBrief(model.KindCacheHit, model.RunSummary{
		Total: 3, Success: 3,
		Data: map[string]any{"summary": map[string]any{"hitRate": float64(100), "cacheRate": float64(80)}},
	})
	if strings.Contains(cacheBrief, "10000") || !strings.Contains(cacheBrief, "命中率 100.0%") {
		t.Fatalf("cache brief=%q", cacheBrief)
	}
	if imagedetection.InferImageModelKind("gemini-2.5-flash-image") != "gemini" || imagedetection.InferImageModelKind("dall-e-3") != "images" {
		t.Fatal("image model kind inference mismatch")
	}
	if got := scheduleOverallStatus([]model.ScheduleRunResult{{Status: string(model.StatusStopped)}}); got != "stopped" {
		t.Fatalf("stopped overall status = %q", got)
	}
	if statusLabel("stopped") != "已停止" {
		t.Fatalf("stopped label = %q", statusLabel("stopped"))
	}
}

func TestServiceTickRunsDueTask(t *testing.T) {
	st, targetID := testSchedulerStore(t)
	manager := engine.NewManager(st, nil, nil, 2)
	svc := New(st, manager)
	task := &model.ScheduledTask{
		Name: "test", Schedule: "* * * * *", Enabled: true,
		NotifyEmail: false,
		Targets:     []model.ScheduleTaskTarget{{TargetID: targetID, Models: []string{"gpt-4o-test"}}},
		Modules:     []model.RunKind{model.KindTokenAudit},
		NextRunAt:   time.Now().Add(-time.Second).UnixMilli(),
	}
	if err := st.CreateScheduledTask(task); err != nil {
		t.Fatal(err)
	}
	svc.Tick(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := st.GetScheduledTask(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.LastStatus == "failed" {
			if len(got.LastResults) != 1 || !strings.Contains(got.LastResults[0].Error, "提示词库为空") {
				t.Fatalf("last results = %+v", got.LastResults)
			}
			if got.LastRunAt == 0 || got.NextRunAt <= time.Now().UnixMilli() {
				t.Fatalf("schedule state not advanced: %+v", got)
			}
			if got.EmailStatus != "skipped" {
				t.Fatalf("email status = %q, want skipped", got.EmailStatus)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("scheduled task did not finish")
}

func TestServiceRunNowDisabledTask(t *testing.T) {
	st, targetID := testSchedulerStore(t)
	manager := engine.NewManager(st, nil, nil, 2)
	svc := New(st, manager)
	task := &model.ScheduledTask{
		Name: "manual", Schedule: "0 9 * * *", Enabled: false,
		NotifyEmail: false,
		Targets:     []model.ScheduleTaskTarget{{TargetID: targetID, Models: []string{"gpt-4o-test"}}},
		Modules:     []model.RunKind{model.KindTokenAudit},
	}
	if err := st.CreateScheduledTask(task); err != nil {
		t.Fatal(err)
	}
	if err := svc.RunNow(task.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := st.GetScheduledTask(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.LastStatus == "failed" {
			if got.LastRunAt == 0 || got.NextRunAt != 0 || got.EmailStatus != "skipped" {
				t.Fatalf("manual run state = %+v", got)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("manual run did not finish")
}
