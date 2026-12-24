package authenticity

import (
	"encoding/json"
	"fmt"
	"strings"

	"apiunit/internal/model"
)

const flightSignaturePrompt = "查一下航班 AA100 的状态"

const geminiSignaturePrompt = "查一下航班 AA100 的状态。调用 check_flight 工具时，flight 参数必须填写 \"AA100\"。"

const flightSignatureStrongPrompt = "必须立即调用 check_flight 工具查询航班 AA100 的状态，flight 参数必须填写 \"AA100\"，不要直接回答。"

// 思维签名流程统一步骤键。Gemini / Claude / OpenAI 共用同一套步骤，
// 便于前端以一致的时间线展示“第 1 轮探测 → 提取签名 → 真实回放 → 伪造回放”。
const (
	SignatureStepProbe   = "probe"
	SignatureStepExtract = "extract"
	SignatureStepReplay  = "replay"
	SignatureStepTamper  = "tamper"
)

func signatureStepMeta(step string) (name, intent string) {
	switch step {
	case SignatureStepProbe:
		return "步骤 1：第 1 轮工具调用", "向模型发起带 check_flight 工具声明的请求，尽量强制其产生工具调用并进入签名流程"
	case SignatureStepExtract:
		return "步骤 2：提取并校验签名", "从工具调用或推理块中提取签名，检查签名是否存在、载体是否正确、格式是否合理"
	case SignatureStepReplay:
		return "步骤 3：真实签名回放", "原样回放真实签名与工具结果，确认真实上游接受签名并实际使用工具结果"
	case SignatureStepTamper:
		return "步骤 4：伪造签名回放", "保持签名长度与字符集但篡改内容后回放，确认真实上游会拒绝伪造签名"
	default:
		return "", ""
	}
}

// signatureStepForID 把现有 SG 检查项映射到统一步骤；集中兜底，避免某个
// 分支遗漏步骤字段。
func signatureStepForID(id string) string {
	switch id {
	case "SG1", "SG2":
		return SignatureStepProbe
	case "SG3", "SG3b":
		return SignatureStepExtract
	case "SG4", "SG5":
		return SignatureStepReplay
	case "SG6", "SG7":
		return SignatureStepTamper
	default:
		return ""
	}
}

func annotateSignatureStep(c *CheckReport) {
	if c.Group != GroupSignature || c.Step != "" {
		return
	}
	step := signatureStepForID(c.ID)
	if step == "" {
		return
	}
	c.Step = step
	c.StepName, c.StepIntent = signatureStepMeta(step)
}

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

// blockedValidReplayChecks 生成“未执行真实签名回放”的 SG4 / SG5 检查项。
func blockedValidReplayChecks(caseID, blocker, reason string) []CheckReport {
	return []CheckReport{
		{
			ID: "SG4", Group: GroupSignature, Name: "真实签名回放被接受",
			Status: StatusNA, Weight: WeightMetadata, Evidence: reason, Reason: reason,
			CaseID: caseID, BlockedBy: blocker,
		},
		{
			ID: "SG5", Group: GroupSignature, Name: "回放使用了工具结果",
			Status: StatusNA, Weight: WeightCapability, Evidence: reason, Reason: reason,
			CaseID: caseID, BlockedBy: blocker,
		},
	}
}

// blockedTamperReplayChecks 生成“未执行伪造签名回放”的 SG6 / SG7 检查项。
// 明确标记 BlockedBy，避免把“没走到这一步”误判成“签名校验失败”。
func blockedTamperReplayChecks(proto model.Protocol, caseID, blocker, reason string) []CheckReport {
	return []CheckReport{
		{
			ID: "SG6", Group: GroupSignature, Name: tamperCheckName(proto),
			Status: StatusNA, Weight: WeightHard, Evidence: reason, Reason: reason,
			CaseID: caseID, BlockedBy: blocker,
		},
		{
			ID: "SG7", Group: GroupSignature, Name: "拒绝原因指向签名/加密内容",
			Status: StatusNA, Weight: WeightMetadata, Evidence: reason, Reason: reason,
			CaseID: caseID, BlockedBy: blocker,
		},
	}
}

// evaluateValidReplay 生成真实签名回放对应的 SG4 / SG5 检查项。
func evaluateValidReplay(res httpResult, output, caseID string) []CheckReport {
	validOK := res.Err == nil && res.statusOK()
	sg4 := StatusPass
	sg4Reason := "真实签名回放被上游接受（HTTP 200）"
	if !validOK {
		sg4 = StatusWarn
		sg4Reason = "真实签名回放失败，无法确认上游接受签名：" + httpEvidence(res)
	}
	sg5 := StatusNA
	sg5Reason := "真实签名回放未成功，未检查工具结果使用情况"
	sg5Blocker := ""
	if !validOK {
		sg5Blocker = "SG4"
	}
	if validOK {
		consumed := replayConsumedText(output)
		sg5 = boolStatus(consumed, "最终文本未体现工具结果（delayed / 12 PM）", truncateText(output, 160))
		if consumed {
			sg5Reason = "回放回答中出现了工具结果（延误 / 12 PM）"
		} else {
			sg5Reason = "回放请求成功，但最终文本未体现工具结果（delayed / 12 PM）"
		}
	}
	return []CheckReport{
		{
			ID: "SG4", Group: GroupSignature, Name: "真实签名回放被接受",
			Status: sg4, Weight: WeightMetadata, Evidence: httpEvidence(res), Reason: sg4Reason, CaseID: caseID,
			DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "SG5", Group: GroupSignature, Name: "回放使用了工具结果",
			Status: sg5, Weight: WeightCapability, Evidence: truncateText(output, 240), Reason: sg5Reason,
			CaseID: caseID, BlockedBy: sg5Blocker,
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

// evaluateTamperedReplay 生成伪造签名回放对应的 SG6 / SG7 检查项。
// 调用方需先确认真实签名回放成功，否则 400 可能只是请求结构被拒绝。
func evaluateTamperedReplay(res httpResult, proto model.Protocol, caseID string) []CheckReport {
	tamperStatus := StatusFail
	tamperEvidence := httpEvidence(res)
	tamperReason := "上游接受了伪造签名（未返回 4xx），说明未校验签名"
	switch {
	case res.Err != nil || res.Status == 0 || res.Status == 408 || res.Status == 425 || res.Status == 429 || res.Status >= 500:
		tamperStatus = StatusNA
		tamperEvidence = "无法判断签名校验（网络/限流/上游错误）: " + tamperEvidence
		tamperReason = "网络/限流/上游错误，无法判断是否校验签名"
	case res.Status == 400:
		tamperStatus = StatusPass
		tamperEvidence = "HTTP 400（符合官方签名校验错误）"
		tamperReason = "上游以 HTTP 400 拒绝伪造签名，符合官方签名校验行为"
	case res.Status >= 400 && res.Status < 500:
		tamperStatus = StatusWarn
		tamperEvidence = fmt.Sprintf("HTTP %d（4xx，但非 400）", res.Status)
		tamperReason = fmt.Sprintf("上游返回 HTTP %d（4xx 但非 400），疑似拒绝但非标准签名校验错误", res.Status)
	}
	sg6 := CheckReport{
		ID: "SG6", Group: GroupSignature, Name: tamperCheckName(proto),
		Status: tamperStatus, Weight: WeightHard, Evidence: tamperEvidence, Reason: tamperReason, CaseID: caseID,
		DurationMs: int64(res.LatencyMs),
	}
	checks := []CheckReport{sg6}
	if tamperStatus != StatusNA && res.Status >= 400 && res.Status < 500 {
		mentions := signatureRejectMentions(res.Body, proto)
		sg7 := StatusPass
		sg7Reason := "错误响应指向签名/加密内容校验"
		if !mentions {
			sg7 = StatusWarn
			sg7Reason = "返回了 4xx，但错误响应未提及签名/加密内容"
		}
		checks = append(checks, CheckReport{
			ID: "SG7", Group: GroupSignature, Name: "拒绝原因指向签名/加密内容",
			Status: sg7, Weight: WeightMetadata,
			Evidence: truncateText(strings.TrimSpace(string(res.Body)), 300),
			Reason:   sg7Reason,
			CaseID:   caseID,
		})
	} else {
		reason := "上游未返回 4xx 拒绝响应，不存在可校验的拒绝原因"
		if tamperStatus == StatusNA {
			reason = "篡改回放未能完成，未检查拒绝原因"
		}
		checks = append(checks, CheckReport{
			ID: "SG7", Group: GroupSignature, Name: "拒绝原因指向签名/加密内容",
			Status: StatusNA, Weight: WeightMetadata, Evidence: reason, Reason: reason,
			CaseID: caseID, BlockedBy: "SG6",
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
