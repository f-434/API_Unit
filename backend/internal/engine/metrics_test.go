package engine

import (
	"strings"
	"testing"

	"apiunit/internal/model"
	"apiunit/internal/protocol"
)

func TestLiveMetricsKeepsSameModelPerTarget(t *testing.T) {
	l := newLiveState("r_test", "stress")
	l.record(model.Item{
		TargetID: "t1", TargetName: "A", Model: "gpt-4o", Protocol: "openai",
		OK: true, LatencyMs: 100, Status: 200,
	}, "")
	l.record(model.Item{
		TargetID: "t2", TargetName: "B", Model: "gpt-4o", Protocol: "openai",
		OK: true, LatencyMs: 300, Status: 200,
	}, "")

	_, models := l.finalAggregate(1000)
	if len(models) != 2 {
		t.Fatalf("models=%+v, want 2 rows for same model on different targets", models)
	}
	if models[0].TargetID == models[1].TargetID {
		t.Fatalf("target ids should differ: %+v", models)
	}
	if h := l.headline(1000); len(h.Models) != 1 || h.Models[0] != "gpt-4o" {
		t.Fatalf("headline models should dedupe model names: %v", h.Models)
	}
}

func TestLiveRecentTrimsHeavyPayload(t *testing.T) {
	l := newLiveState("r_test", "authenticity")
	l.record(model.Item{
		Model: "m", OK: true, Status: 200,
		OutputText:      strings.Repeat("x", 4096),
		RequestJSON:     strings.Repeat("r", 4096),
		ResponseJSON:    strings.Repeat("s", 4096),
		ResponseHeaders: strings.Repeat("h", 4096),
		OutputPreview:   strings.Repeat("p", 2000),
		Meta: map[string]any{
			"intelHtml": strings.Repeat("<html>", 1000),
			"evidence":  strings.Repeat("e", 5000),
			"small":     "ok",
		},
	}, "")
	recent := l.recentItems()
	if len(recent) != 1 {
		t.Fatalf("recent=%d", len(recent))
	}
	it := recent[0]
	if it.OutputText != "" || it.RequestJSON != "" || it.ResponseJSON != "" || it.ResponseHeaders != "" {
		t.Fatal("recent item should drop request/response bodies and headers")
	}
	if _, ok := it.Meta["intelHtml"]; ok {
		t.Fatal("recent item should drop intelHtml")
	}
	if len(it.OutputPreview) > 600 || len(it.Meta["evidence"].(string)) > 2048 {
		t.Fatalf("recent item retained oversized fields: preview=%d evidence=%d", len(it.OutputPreview), len(it.Meta["evidence"].(string)))
	}
}

func TestPreviewAndFailureClassification(t *testing.T) {
	if got := preview("  hello   world  ", 5); got != "hello" {
		t.Fatalf("preview=%q", got)
	}
	if got := truncateRunes("你好世界", 2); got != "你好" {
		t.Fatalf("truncateRunes=%q", got)
	}
	out := &protocol.Outcome{Status: 200, ErrorCode: "prompt_blocked", StreamError: true, ErrorMessage: "blocked"}
	if typ, _ := classifyFailure(out, nil, &model.Item{}); typ != "blocked" {
		t.Fatalf("classifyFailure=%q, want blocked", typ)
	}
}
