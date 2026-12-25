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
	"apiunit/internal/modules/cachehit"
	"apiunit/internal/modules/stress"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

func TestQuickSchemeAndQuickStartFlow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-quick","model":"mock-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`))
	}))
	defer upstream.Close()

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
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 2, MaxBodyBytes: 8 << 20}
	manager := engine.NewManager(st, protocol.NewClient(), tokens.New(dir, true), 2)
	manager.Register(stress.New(st))
	apiSrv := httptest.NewServer(New(cfg, st, manager, tokens.New(dir, true), protocol.NewClient(), box).Router())
	defer apiSrv.Close()

	var schemeResp struct {
		Item model.QuickScheme `json:"item"`
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-schemes", map[string]any{
		"name": "压力快测", "description": "单请求压测",
		"modules": []string{"stress"},
		"moduleConfigs": map[string]any{
			"stress": map[string]any{
				"request": map[string]any{"stream": false, "prompt": "hi", "maxTokens": 16},
				"load":    map[string]any{"mode": "fixed", "totalRequests": 1, "concurrency": 1},
			},
		},
	}, &schemeResp); code != http.StatusCreated {
		t.Fatalf("create scheme HTTP %d", code)
	}
	if schemeResp.Item.ID == "" || len(schemeResp.Item.Modules) != 1 {
		t.Fatalf("scheme=%+v", schemeResp.Item)
	}

	var listResp struct {
		Items []model.QuickScheme `json:"items"`
	}
	if code := doJSON(t, http.MethodGet, apiSrv.URL+"/api/quick-schemes", nil, &listResp); code != http.StatusOK || len(listResp.Items) != 1 {
		t.Fatalf("list schemes HTTP %d items=%d", code, len(listResp.Items))
	}

	var badResp map[string]any
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-start", map[string]any{
		"name": "x", "baseUrl": upstream.URL, "apiKey": "sk-secret-key", "schemeId": "qs_missing",
		"models": []string{"mock-model"},
	}, &badResp); code != http.StatusBadRequest {
		t.Fatalf("missing scheme HTTP %d body=%v", code, badResp)
	}

	var startResp struct {
		BatchID   string `json:"batchId"`
		BatchName string `json:"batchName"`
		Source    string `json:"source"`
		Runs      []struct {
			ID   string        `json:"id"`
			Kind model.RunKind `json:"kind"`
		} `json:"runs"`
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-start", map[string]any{
		"name": "快速批次A", "baseUrl": upstream.URL, "apiKey": "sk-secret-key",
		"tokenFamily": "", "schemeId": schemeResp.Item.ID, "models": []string{"mock-model"},
	}, &startResp); code != http.StatusCreated {
		t.Fatalf("quick start HTTP %d", code)
	}
	if startResp.BatchID == "" || startResp.BatchName != "快速批次A" || len(startResp.Runs) != 1 {
		t.Fatalf("quick start response=%+v", startResp)
	}
	runID := startResp.Runs[0].ID
	var finished *model.Run
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		run, err := st.GetRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == model.StatusCompleted || run.Status == model.StatusFailed {
			finished = run
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if finished == nil || finished.Status != model.StatusCompleted {
		t.Fatalf("quick run did not complete: %+v", finished)
	}
	if finished.Source != "quick_start" || finished.BatchID != startResp.BatchID || finished.BatchName != "快速批次A" {
		t.Fatalf("run metadata=%+v", finished)
	}
	if strings.Contains(finished.Config, "sk-secret-key") || strings.Contains(finished.Config, upstream.URL) {
		t.Fatalf("quick run config leaked URL/key: %s", finished.Config)
	}
	if strings.Contains(finished.Summary, upstream.URL) || strings.Contains(finished.Summary, "sk-secret-key") {
		t.Fatalf("quick summary leaked URL/key: %s", finished.Summary)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	rawItems, _ := json.Marshal(items)
	if strings.Contains(string(rawItems), upstream.URL) || strings.Contains(string(rawItems), "sk-secret-key") {
		t.Fatalf("quick items leaked URL/key: %s", rawItems)
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/runs/"+runID+"/retest", map[string]any{
		"selections": []map[string]any{{"targetId": "any", "model": "mock-model"}},
	}, &badResp); code != http.StatusBadRequest {
		t.Fatalf("quick retest HTTP %d body=%v", code, badResp)
	}
	// 临时上游不写入持久化 targets，完成后从内存移除。
	if targets, err := st.ListTargets(); err != nil || len(targets) != 0 {
		t.Fatalf("transient target persisted: %+v err=%v", targets, err)
	}
	deadline = time.Now().Add(3 * time.Second)
	var names map[string]string
	for time.Now().Before(deadline) {
		names, err = st.TargetNames()
		if err == nil && len(names) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || len(names) != 0 {
		t.Fatalf("transient target not cleaned: names=%v err=%v", names, err)
	}

	// 更新与删除方案。
	var updated struct {
		Item model.QuickScheme `json:"item"`
	}
	if code := doJSON(t, http.MethodPut, apiSrv.URL+"/api/quick-schemes/"+schemeResp.Item.ID, map[string]any{
		"name": "压力快测2", "modules": []string{"stress"},
		"moduleConfigs": map[string]any{"stress": map[string]any{
			"request": map[string]any{"stream": false, "prompt": "hi"},
			"load":    map[string]any{"mode": "fixed", "totalRequests": 1, "concurrency": 1},
		}},
	}, &updated); code != http.StatusOK || updated.Item.Name != "压力快测2" {
		t.Fatalf("update scheme HTTP %d item=%+v", code, updated.Item)
	}
	if code := doJSON(t, http.MethodDelete, apiSrv.URL+"/api/quick-schemes/"+schemeResp.Item.ID, nil, nil); code != http.StatusOK {
		t.Fatalf("delete scheme HTTP %d", code)
	}

	// 高级模式：不指定方案，直接传入测试项目与模块配置。
	var advResp struct {
		BatchID   string `json:"batchId"`
		BatchName string `json:"batchName"`
		Runs      []struct {
			ID   string        `json:"id"`
			Kind model.RunKind `json:"kind"`
		} `json:"runs"`
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-start", map[string]any{
		"name": "高级批次", "baseUrl": upstream.URL, "apiKey": "sk-advanced",
		"models":  []string{"mock-model"},
		"modules": []string{"stress"},
		"moduleConfigs": map[string]any{
			"stress": map[string]any{
				"request": map[string]any{"stream": false, "prompt": "hi"},
				"load":    map[string]any{"mode": "fixed", "totalRequests": 1, "concurrency": 1},
			},
		},
	}, &advResp); code != http.StatusCreated {
		t.Fatalf("advanced quick start HTTP %d", code)
	}
	if advResp.BatchName != "高级批次" || len(advResp.Runs) != 1 {
		t.Fatalf("advanced quick start resp=%+v", advResp)
	}
	deadline = time.Now().Add(8 * time.Second)
	var advRun *model.Run
	for time.Now().Before(deadline) {
		run, err := st.GetRun(advResp.Runs[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == model.StatusCompleted || run.Status == model.StatusFailed {
			advRun = run
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if advRun == nil || advRun.Status != model.StatusCompleted || advRun.Source != "quick_start" {
		t.Fatalf("advanced quick run=%+v", advRun)
	}
	if strings.Contains(advRun.Summary, upstream.URL) || strings.Contains(advRun.Config, "sk-advanced") {
		t.Fatalf("advanced quick run leaked URL/key: %+v", advRun)
	}

	// 尚未执行的 queued 运行也可以被停止。
	queued := &model.Run{ID: model.NewID("r_"), Kind: model.KindStress, Status: model.StatusQueued, Config: "{}"}
	if err := st.CreateRun(queued); err != nil {
		t.Fatal(err)
	}
	var stopResp struct {
		OK bool `json:"ok"`
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/runs/"+queued.ID+"/stop", map[string]any{}, &stopResp); code != http.StatusOK || !stopResp.OK {
		t.Fatalf("stop queued run HTTP %d resp=%+v", code, stopResp)
	}
	stopped, err := st.GetRun(queued.ID)
	if err != nil || stopped.Status != model.StatusStopped {
		t.Fatalf("queued run not stopped: %+v err=%v", stopped, err)
	}
}

func TestQuickStartWithSavedTarget(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-saved","model":"mock-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`))
	}))
	defer upstream.Close()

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
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 2, MaxBodyBytes: 8 << 20}
	manager := engine.NewManager(st, protocol.NewClient(), tokens.New(dir, true), 2)
	manager.Register(stress.New(st))
	apiSrv := httptest.NewServer(New(cfg, st, manager, tokens.New(dir, true), protocol.NewClient(), box).Router())
	defer apiSrv.Close()

	saved := &model.Target{Name: "保存的上游", BaseURL: upstream.URL, Protocol: model.ProtocolOpenAI}
	if err := st.SaveTarget(saved, "sk-saved-key"); err != nil {
		t.Fatal(err)
	}
	var bad map[string]any
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-start", map[string]any{
		"targetId": "t_missing", "models": []string{"mock-model"}, "modules": []string{"stress"},
	}, &bad); code != http.StatusBadRequest {
		t.Fatalf("missing saved target HTTP %d body=%v", code, bad)
	}
	var startResp struct {
		BatchName string `json:"batchName"`
		Runs      []struct {
			ID   string        `json:"id"`
			Kind model.RunKind `json:"kind"`
		} `json:"runs"`
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-start", map[string]any{
		"targetId": saved.ID,
		"models":   []string{"mock-model"},
		"modules":  []string{"stress"},
		"moduleConfigs": map[string]any{
			"stress": map[string]any{
				"request": map[string]any{"stream": false, "prompt": "hi", "maxTokens": 16},
				"load":    map[string]any{"mode": "fixed", "totalRequests": 1, "concurrency": 1},
			},
		},
	}, &startResp); code != http.StatusCreated {
		t.Fatalf("quick start with saved target HTTP %d body=%v", code, startResp)
	}
	if len(startResp.Runs) != 1 || !strings.Contains(startResp.BatchName, saved.Name) {
		t.Fatalf("quick start saved target resp=%+v", startResp)
	}
	if _, err := st.GetTarget(saved.ID, false); err != nil {
		t.Fatalf("saved target should remain after quick batch: %v", err)
	}
	var finished *model.Run
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		run, err := st.GetRun(startResp.Runs[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == model.StatusCompleted || run.Status == model.StatusFailed {
			finished = run
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if finished == nil || finished.Status != model.StatusCompleted {
		t.Fatalf("saved target quick run did not complete: %+v", finished)
	}
	if strings.Contains(finished.Config, "sk-saved-key") || !strings.Contains(finished.Config, saved.ID) {
		t.Fatalf("saved target quick run config unexpected: %s", finished.Config)
	}
}

func TestQuickStartBatchStartsConcurrently(t *testing.T) {
	var arrived int32
	var timedOut int32
	both := make(chan struct{})
	var once atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&arrived, 1)
		if n >= 2 && once.CompareAndSwap(false, true) {
			close(both)
		}
		if n == 1 {
			select {
			case <-both:
			case <-time.After(1200 * time.Millisecond):
				atomic.StoreInt32(&timedOut, 1)
			}
		} else {
			<-both
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-batch","model":"mock-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`))
	}))
	defer upstream.Close()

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
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 1, MaxBodyBytes: 8 << 20}
	manager := engine.NewManager(st, protocol.NewClient(), tokens.New(dir, true), 1)
	manager.Register(stress.New(st))
	manager.Register(cachehit.New(st))
	apiSrv := httptest.NewServer(New(cfg, st, manager, tokens.New(dir, true), protocol.NewClient(), box).Router())
	defer apiSrv.Close()

	var startResp struct {
		BatchName string `json:"batchName"`
		Runs      []struct {
			ID   string        `json:"id"`
			Kind model.RunKind `json:"kind"`
		} `json:"runs"`
	}
	if code := doJSON(t, http.MethodPost, apiSrv.URL+"/api/quick-start", map[string]any{
		"baseUrl": upstream.URL, "apiKey": "sk-batch",
		"models":  []string{"mock-model"},
		"modules": []string{"stress", "cache_hit"},
		"moduleConfigs": map[string]any{
			"stress": map[string]any{
				"request": map[string]any{"stream": false, "prompt": "hi", "maxTokens": 16},
				"load":    map[string]any{"mode": "fixed", "totalRequests": 1, "concurrency": 1},
			},
			"cache_hit": map[string]any{
				"apiStyle": "chat", "count": 1, "concurrency": 1, "warmup": false,
				"userPrompt": "hi", "maxOutputTokens": 16,
			},
		},
	}, &startResp); code != http.StatusCreated {
		t.Fatalf("quick start HTTP %d body=%+v", code, startResp)
	}
	if len(startResp.Runs) != 2 {
		t.Fatalf("runs = %+v", startResp.Runs)
	}
	if !strings.HasPrefix(startResp.BatchName, "快速测试 · ") {
		t.Fatalf("batch name = %q", startResp.BatchName)
	}
	deadline := time.Now().Add(10 * time.Second)
	batchNames := map[string]bool{}
	for _, r := range startResp.Runs {
		for time.Now().Before(deadline) {
			run, err := st.GetRun(r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if run.Status == model.StatusCompleted || run.Status == model.StatusFailed {
				if run.Status != model.StatusCompleted {
					t.Fatalf("run %s status=%s error=%s", run.ID, run.Status, run.Error)
				}
				batchNames[run.BatchName] = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if len(batchNames) != 1 || !batchNames[startResp.BatchName] {
		t.Fatalf("same batch should share one name: %v", batchNames)
	}
	if atomic.LoadInt32(&timedOut) != 0 {
		t.Fatal("同一批次的测试应当同时启动，而不是等待前一个结束")
	}
}
