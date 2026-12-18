package authenticity

import (
	"encoding/json"
	"fmt"
	"strings"

	"apiunit/internal/model"
)

const flightSignaturePrompt = "查一下航班 AA100 的状态"

// flightToolParameters 是思签探针共用的 check_flight 工具 JSON Schema。
func flightToolParameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"flight": map[string]any{
				"type":        "string",
				"description": "航班号",
			},
		},
		"required":             []string{"flight"},
		"additionalProperties": false,
	}
}

func flightToolResult() map[string]any {
	return map[string]any{"status": "delayed", "departure_time": "12 PM"}
}

// replayConsumedText 判断回放响应是否实际使用了工具结果（航班延误 / 12 PM）。
func replayConsumedText(text string) bool {
	t := strings.ToLower(text)
	return strings.Contains(t, "delay") || strings.Contains(t, "12") ||
		strings.Contains(t, "延误") || strings.Contains(t, "晚点")
}

// tamperOpaqueSignature 保留签名的字符集与长度，只破坏中间内容，
// 避免仅触发 base64/格式解析错误而不是签名校验失败。
func tamperOpaqueSignature(sig string) string {
	s := strings.TrimSpace(sig)
	if len(s) < 16 {
		return "xxxxxxxxxxxx"
	}
	buf := []byte(s)
	start := len(buf)/2 - 4
	if start < 0 {
		start = 0
	}
	for i := start; i < len(buf) && i < start+8; i++ {
		if buf[i] == 'A' {
			buf[i] = 'B'
		} else {
			buf[i] = 'A'
		}
	}
	return string(buf)
}

// evaluateValidReplay 生成真实签名回放对应的 SG4 / SG5 检查项。
func evaluateValidReplay(res httpResult, output, caseID string) []CheckReport {
	validOK := res.Err == nil && res.statusOK()
	sg4 := StatusPass
	if !validOK {
		sg4 = StatusWarn
	}
	sg5 := StatusNA
	if validOK {
		sg5 = boolStatus(replayConsumedText(output), "最终文本未体现工具结果（delayed / 12 PM）", truncateText(output, 160))
	}
	return []CheckReport{
		{
			ID: "SG4", Group: GroupSignature, Name: "真实签名回放被接受",
			Status: sg4, Weight: WeightMetadata, Evidence: httpEvidence(res), CaseID: caseID,
			DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "SG5", Group: GroupSignature, Name: "回放使用了工具结果",
			Status: sg5, Weight: WeightCapability, Evidence: truncateText(output, 240), CaseID: caseID,
		},
	}
}

// tamperCheckName 返回伪造签名回放检查名；各协议措辞不同。
func tamperCheckName(proto model.Protocol) string {
	switch proto {
	case model.ProtocolClaude:
		return "伪造 thinking signature 应被上游拒绝"
	case model.ProtocolOpenAI:
		return "篡改 encrypted_content 应被上游拒绝"
	case model.ProtocolGemini:
		return "伪造 thoughtSignature 应被上游拒绝"
	default:
		return "伪造签名应被上游拒绝"
	}
}

// replayFailedTamperCheck 在真实签名回放失败时给出 SG6 N/A，
// 避免把“回放请求本身被拒绝”误判为“上游校验了签名”。
func replayFailedTamperCheck(proto model.Protocol, caseID string) CheckReport {
	return CheckReport{
		ID: "SG6", Group: GroupSignature, Name: tamperCheckName(proto),
		Status: StatusNA, Weight: WeightHard, CaseID: caseID,
		Evidence: "真实签名回放未成功，无法判断签名是否被校验，未执行篡改回放",
	}
}

// evaluateTamperedReplay 生成伪造签名回放对应的 SG6 / SG7 检查项。
// 调用方需先确认真实签名回放成功，否则 400 可能只是请求结构被拒绝。
func evaluateTamperedReplay(res httpResult, proto model.Protocol, caseID string) []CheckReport {
	tamperStatus := StatusFail
	tamperEvidence := httpEvidence(res)
	switch {
	case res.Err != nil || res.Status == 0 || res.Status == 408 || res.Status == 425 || res.Status == 429 || res.Status >= 500:
		tamperStatus = StatusNA
		tamperEvidence = "无法判断签名校验（网络/限流/上游错误）: " + tamperEvidence
	case res.Status == 400:
		tamperStatus = StatusPass
		tamperEvidence = "HTTP 400（符合官方签名校验错误）"
	case res.Status >= 400 && res.Status < 500:
		tamperStatus = StatusWarn
		tamperEvidence = fmt.Sprintf("HTTP %d（4xx，但非 400）", res.Status)
	}
	checks := []CheckReport{{
		ID: "SG6", Group: GroupSignature, Name: tamperCheckName(proto),
		Status: tamperStatus, Weight: WeightHard, Evidence: tamperEvidence, CaseID: caseID,
		DurationMs: int64(res.LatencyMs),
	}}
	if tamperStatus != StatusNA && res.Status >= 400 && res.Status < 500 {
		sg7 := StatusPass
		if !signatureRejectMentions(res.Body, proto) {
			sg7 = StatusWarn
		}
		checks = append(checks, CheckReport{
			ID: "SG7", Group: GroupSignature, Name: "拒绝原因指向签名/加密内容",
			Status: sg7, Weight: WeightMetadata,
			Evidence: truncateText(strings.TrimSpace(string(res.Body)), 300),
			CaseID:   caseID,
		})
	}
	return checks
}

// cloneJSON 对可 JSON 序列化的值做深拷贝，避免回放时修改原始响应结构。
func cloneJSON[T any](in T) T {
	raw, err := json.Marshal(in)
	if err != nil {
		return in
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return in
	}
	return out
}

// signatureRejectMentions 判断篡改回放的错误响应是否指向签名/加密内容校验。
func signatureRejectMentions(body []byte, proto model.Protocol) bool {
	s := strings.ToLower(string(body))
	var keys []string
	switch proto {
	case model.ProtocolClaude:
		keys = []string{"signature", "thinking"}
	case model.ProtocolOpenAI:
		keys = []string{"encrypted", "reasoning", "signature", "decrypt"}
	default:
		keys = []string{"signature", "thought"}
	}
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}
