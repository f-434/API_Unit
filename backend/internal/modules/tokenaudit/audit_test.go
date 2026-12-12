package tokenaudit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

// TestManualBaselineDrivesOverhead 验证手工基准被当作可信本地值参与注入判定。
func TestManualBaselineDrivesOverhead(t *testing.T) {
	acc := NewAccumulator()
	acc.Add(0, "p1", model.Item{
		OK: true, PromptTokens: 130, LocalPromptTokens: 100,
		Meta: map[string]any{"promptUsage": true, "localSource": "manual"},
	})
	rep := BuildReport(10, "min", []TargetRef{{
		TargetID: "t1", Label: "目标 1", Model: "gemini-2.5-flash",
		Protocol: "gemini", TokenFamily: "gemini/vt",
	}}, []model.Prompt{{ID: "p1", Name: "审计"}}, acc, true)

	if len(rep.Prompts) != 1 || len(rep.Prompts[0].Cells) != 1 {
		t.Fatalf("报告结构异常: %+v", rep.Prompts)
	}
	cell := rep.Prompts[0].Cells[0]
	if cell.LocalTokens != 100 || cell.LocalSource != "manual" {
		t.Fatalf("本地基准未生效: %+v", cell)
	}
	if cell.OverheadPct != 30 {
		t.Fatalf("偏差 = %v, want 30", cell.OverheadPct)
	}
	if cell.Status != "inflation" || cell.TokenFamily != "gemini/vt" {
		t.Fatalf("判定 = %s, family = %q", cell.Status, cell.TokenFamily)
	}
	if !strings.Contains(strings.Join(cell.Reasons, "；"), "手工基准") {
		t.Fatalf("原因应提到手工基准: %+v", cell.Reasons)
	}
	if rep.Targets[0].TokenFamily != "gemini/vt" {
		t.Fatalf("目标家族 = %q", rep.Targets[0].TokenFamily)
	}
}

// TestRunUsesModelBaselineWithoutCaliber 验证渠道未标注口径时，审计仍然优先
// 采用提示词库中按模型维护的本地基准，而不是直接回退本地分词器。
func TestRunUsesModelBaselineWithoutCaliber(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":    "chatcmpl-1",
			"model": "gpt-5.5",
			"choices": []map[string]any{{
				"index": 0, "message": map[string]any{"role": "assistant", "content": "ok"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 1, "total_tokens": 11},
		})
	}))
	defer server.Close()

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

	target := &model.Target{ID: "t1", Name: "mock", BaseURL: server.URL, Protocol: model.ProtocolOpenAI}
	if err := st.SaveTarget(target, "sk-test"); err != nil {
		t.Fatalf("save target: %v", err)
	}
	content := "hi"
	prompt := &model.Prompt{
		ID: "p1", Name: "hi", Content: content,
		TokenOverrides:     map[string]int{"gpt": 5, "gpt/az/gpt-5.5": 7},
		TokenOverridesHash: model.HashText(content),
	}
	if err := st.SavePrompt(prompt); err != nil {
		t.Fatalf("save prompt: %v", err)
	}

	cfg := &Config{
		Targets:          []TargetSpec{{TargetID: "t1", Model: "gpt-5.5", Protocol: "openai", Tokenizer: "tiktoken"}},
		PromptIDs:        []string{"p1"},
		Repetitions:      1,
		MaxOutputTokens:  16,
		Concurrency:      1,
		TimeoutMs:        5000,
		AnomalyThreshold: 10,
		Baseline:         "min",
		CheckLocal:       true,
	}
	sess := engine.NewSession("r_test", model.KindTokenAudit, st, protocol.NewClient(), tokens.New(dir, true), nil)
	if err := New(st).Run(context.Background(), sess, cfg); err != nil {
		t.Fatalf("run: %v", err)
	}
	rep, ok := sess.GetExtra("auditReport").(*Report)
	if !ok || len(rep.Prompts) != 1 || len(rep.Prompts[0].Cells) != 1 {
		t.Fatalf("报告结构异常: %+v", rep)
	}
	cell := rep.Prompts[0].Cells[0]
	if cell.LocalTokens != 7 || cell.LocalSource != "manual" || cell.LocalBaseline != "gpt/az/gpt-5.5" {
		t.Fatalf("未标注口径时应采用模型级基准 7（gpt/az/gpt-5.5），实际 %+v", cell)
	}
	if cell.Overhead != 3 || cell.OverheadPct != float64(10-7)/7*100 {
		t.Fatalf("偏差计算异常: %+v", cell)
	}

	// 关闭“对比本地分词器”后不应再计算/展示本地基准。
	cfg.CheckLocal = false
	sess2 := engine.NewSession("r_test2", model.KindTokenAudit, st, protocol.NewClient(), tokens.New(dir, true), nil)
	if err := New(st).Run(context.Background(), sess2, cfg); err != nil {
		t.Fatalf("run without local: %v", err)
	}
	rep2 := sess2.GetExtra("auditReport").(*Report)
	cell2 := rep2.Prompts[0].Cells[0]
	if cell2.LocalTokens != 0 || cell2.LocalSource != "" || cell2.OverheadPct != 0 {
		t.Fatalf("关闭本地对比后仍出现本地数据: %+v", cell2)
	}
}

// TestValidateDedupesPromptIDs 验证重复提示词 ID 会被去重，避免重复请求与报告翻倍。
func TestValidateDedupesPromptIDs(t *testing.T) {
	raw, err := json.Marshal(&Config{
		Targets:   []TargetSpec{{TargetID: "t1", Model: "gpt-4o"}},
		PromptIDs: []string{"p1", " p1 ", "", "p2"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	v, err := New(nil).Validate(raw)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	cfg := v.(*Config)
	if len(cfg.PromptIDs) != 2 || cfg.PromptIDs[0] != "p1" || cfg.PromptIDs[1] != "p2" {
		t.Fatalf("PromptIDs 去重结果异常: %+v", cfg.PromptIDs)
	}
}

func TestLocalComparableManual(t *testing.T) {
	if !localComparable("gpt-4o", "manual", "") || !localComparable("gemini-2.5-flash", "manual", "") {
		t.Fatal("手工基准应与任意模型家族可比")
	}
	if localComparable("gemini-2.5-flash", "tiktoken:o200k_base", "") {
		t.Fatal("tiktoken 不应与 Gemini 模型比较")
	}
	// 渠道口径优先于模型名，适配中转站把模型重命名的情况。
	if !localComparable("relay-alias", "gemini-local:gemma3", "gemini/vt") {
		t.Fatal("Gemini 口径应允许 Gemini 分词器比较")
	}
	if localComparable("gemini-2.5-flash", "tiktoken:o200k_base", "gemini/vt") {
		t.Fatal("Gemini 口径不应与 tiktoken 比较")
	}
	if !localComparable("relay-alias", "tiktoken:o200k_base", "gpt/az") {
		t.Fatal("GPT 口径应允许 tiktoken 比较")
	}
}
