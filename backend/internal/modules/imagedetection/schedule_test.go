package imagedetection

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"apiunit/internal/model"
	"apiunit/internal/secret"
	"apiunit/internal/store"
)

func testImageStore(t *testing.T) (*store.Store, string) {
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

func TestBuildScheduleConfigOnlineSignatureFollowsSettings(t *testing.T) {
	st, targetID := testImageStore(t)
	if err := saveSettings(st, Settings{APIKey: "sk-provenance"}); err != nil {
		t.Fatal(err)
	}
	mod := New(st, t.TempDir())
	raw, err := mod.BuildScheduleConfig(st, targetID, []string{"gpt-image-2", "gemini-2.5-flash-image"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Signature struct {
			Local  bool `json:"local"`
			Online bool `json:"online"`
		} `json:"signature"`
		Targets []struct {
			Models []struct {
				Kind string `json:"kind"`
			} `json:"models"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Signature.Local || !cfg.Signature.Online {
		t.Fatalf("配置了 API Key 时应默认启用在线验签: %s", raw)
	}
	if len(cfg.Targets) != 1 || len(cfg.Targets[0].Models) != 2 ||
		cfg.Targets[0].Models[0].Kind != ModelKindImages || cfg.Targets[0].Models[1].Kind != ModelKindGemini {
		t.Fatalf("模型类型推断不符: %s", raw)
	}
	if _, err := mod.Validate(raw); err != nil {
		t.Fatalf("Validate 失败: %v; cfg=%s", err, raw)
	}

	// 清除 Key 后应回落到仅本地验签。
	if err := saveSettings(st, Settings{}); err != nil {
		t.Fatal(err)
	}
	raw2, err := mod.BuildScheduleConfig(st, targetID, []string{"dall-e-3"})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Signature.Online = false
	if err := json.Unmarshal(raw2, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Signature.Online || !cfg.Signature.Local {
		t.Fatalf("未配置 API Key 时不应默认启用在线验签: %s", raw2)
	}
}
