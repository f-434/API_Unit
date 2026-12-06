package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/modules/claudesignature"
	"apiunit/internal/secret"
	"apiunit/internal/store"
)

func newParseTestServer(t *testing.T) (*httptest.Server, func()) {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("secret: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "apiunit.db"), box)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	cfg := &config.Config{DataDir: dir, WebDir: dir, MaxConcurrentRuns: 1, MaxBodyBytes: 32 << 20}
	ts := httptest.NewServer(New(cfg, st, engine.NewManager(st, nil, nil, 1), nil, nil, box).Router())
	return ts, func() {
		ts.Close()
		_ = st.Close()
	}
}

func postParse(t *testing.T, url string, body any) (*http.Response, claudesignature.ParseResponse) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, err := http.Post(url+"/api/claude-signature/parse", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	var out claudesignature.ParseResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return resp, out
}

func TestClaudeSignatureParseText(t *testing.T) {
	ts, closeFn := newParseTestServer(t)
	defer closeFn()

	text := "# 注释\n\n" + sigTestSignature(11) + "\r\nnot-base64!"
	resp, out := postParse(t, ts.URL, map[string]any{"text": text})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if out.Summary.Total != 2 || out.Summary.OK != 1 || out.Summary.Failed != 1 {
		t.Fatalf("summary = %+v", out.Summary)
	}
	if out.Items[0].Label != "text:3" || out.Items[0].Signature == nil {
		t.Fatalf("first item = %+v", out.Items[0])
	}
	if out.Items[0].Signature.BlockType != "thinking" {
		t.Fatalf("block type = %q", out.Items[0].Signature.BlockType)
	}
	if out.Items[1].Label != "text:4" || out.Items[1].Error == "" {
		t.Fatalf("second item = %+v", out.Items[1])
	}
}

func TestClaudeSignatureParseLimits(t *testing.T) {
	ts, closeFn := newParseTestServer(t)
	defer closeFn()

	var text strings.Builder
	for i := 0; i < maxParseItems+1; i++ {
		text.WriteString("a\n")
	}
	resp, _ := postParse(t, ts.URL, map[string]any{"text": text.String()})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("line limit status = %d", resp.StatusCode)
	}

	items := make([]map[string]any, maxParseItems+1)
	for i := range items {
		items[i] = map[string]any{"signature": "a"}
	}
	resp, _ = postParse(t, ts.URL, map[string]any{"items": items})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("item limit status = %d", resp.StatusCode)
	}
}
