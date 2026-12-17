package authenticity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/store"
)

func TestIntelMathTaskBankValid(t *testing.T) {
	if len(intelMathTaskBank) < 5 {
		t.Fatalf("task bank too small: %d", len(intelMathTaskBank))
	}
	wantAnswers := map[string]int{
		"count_3_5_9":         100,
		"count_4_6_2":         209,
		"four_digit_div12":    228,
		"seating_constraints": 2640,
		"divisor_sum_12":      218176,
		"strings_no_adjacent": 492,
		"binary_101":          732,
	}
	seen := map[string]bool{}
	for _, task := range intelMathTaskBank {
		if task.ID == "" || task.Name == "" || task.Prompt == "" {
			t.Fatalf("incomplete task: %+v", task)
		}
		if seen[task.ID] {
			t.Fatalf("duplicate task id: %s", task.ID)
		}
		seen[task.ID] = true
		if want, ok := wantAnswers[task.ID]; !ok || task.Answer != want {
			t.Fatalf("task %s answer=%d, want %d", task.ID, task.Answer, want)
		}
	}
}

func TestParseIntelMathAnswer(t *testing.T) {
	cases := []struct {
		text   string
		value  int
		found  bool
		strict bool
	}{
		{"100", 100, true, true},
		{" 100\n", 100, true, true},
		{"**100**", 100, true, true},
		{"218,176", 218176, true, true},
		{"100.0", 100, true, true},
		{"```text\n100\n```", 100, true, true},
		{"The answer is 100.", 100, true, false},
		{"The answer is 100, since 100 mod 7 leaves 2.", 100, true, false},
		{"First 50, then double it.\n100", 100, true, false},
		{"50 + 50 = 100", 100, true, false},
		{"\\boxed{100}", 100, true, false},
		{"no integer here", 0, false, false},
		{"", 0, false, false},
	}
	for _, tc := range cases {
		got, found, strict := parseIntelMathAnswer(tc.text)
		if got != tc.value || found != tc.found || strict != tc.strict {
			t.Fatalf("parse(%q) = (%d,%t,%t), want (%d,%t,%t)", tc.text, got, found, strict, tc.value, tc.found, tc.strict)
		}
	}
}

func TestValidateIntelligenceModesAndMathTasks(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)

	base := func(intel IntelligenceConfig) Config {
		return Config{
			Targets:      []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}}},
			Checks:       ChecksConfig{Intelligence: true},
			Intelligence: intel,
		}
	}

	raw, _ := json.Marshal(base(IntelligenceConfig{}))
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := validated.(*Config)
	if len(cfg.Intelligence.Modes) != 1 || cfg.Intelligence.Modes[0] != intelModeSVG {
		t.Fatalf("default modes=%v, want [svg]", cfg.Intelligence.Modes)
	}

	raw, _ = json.Marshal(base(IntelligenceConfig{Modes: []string{"math"}, MathTasks: []string{"binary_101", "binary_101"}}))
	validated, err = mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg = validated.(*Config)
	if len(cfg.Intelligence.Modes) != 1 || cfg.Intelligence.Modes[0] != intelModeMath {
		t.Fatalf("modes=%v", cfg.Intelligence.Modes)
	}
	if len(cfg.Intelligence.MathTasks) != 1 || cfg.Intelligence.MathTasks[0] != "binary_101" {
		t.Fatalf("mathTasks=%v", cfg.Intelligence.MathTasks)
	}

	raw, _ = json.Marshal(base(IntelligenceConfig{Modes: []string{"math", "svg", "math"}}))
	validated, err = mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg = validated.(*Config)
	if len(cfg.Intelligence.Modes) != 2 || cfg.Intelligence.Modes[0] != intelModeSVG || cfg.Intelligence.Modes[1] != intelModeMath {
		t.Fatalf("modes order=%v", cfg.Intelligence.Modes)
	}
	if len(cfg.Intelligence.MathTasks) != 1 || cfg.Intelligence.MathTasks[0] != intelMathTaskBank[0].ID {
		t.Fatalf("default mathTasks=%v", cfg.Intelligence.MathTasks)
	}

	raw, _ = json.Marshal(base(IntelligenceConfig{Modes: []string{"unknown"}}))
	if _, err := mod.Validate(raw); err == nil {
		t.Fatal("unknown mode must be rejected")
	}
	raw, _ = json.Marshal(base(IntelligenceConfig{Modes: []string{"math"}, MathTasks: []string{"not-exist"}}))
	if _, err := mod.Validate(raw); err == nil {
		t.Fatal("unknown math task must be rejected")
	}
}

func TestIntelligenceMathRun(t *testing.T) {
	const modelName = "gpt-4o-test"
	var sawMathSystem, sawTemperatureZero bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		content := m2Map(msgs)["content"]
		userText, _ := content.(string)
		if sys, ok := msgs[0].(map[string]any); ok && strings.Contains(getString(sys, "content"), "Output ONLY the final integer") {
			sawMathSystem = true
		}
		if temp, ok := body["temperature"].(float64); ok && temp == 0 {
			sawTemperatureZero = true
		}
		answer := "100"
		if strings.Contains(userText, "1 to 2000") {
			// 第二题故意夹带说明文字，验证宽松提取仍能判对。
			answer = "The answer is 209."
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-math", "model": modelName,
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": answer},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 5, "total_tokens": 25},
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
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "openai"}},
		Checks:  ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{
			Modes:       []string{intelModeMath},
			MathTasks:   []string{"count_3_5_9", "count_4_6_2"},
			MaxTokens:   2048,
			Temperature: floatPtr(0.7),
		},
	})
	if !sawMathSystem || !sawTemperatureZero {
		t.Fatalf("math system/temperature not applied: system=%t temp0=%t", sawMathSystem, sawTemperatureZero)
	}
	it2 := checkByID(report.Models[0].Checks, "IT2")
	if it2 == nil || it2.Status != StatusPass || !strings.Contains(it2.Evidence, "2/2 题正确") {
		t.Fatalf("IT2=%+v", it2)
	}
	if it1 := checkByID(report.Models[0].Checks, "IT1"); it1 != nil {
		t.Fatalf("math-only run must not add IT1: %+v", it1)
	}

	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupIntelligence, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("math items=%d, want 2", len(items))
	}
	for _, it := range items {
		if it.Meta["intelMode"] != intelModeMath || it.Meta["intelCorrect"] != true {
			t.Fatalf("unexpected meta: %+v", it.Meta)
		}
	}
}

func TestIntelligenceMathWrongAnswerAndMixedModes(t *testing.T) {
	const modelName = "gpt-4o-test"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		userText, _ := m2Map(msgs)["content"].(string)
		answer := "99"
		if strings.Contains(userText, "SVG") {
			answer = `<!DOCTYPE html><html><body><svg><circle r="5"/><circle r="5"/><animate attributeName="opacity" values="0;1" dur="1s"/></svg></body></html>`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-mixed", "model": modelName,
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": answer},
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

	report, runID := runModuleWithID(t, st, targetID, Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{modelName}, Protocol: "openai"}},
		Checks:  ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{
			Modes:       []string{intelModeSVG, intelModeMath},
			Prompts:     []string{"一名宇航员"},
			MathTasks:   []string{"count_3_5_9"},
			MaxTokens:   2048,
			Temperature: floatPtr(0.2),
		},
	})
	if it1 := checkByID(report.Models[0].Checks, "IT1"); it1 == nil || it1.Status != StatusPass {
		t.Fatalf("IT1=%+v", it1)
	}
	it2 := checkByID(report.Models[0].Checks, "IT2")
	if it2 == nil || it2.Status != StatusFail || !strings.Contains(it2.Evidence, "回答 99，期望 100") {
		t.Fatalf("IT2=%+v", it2)
	}
	items, _, err := st.ListItems(store.ItemFilter{RunID: runID, Category: GroupIntelligence, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("intel items=%d, want 2", len(items))
	}
	modes := map[string]bool{}
	for _, it := range items {
		mode, _ := it.Meta["intelMode"].(string)
		modes[mode] = true
	}
	if !modes[intelModeSVG] || !modes[intelModeMath] {
		t.Fatalf("mixed modes items missing: %v", modes)
	}
}
