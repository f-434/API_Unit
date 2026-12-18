package authenticity

import (
	"encoding/json"
	"testing"
)

func TestBuildScheduleConfigUsesHostedDefaultEnabled(t *testing.T) {
	st, targetID := testStore(t)
	if err := SaveHostedSettings(st, HostedSettings{
		Profile:        hostedProfileGeneric,
		DefaultEnabled: true,
		Providers:      map[string]bool{"openai": true, "claude": true, "gemini": true},
		MCP:            MCPConfig{ServerURL: "https://mcp.example.com"},
		Proof:          ProofConfig{BaseURL: "https://proof.example.com"},
	}); err != nil {
		t.Fatal(err)
	}
	mod := New(st)
	raw, err := mod.BuildScheduleConfig(st, targetID, []string{"gemini-3.8-flash"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hosted struct {
			Enabled   bool            `json:"enabled"`
			Profile   string          `json:"profile"`
			Providers map[string]bool `json:"providers"`
			TimeoutMs int             `json:"timeoutMs"`
		} `json:"hosted"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Hosted.Enabled {
		t.Fatalf("定时任务应继承设置中的默认启用: %s", raw)
	}
	if cfg.Hosted.Profile != hostedProfileGeneric || !cfg.Hosted.Providers["gemini"] || cfg.Hosted.TimeoutMs != 300000 {
		t.Fatalf("hosted 配置不完整: %s", raw)
	}
	// 生成的配置必须能通过 Validate（包括 hosted 已启用但未配置地址的场景）。
	if _, err := mod.Validate(raw); err != nil {
		t.Fatalf("Validate 失败: %v; cfg=%s", err, raw)
	}
}

func TestBuildScheduleConfigHostedDisabledWhenUnconfigured(t *testing.T) {
	st, targetID := testStore(t)
	if err := SaveHostedSettings(st, HostedSettings{
		DefaultEnabled: true,
		Providers:      map[string]bool{"openai": true, "claude": true, "gemini": true},
	}); err != nil {
		t.Fatal(err)
	}
	mod := New(st)
	raw, err := mod.BuildScheduleConfig(st, targetID, []string{"gemini-3.8-flash"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hosted struct {
			Enabled bool `json:"enabled"`
		} `json:"hosted"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Hosted.Enabled {
		t.Fatalf("未配置 MCP / 证明页时不应启用工具调用: %s", raw)
	}
	if _, err := mod.Validate(raw); err != nil {
		t.Fatalf("Validate 失败: %v; cfg=%s", err, raw)
	}
}
