package imagedetection

import (
	"encoding/json"
	"strings"

	"apiunit/internal/store"
)

// BuildScheduleConfig 为定时任务生成生图检测的默认运行配置。
// 与手动新建页一致：配置过在线验签 API Key 时默认启用在线双签名校验，
// 而不是固定关闭；定时任务模块配置中的 override 仍会覆盖这里的值。
func (m *Module) BuildScheduleConfig(st *store.Store, targetID string, models []string) (json.RawMessage, error) {
	label := ""
	if st != nil {
		if t, err := st.GetTarget(targetID, false); err == nil && t != nil {
			label = strings.TrimSpace(t.Name)
		}
	}
	settings, err := loadSettings(st)
	if err != nil {
		// 与 Module.Run 保持一致：设置读取失败时回退默认安全值继续执行，
		// 不因为在线验签配置损坏而让整个定时任务无法生成配置。
		settings = defaultSettings()
	}
	onlineReady := strings.TrimSpace(settings.APIKey) != ""
	imgModels := make([]any, 0, len(models))
	for _, name := range models {
		imgModels = append(imgModels, map[string]any{
			"name": name, "kind": InferImageModelKind(name), "size": "auto",
		})
	}
	cfg := map[string]any{
		"targets": []any{map[string]any{
			"targetId": targetID, "models": imgModels, "protocol": "openai", "label": label,
		}},
		"concurrency": 2, "timeoutMs": 600000,
		"retry": map[string]any{
			"maxRetries": 1, "backoffMs": 800, "maxBackoffMs": 5000,
			"retryOn429": true, "retryOn5xx": true, "retryOnNetwork": true,
		},
		// 各类型模型只执行自己匹配的测试项，互不影响。
		"phases":       []string{"generation_auto", "chat_generation", PhaseGeminiGen, PhaseGeminiEdit},
		"outputFormat": "png",
		"signature":    map[string]any{"local": true, "online": onlineReady},
	}
	return json.Marshal(cfg)
}

// InferImageModelKind 根据模型名推断生图接口类型，供定时任务构造模型配置。
func InferImageModelKind(modelName string) string {
	s := strings.ToLower(strings.TrimSpace(modelName))
	for _, kw := range []string{"dall-e", "gpt-image", "imagen", "flux", "seedream", "ideogram", "midjourney"} {
		if strings.Contains(s, kw) {
			return ModelKindImages
		}
	}
	if strings.Contains(s, "gemini") && (strings.Contains(s, "image") || strings.Contains(s, "banana")) {
		return ModelKindGemini
	}
	if strings.Contains(s, "gpt-4o-image") || strings.Contains(s, "gpt-4.1-image") ||
		strings.HasSuffix(s, "-image") || strings.HasSuffix(s, "-image-preview") ||
		strings.Contains(s, "-image-preview") {
		return ModelKindChat
	}
	return ModelKindImages
}
