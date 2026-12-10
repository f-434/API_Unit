package authenticity

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractIntelDocumentFullHTML(t *testing.T) {
	text := "这是你要的动画：\n```html\n" +
		`<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head>` +
		`<body><svg><circle cx="10" cy="10" r="5"/><circle cx="40" cy="10" r="5"/>` +
		`<animateTransform attributeName="transform" type="rotate" from="0" to="360" dur="1s" repeatCount="indefinite"/>` +
		`</svg></body></html>` +
		"\n```\n希望有帮助"
	doc := extractIntelDocument(text)
	if !doc.Found || !doc.Complete || !doc.Fenced {
		t.Fatalf("unexpected extract result: %+v", doc)
	}
	if doc.Kind != "document" {
		t.Fatalf("kind=%s, want document", doc.Kind)
	}
	if !strings.Contains(doc.HTML, intelCSPMeta) {
		t.Fatal("preview html must include CSP meta")
	}
	for _, marker := range []string{"<animate", "<circle"} {
		if !strings.Contains(doc.HTML, marker) {
			t.Fatalf("expected %s in extracted html", marker)
		}
	}
}

func TestExtractIntelSVGFragment(t *testing.T) {
	text := "```svg\n" +
		`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><circle cx="10" cy="10" r="5"/><circle cx="40" cy="10" r="5"/><animate attributeName="opacity" values="0;1;0" dur="1s" repeatCount="indefinite"/></svg>` +
		"\n```"
	doc := extractIntelDocument(text)
	if !doc.Found || !doc.Complete {
		t.Fatalf("unexpected extract result: %+v", doc)
	}
	if doc.Kind != "svg" {
		t.Fatalf("kind=%s, want svg", doc.Kind)
	}
	if !strings.HasPrefix(doc.HTML, "<!DOCTYPE html>") || !strings.Contains(doc.HTML, intelCSPMeta) {
		t.Fatalf("svg fragment must be wrapped into a preview document: %s", doc.HTML[:80])
	}
	if strings.Contains(strings.ToLower(doc.HTML), "<script") {
		t.Fatalf("script tag was not removed from svg fragment: %s", doc.HTML)
	}
}

func TestExtractIntelSVGFragmentKeepsStyle(t *testing.T) {
	text := `动画如下：
<style>.wheel{animation:spin 1s linear infinite}@keyframes spin{to{transform:rotate(360deg)}}</style>
<svg><circle class="wheel" r="5"/><circle class="wheel" r="5"/></svg>`
	doc := extractIntelDocument(text)
	if !doc.Found || !doc.Complete {
		t.Fatalf("unexpected extract result: %+v", doc)
	}
	if !strings.Contains(doc.HTML, "animation:spin") {
		t.Fatalf("preceding <style> block was dropped: %s", doc.HTML)
	}
}

func TestExtractIntelDoctypeOnly(t *testing.T) {
	doc := extractIntelDocument(`<!DOCTYPE html><svg><circle r="5"/><circle r="5"/></svg>`)
	if !doc.Found || !doc.Complete {
		t.Fatalf("unexpected extract result: %+v", doc)
	}
	if !strings.HasPrefix(doc.HTML, "<!DOCTYPE html><html>") {
		t.Fatalf("doctype-only output must be wrapped after the doctype: %s", doc.HTML[:60])
	}
	if !strings.Contains(doc.HTML, intelCSPMeta) {
		t.Fatal("CSP meta missing")
	}
}

func TestExtractIntelUnbalancedSVG(t *testing.T) {
	text := `<!DOCTYPE html><html><body><svg><circle r="5"/></body></html>`
	doc := extractIntelDocument(text)
	if !doc.Found {
		t.Fatal("document should be found")
	}
	if doc.Complete {
		t.Fatal("unclosed <svg> must be reported as incomplete")
	}
}

func TestExtractIntelDocumentIncomplete(t *testing.T) {
	text := `<!DOCTYPE html><html><body><svg><circle cx="10" cy="10" r="5"/>`
	doc := extractIntelDocument(text)
	if !doc.Found {
		t.Fatal("partial html should still be previewable")
	}
	if doc.Complete {
		t.Fatal("missing </html> must be reported as incomplete")
	}
	if !strings.Contains(doc.HTML, "</svg>") || !strings.Contains(doc.HTML, "</html>") {
		t.Fatal("preview should be repaired with closing tags")
	}
}

func TestSanitizeIntelHTMLRemovesScripts(t *testing.T) {
	doc := `<html><head></head><body><script>alert(1)</script><svg><circle r="5"/></svg></body></html>`
	out := sanitizeIntelHTML(doc)
	if strings.Contains(strings.ToLower(out), "<script") {
		t.Fatalf("script tag was not removed: %s", out)
	}
	if !strings.Contains(out, intelCSPMeta) {
		t.Fatal("CSP meta missing")
	}
}

func TestFinishTruncated(t *testing.T) {
	for _, reason := range []string{"length", "max_tokens", "MAX_TOKENS", "max_output_tokens"} {
		if !finishTruncated(reason) {
			t.Fatalf("%q should be treated as truncated", reason)
		}
	}
	for _, reason := range []string{"", "stop", "end_turn", "STOP"} {
		if finishTruncated(reason) {
			t.Fatalf("%q should not be treated as truncated", reason)
		}
	}
}

func TestValidateExplicitEmptyChecks(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw, _ := json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}}},
		// 客户端显式传入全 false，必须报错而不是静默恢复默认检测项。
		Checks: ChecksConfig{},
	})
	if _, err := mod.Validate(raw); err == nil {
		t.Fatal("explicitly empty checks must be rejected")
	}
}

func TestValidateDefaultsWhenChecksOmitted(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw, _ := json.Marshal(map[string]any{
		"targets": []any{map[string]any{"targetId": targetID, "models": []string{"gpt-6-luna"}}},
	})
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := validated.(*Config)
	if !cfg.Checks.Fingerprint || !cfg.Checks.Source || !cfg.Checks.Identity || !cfg.Checks.Consistency {
		t.Fatalf("missing checks must fall back to defaults: %+v", cfg.Checks)
	}
	if cfg.Checks.Intelligence {
		t.Fatal("intelligence must stay opt-in")
	}
}

func TestValidateIntelligenceDefaults(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw, _ := json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}, Protocol: "openai"}},
		Checks:  ChecksConfig{Intelligence: true},
	})
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := validated.(*Config)
	if !cfg.Checks.Intelligence {
		t.Fatal("intelligence check was reset by default-check logic")
	}
	if cfg.Intelligence.MaxTokens != 16384 {
		t.Fatalf("maxTokens=%d, want 16384", cfg.Intelligence.MaxTokens)
	}
	if cfg.Intelligence.Temperature == nil || *cfg.Intelligence.Temperature != 0.7 {
		t.Fatalf("temperature=%v, want 0.7", cfg.Intelligence.Temperature)
	}
	if len(cfg.Intelligence.Prompts) != 1 || cfg.Intelligence.Prompts[0] != intelDefaultSubject {
		t.Fatalf("prompts=%v, want default subject", cfg.Intelligence.Prompts)
	}
}

func TestValidateIntelligencePromptsDedupAndLimit(t *testing.T) {
	st, targetID := testStore(t)
	mod := New(st)
	raw, _ := json.Marshal(Config{
		Targets: []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}}},
		Checks:  ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{
			Prompts: []string{" 一名宇航员 ", "一只橘猫", "一名宇航员", ""},
		},
	})
	validated, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := validated.(*Config)
	if len(cfg.Intelligence.Prompts) != 2 || cfg.Intelligence.Prompts[0] != "一名宇航员" || cfg.Intelligence.Prompts[1] != "一只橘猫" {
		t.Fatalf("prompts=%v", cfg.Intelligence.Prompts)
	}

	tooMany := make([]string, 0, 9)
	for i := 0; i < 9; i++ {
		tooMany = append(tooMany, string(rune('A'+i)))
	}
	raw, _ = json.Marshal(Config{
		Targets:      []TargetSpec{{TargetID: targetID, Models: []string{"gpt-6-luna"}}},
		Checks:       ChecksConfig{Intelligence: true},
		Intelligence: IntelligenceConfig{Prompts: tooMany},
	})
	if _, err := mod.Validate(raw); err == nil {
		t.Fatal("more than 8 scenes must be rejected")
	}
}
