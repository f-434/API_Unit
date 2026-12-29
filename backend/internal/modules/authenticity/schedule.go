package authenticity

import (
	"encoding/json"
	"fmt"
	"strings"

	"apiunit/internal/store"
)

// BuildScheduleConfig 为定时任务生成模型真实性的默认运行配置。
// 与手动新建页保持一致：工具调用是否默认启用跟随设置里的“默认启用”，
// 而不是固定为关闭；定时任务模块配置中的 override 会在调度器里覆盖这里的值。
func (m *Module) BuildScheduleConfig(st *store.Store, targetID string, models []string) (json.RawMessage, error) {
	label := ""
	if st != nil {
		if t, err := st.GetTarget(targetID, false); err == nil && t != nil {
			label = strings.TrimSpace(t.Name)
		}
	}
	hosted, err := loadHostedSettings(st)
	if err != nil {
		return nil, fmt.Errorf("读取 MCP / 证明页配置失败: %w", err)
	}
	hostedReady := hostedConfigured(hosted)
	profile := strings.ToLower(strings.TrimSpace(hosted.Profile))
	if profile == "" {
		profile = hostedProfileGeneric
	}
	providers := hosted.Providers
	if providers == nil {
		providers = map[string]bool{"openai": true, "claude": true, "gemini": true}
	}
	cfg := map[string]any{
		"targets": []any{map[string]any{
			"targetId": targetID, "models": models, "protocol": "auto",
			"authMode": "api-key", "apiStyle": "chat", "label": label,
		}},
		"concurrency": 2, "repetitions": 1, "timeoutMs": 180000,
		"checks": map[string]any{
			"fingerprint": true, "source": true, "identity": true,
			"consistency": true, "signature": true, "integrity": false,
			"intelligence": false, "advisor": false, "builtinTool": false,
		},
		"integrity": DefaultIntegrityConfig(),
		"hosted": map[string]any{
			"enabled":   hosted.DefaultEnabled && hostedReady,
			"profile":   profile,
			"providers": providers,
			"timeoutMs": 300000,
		},
		"retry": map[string]any{
			"maxRetries": 1, "backoffMs": 800, "maxBackoffMs": 5000,
			"retryOn429": true, "retryOn5xx": true, "retryOnNetwork": true,
		},
	}
	return json.Marshal(cfg)
}
