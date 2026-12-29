package cachehit

import (
	"math"
	"strings"
	"testing"

	"apiunit/internal/model"
)

func baseAnomalyConfig() *Config {
	cfg := &Config{
		Anomaly: AnomalyConfig{
			MinSamples:                  10,
			RatioPrecision:              3,
			ConcentrationThresholdPct:   50,
			MinDistinctInputs:           2,
			MaxSimpleDenominator:        20,
			ZeroThinkingMinPromptTokens: 1000,
		},
	}
	_ = normalizeAnomalyConfig(&cfg.Anomaly)
	return cfg
}

// TestFixedRatioDetectionIsGeneric 验证检测不依赖 0.25：任意固定比例只要
// 在不同输入长度下保持恒定，都应被识别。
func TestFixedRatioDetectionIsGeneric(t *testing.T) {
	cases := []struct {
		name string
		num  int
		den  int
	}{
		{"one_quarter", 1, 4},
		{"one_third", 1, 3},
		{"three_fifths", 3, 5},
		{"seven_tenths", 7, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseAnomalyConfig()
			key := cacheModelKey{"t1", "gemini-4-neon"}
			requests := make([]RequestReport, 0, 12)
			for i := 1; i <= 12; i++ {
				prompt := tc.den * (i + 2) * 100
				cached := tc.num * (i + 2) * 100
				requests = append(requests, RequestReport{
					Index: i, TargetID: "t1", Model: "gemini-4-neon", Status: "hit",
					PromptTokens: prompt, CachedTokens: cached,
					CacheRatio: float64(cached) / float64(prompt) * 100,
				})
			}
			m := &ModelReport{TargetID: "t1", Model: "gemini-4-neon", Requests: 12, Succeeded: 12, Hits: 12}
			models := map[cacheModelKey]*ModelReport{key: m}
			summary := &Summary{}
			analyzeCacheAnomalies(cfg, requests, models, summary)

			if !m.SuspiciousFixedRatio || m.FixedRatioCount != 12 {
				t.Fatalf("expected generic fixed ratio %d/%d flagged, got %+v", tc.num, tc.den, m)
			}
			wantPct := float64(tc.num) / float64(tc.den) * 100
			if math.Abs(m.DominantCacheRatioPct-wantPct) > 0.01 {
				t.Fatalf("dominant ratio = %.3f, want %.3f", m.DominantCacheRatioPct, wantPct)
			}
			for _, r := range requests {
				if len(r.Flags) == 0 {
					t.Fatalf("request %d missing fixed ratio flag", r.Index)
				}
			}
			if summary.SuspiciousModels != 1 || summary.FixedRatioCount != 12 {
				t.Fatalf("summary anomaly fields = %+v", summary)
			}
			if len(m.Groups) == 0 || m.Groups[0].Key != "fixed_ratio" || m.Groups[0].Requests != 12 {
				t.Fatalf("groups = %+v", m.Groups)
			}
		})
	}
}

func TestNaturalCacheRatioNotFlagged(t *testing.T) {
	cfg := baseAnomalyConfig()
	key := cacheModelKey{"t1", "gemini-4-neon"}
	requests := make([]RequestReport, 0, 12)
	for i := 0; i < 12; i++ {
		prompt := 2000 + i*137
		cached := 1000 // 固定前缀缓存，总输入变化导致占比变化
		requests = append(requests, RequestReport{
			Index: i + 1, TargetID: "t1", Model: "gemini-4-neon", Status: "hit",
			PromptTokens: prompt, CachedTokens: cached,
			CacheRatio: float64(cached) / float64(prompt) * 100,
		})
	}
	m := &ModelReport{TargetID: "t1", Model: "gemini-4-neon", Requests: 12, Succeeded: 12, Hits: 12}
	summary := &Summary{}
	analyzeCacheAnomalies(cfg, requests, map[cacheModelKey]*ModelReport{key: m}, summary)
	if m.SuspiciousFixedRatio {
		t.Fatalf("natural varying ratio should not be flagged: %+v", m)
	}
}

func TestZeroThinkingAndEmpty200Stats(t *testing.T) {
	cfg := baseAnomalyConfig()
	key := cacheModelKey{"t1", "gemini-4-neon"}
	requests := []RequestReport{
		{Index: 1, TargetID: "t1", Model: "gemini-4-neon", Protocol: "gemini", Status: "miss", PromptTokens: 2000, CachedTokens: 0, ReasoningTokens: 0},
		{Index: 2, TargetID: "t1", Model: "gemini-4-neon", Protocol: "gemini", Status: "hit", PromptTokens: 2000, CachedTokens: 500, ReasoningTokens: 100},
		{Index: 3, TargetID: "t1", Model: "gemini-4-neon", Protocol: "gemini", Status: "error", HTTPStatus: 200, PromptTokens: 0, CachedTokens: 0, Empty200: true, ErrorType: "empty"},
	}
	m := &ModelReport{TargetID: "t1", Model: "gemini-4-neon", Requests: 3, Succeeded: 2, Failed: 1, Hits: 1}
	summary := &Summary{}
	analyzeCacheAnomalies(cfg, requests, map[cacheModelKey]*ModelReport{key: m}, summary)

	if m.ZeroThinking != 1 || !requests[0].ZeroThinking {
		t.Fatalf("zero thinking stats = %+v requests=%+v", m, requests)
	}
	if m.Empty200 != 1 || !requests[2].Empty200 {
		t.Fatalf("empty200 stats = %+v", m)
	}
	if summary.Empty200 != 1 || summary.ZeroThinking != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(m.Groups) < 3 {
		t.Fatalf("groups = %+v", m.Groups)
	}
}

func TestCacheUserPromptVariesInput(t *testing.T) {
	cfg := &Config{UserPrompt: "Reply with only: OK"}
	p1 := buildCacheUserPrompt(cfg, 1, "abc123", false)
	p2 := buildCacheUserPrompt(cfg, 2, "abc123", false)
	if !strings.Contains(p1, "Additional context padding") || !strings.Contains(p2, "Additional context padding") {
		t.Fatalf("expected padding variants: %q / %q", p1, p2)
	}
	if len(p2) <= len(p1) {
		t.Fatalf("variant lengths should differ: %d / %d", len(p1), len(p2))
	}
	off := false
	cfg.VaryInput = &off
	q1 := buildCacheUserPrompt(cfg, 1, "abc123", false)
	q2 := buildCacheUserPrompt(cfg, 2, "abc123", false)
	if strings.Contains(q1, "Additional context padding") || strings.Contains(q2, "Additional context padding") {
		t.Fatal("varyInput=false should not append padding")
	}
}

func TestEmpty200IgnoresBlockedAndParseErrors(t *testing.T) {
	if isEmpty200Item(model.Item{Status: 200, OK: false, ErrorType: "blocked", OutputPreview: "blocked"}) {
		t.Fatal("blocked 200 should not be empty200")
	}
	if isEmpty200Item(model.Item{Status: 200, OK: false, ErrorType: "parse"}) {
		t.Fatal("parse error 200 should not be empty200")
	}
	if isEmpty200Item(model.Item{Status: 200, OK: false, ErrorType: "no_usage"}) != true {
		t.Fatal("200 without output/usage should be empty200")
	}
	if !isEmpty200Item(model.Item{Status: 200, OK: false, ErrorType: "empty"}) {
		t.Fatal("empty 200 should be empty200")
	}
}

func TestGeminiThinkingCapabilityAndAnomalyToggle(t *testing.T) {
	cases := map[string]bool{
		"gemini-2.0-flash":        false,
		"gemini-2.5-pro":          true,
		"gemini-4-neon":           true,
		"google/gemini-2.5-flash": true,
	}
	for name, want := range cases {
		if got := geminiSupportsThinking(name); got != want {
			t.Fatalf("%s: got %v, want %v", name, got, want)
		}
	}
	off := false
	cfg := baseAnomalyConfig()
	cfg.Anomaly.Enabled = &off
	key := cacheModelKey{"t1", "gemini-4-neon"}
	requests := []RequestReport{{
		Index: 1, TargetID: "t1", Model: "gemini-4-neon", Protocol: "gemini",
		Status: "hit", PromptTokens: 40000, CachedTokens: 1000, ReasoningTokens: 0,
	}}
	m := &ModelReport{TargetID: "t1", Model: "gemini-4-neon", Requests: 1, Succeeded: 1, Hits: 1}
	analyzeCacheAnomalies(cfg, requests, map[cacheModelKey]*ModelReport{key: m}, &Summary{})
	if m.ZeroThinking != 0 || requests[0].ZeroThinking {
		t.Fatalf("anomaly disabled should skip zero thinking: %+v %+v", m, requests[0])
	}
	// gemini-2.0 不支持 thinking，不应判零思考。
	cfg.Anomaly.Enabled = nil
	key2 := cacheModelKey{"t1", "gemini-2.0-flash"}
	requests2 := []RequestReport{{
		Index: 1, TargetID: "t1", Model: "gemini-2.0-flash", Protocol: "gemini",
		Status: "hit", PromptTokens: 40000, CachedTokens: 1000, ReasoningTokens: 0,
	}}
	m2 := &ModelReport{TargetID: "t1", Model: "gemini-2.0-flash", Requests: 1, Succeeded: 1, Hits: 1}
	analyzeCacheAnomalies(cfg, requests2, map[cacheModelKey]*ModelReport{key2: m2}, &Summary{})
	if m2.ZeroThinking != 0 || requests2[0].ZeroThinking {
		t.Fatalf("gemini 2.0 should not be flagged zero thinking: %+v", m2)
	}
}
