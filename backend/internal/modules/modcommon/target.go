package modcommon

import (
	"fmt"
	"strings"

	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/store"
)

func ResolveTarget(st *store.Store, id string) (protocol.TargetInfo, error) {
	if strings.TrimSpace(id) == "" {
		return protocol.TargetInfo{}, fmt.Errorf("请选择上游目标")
	}
	t, err := st.GetTarget(id, true)
	if err != nil {
		return protocol.TargetInfo{}, fmt.Errorf("目标不存在或读取失败: %w", err)
	}
	return protocol.TargetInfo{
		ID:          t.ID,
		Name:        t.Name,
		BaseURL:     t.BaseURL,
		APIKey:      t.APIKey,
		Protocol:    t.Protocol,
		TokenFamily: t.TokenFamily,
	}, nil
}

func Messages(systemPrompt, userPrompt string) []protocol.ChatMessage {
	out := make([]protocol.ChatMessage, 0, 2)
	if strings.TrimSpace(systemPrompt) != "" {
		out = append(out, protocol.ChatMessage{Role: "system", Content: systemPrompt})
	}
	out = append(out, protocol.ChatMessage{Role: "user", Content: userPrompt})
	return out
}

func NormProtocol(p string) model.Protocol {
	switch model.Protocol(strings.ToLower(strings.TrimSpace(p))) {
	case model.ProtocolOpenAI:
		return model.ProtocolOpenAI
	case model.ProtocolClaude:
		return model.ProtocolClaude
	case model.ProtocolGemini:
		return model.ProtocolGemini
	default:
		return model.ProtocolAuto
	}
}

// ResolveProtocol 统一解析目标协议：显式协议优先，其次渠道协议，最后按模型名推断。
func ResolveProtocol(target model.Protocol, specProtocol, modelName string) model.Protocol {
	switch model.Protocol(strings.ToLower(strings.TrimSpace(specProtocol))) {
	case model.ProtocolOpenAI:
		return model.ProtocolOpenAI
	case model.ProtocolClaude:
		return model.ProtocolClaude
	case model.ProtocolGemini:
		return model.ProtocolGemini
	}
	if target != "" && target != model.ProtocolAuto {
		return target
	}
	return model.InferProtocol(modelName)
}

// RecordResponseModel 记录上游响应中的实际模型名，按出现次数保留有限集合。
func RecordResponseModel(tracker map[string]int64, modelName string) {
	if modelName == "" {
		return
	}
	if _, seen := tracker[modelName]; seen || len(tracker) < model.MaxResponseModels {
		tracker[modelName]++
	}
}
