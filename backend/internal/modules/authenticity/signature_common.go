package authenticity

import (
	"encoding/hex"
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

// signatureToolResult 是每次签名回放使用的动态工具结果。
// 随机验证码与非常规起飞时间用于证明模型确实消费了 functionResponse，
// 避免“延误”“12”等通用词在拒绝回答里被误判为使用了工具结果。
type signatureToolResult struct {
	Status           string
	DepartureTime    string
	ConfirmationCode string
}

func newSignatureToolResult() signatureToolResult {
	raw := randomHex(8)
	b, err := hex.DecodeString(raw)
	if err != nil || len(b) < 2 {
		b = []byte{3, 40}
	}
	hour := 7 + int(b[0])%3
	minute := 13 + int(b[1])%46 // 13-58，避开常见的 00/12 等数字巧合
	code := "SIG-" + strings.ToUpper(randomHex(10))
	return signatureToolResult{
		Status:           "delayed",
		DepartureTime:    fmt.Sprintf("%d:%02d AM", hour, minute),
		ConfirmationCode: code,
	}
}

func (t signatureToolResult) mapValue() map[string]any {
	return map[string]any{
		"status":            t.Status,
		"departure_time":    t.DepartureTime,
		"confirmation_code": t.ConfirmationCode,
	}
}

func (t signatureToolResult) rawJSON() string {
	return string(mustJSON(t.mapValue()))
}

func (t signatureToolResult) evidence() string {
	return fmt.Sprintf("status=%s departure_time=%q confirmation_code=%s", t.Status, t.DepartureTime, t.ConfirmationCode)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

func (t signatureToolResult) timeCore() string {
	// "7:45 AM" -> "7:45"；同时覆盖 09:45 / 7：45 等常见写法。
	tm := strings.TrimSpace(t.DepartureTime)
	if i := strings.Index(strings.ToUpper(tm), " AM"); i > 0 {
		tm = tm[:i]
	}
	if i := strings.Index(strings.ToUpper(tm), " PM"); i > 0 {
		tm = tm[:i]
	}
	return strings.TrimSpace(tm)
}

// replayConsumedResult 判断回放响应是否真正使用了动态工具结果。
// 证明方式：出现随机 confirmation_code，或同时出现动态起飞时间与延误状态。
func replayConsumedResult(text string, want signatureToolResult) (bool, string) {
	normalized := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(text, "：", ":"), " ", ""))
	code := strings.ToUpper(want.ConfirmationCode)
	timeCore := strings.ToUpper(want.timeCore())
	codeSeen := code != "" && strings.Contains(normalized, code)
	timeSeen := timeCore != "" && containsTimeCore(normalized, strings.ReplaceAll(timeCore, " ", ""))
	lower := strings.ToLower(text)
	delaySeen := strings.Contains(lower, "delay") || strings.Contains(lower, "延误") || strings.Contains(lower, "晚点")
	if codeSeen || (timeSeen && delaySeen) {
		via := "confirmation_code"
		if !codeSeen {
			via = "departure_time+status"
		}
		return true, fmt.Sprintf("回放回答使用了工具结果（命中动态 %s；期望 %s）", via, want.evidence())
	}
	if looksLikeToolRefusal(text) {
		return false, fmt.Sprintf("模型明确拒答/声称没有工具，未使用工具结果（期望 %s）", want.evidence())
	}
	return false, fmt.Sprintf("回答中未出现动态验证码或动态起飞时间+延误状态（期望 %s）", want.evidence())
}

// containsTimeCore 要求时间核心前面不是数字，避免 "17:45" 误命中 "7:45"。
func containsTimeCore(text, core string) bool {
	if core == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(text[start:], core)
		if idx < 0 {
			return false
		}
		abs := start + idx
		if abs == 0 || text[abs-1] < '0' || text[abs-1] > '9' {
			return true
		}
		start = abs + 1
	}
}

func looksLikeToolRefusal(text string) bool {
	s := strings.ToLower(text)
	for _, phrase := range []string{
		"没有提供", "无法直接查询", "无法查询", "没有可用的", "系统中没有",
		"no check_flight", "don't have access", "do not have access", "cannot query",
		"can't query", "no access to", "not provided", "unable to query",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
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

// blockedAfterTurn1Failure 在首轮请求本身失败（网络/5xx 等）时，把 SG2 及
// 后续检查统一标记为被 SG1 阻塞，避免误报“模型未调用工具”。
func blockedAfterTurn1Failure(checks []CheckReport, reason string) []CheckReport {
	for i := range checks {
		if checks[i].ID == "SG1" {
			continue
		}
		checks[i].Status = StatusNA
		checks[i].BlockedBy = "SG1"
		checks[i].Reason = reason
		checks[i].Evidence = reason
	}
	return checks
}

// signatureTurn1Retryable 判断第 1 轮请求是否值得额外重试一次（通道路由/
// 瞬时不可用）；工具字段/参数类 400 不在这里重试。
func signatureTurn1Retryable(res httpResult) bool {
	if res.Err != nil || res.Status == 0 {
		return true
	}
	if res.statusOK() {
		return false
	}
	return res.Status == 404 || res.Status == 408 || res.Status == 425 ||
		res.Status == 429 || res.Status >= 500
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
func evaluateValidReplay(res httpResult, output, caseID string, want signatureToolResult, note string) []CheckReport {
	validOK := res.Err == nil && res.statusOK()
	sg4 := StatusPass
	sg4Reason := "真实签名回放被上游接受（HTTP 200）"
	if !validOK {
		sg4 = StatusWarn
		sg4Reason = "真实签名回放失败，无法确认上游接受签名：" + httpEvidence(res)
		if note != "" {
			sg4Reason += "；" + note
		}
	}
	sg4Evidence := httpEvidence(res)
	if note != "" {
		sg4Evidence += "；" + note
	}
	sg5 := StatusNA
	sg5Reason := "真实签名回放未成功，未检查工具结果使用情况"
	sg5Blocker := ""
	if !validOK {
		sg5Blocker = "SG4"
	}
	sg5Evidence := truncateText(output, 240)
	if validOK {
		consumed, why := replayConsumedResult(output, want)
		sg5 = boolStatus(consumed, why, why)
		sg5Reason = why
		sg5Evidence = fmt.Sprintf("工具结果: %s\n回答: %s", want.evidence(), truncateText(output, 240))
	}
	return []CheckReport{
		{
			ID: "SG4", Group: GroupSignature, Name: "真实签名回放被接受",
			Status: sg4, Weight: WeightMetadata, Evidence: sg4Evidence, Reason: sg4Reason, CaseID: caseID,
			DurationMs: int64(res.LatencyMs),
		},
		{
			ID: "SG5", Group: GroupSignature, Name: "回放使用了工具结果",
			Status: sg5, Weight: WeightCapability, Evidence: sg5Evidence, Reason: sg5Reason,
			CaseID: caseID, BlockedBy: sg5Blocker,
		},
	}
}

// signatureReplayFailureKind 把回放失败分为签名校验、请求兼容、路由/上游异常，
// 便于报告说明和决定是否重试。
func signatureReplayFailureKind(res httpResult) string {
	if res.Err != nil || res.Status == 0 {
		return "网络错误"
	}
	if res.Status == 408 || res.Status == 425 || res.Status == 429 || res.Status >= 500 {
		return fmt.Sprintf("上游暂时不可用/限流（HTTP %d）", res.Status)
	}
	if res.Status == 404 || res.Status == 405 || res.Status == 501 {
		return fmt.Sprintf("上游路由/端点异常（HTTP %d）", res.Status)
	}
	if res.Status == 400 || res.Status == 422 {
		s := strings.ToLower(string(res.Body))
		switch {
		case strings.Contains(s, "signature") || strings.Contains(s, "thought") || strings.Contains(s, "encrypted"):
			return "签名校验拒绝或签名上下文不匹配"
		case strings.Contains(s, "invalid argument") || strings.Contains(s, "invalid json") ||
			strings.Contains(s, "unknown name") || strings.Contains(s, "cannot find field"):
			return "请求字段不被当前上游通道接受"
		default:
			return "请求被上游拒绝"
		}
	}
	return fmt.Sprintf("HTTP %d", res.Status)
}

// signatureValidReplayRetryable 判断有效签名回放失败是否值得重试。
// 400/404/5xx 都可能是中转通道路由不一致导致，换一次通道路由可能成功。
func signatureValidReplayRetryable(res httpResult) bool {
	if res.Err != nil || res.Status == 0 {
		return true
	}
	if res.statusOK() {
		return false
	}
	return res.Status == 400 || res.Status == 404 || res.Status == 405 ||
		res.Status == 408 || res.Status == 422 || res.Status == 425 ||
		res.Status == 429 || res.Status >= 500
}

// signatureTamperRetryable 只重试路由/网络类错误：400 表示签名被拒绝（成功），
// 2xx 表示伪造签名被接受（失败证据），二者都不应重试。
func signatureTamperRetryable(res httpResult) bool {
	if res.Err != nil || res.Status == 0 {
		return true
	}
	if res.statusOK() {
		return false
	}
	return res.Status == 404 || res.Status == 405 || res.Status == 408 ||
		res.Status == 425 || res.Status == 429 || res.Status >= 500
}

func summarizeReplayError(res httpResult) string {
	if res.Err != nil {
		return res.Err.Error()
	}
	msg := strings.TrimSpace(errorMessage(res.Body))
	if msg == "" {
		msg = strings.TrimSpace(string(res.Body))
	}
	if msg == "" {
		return fmt.Sprintf("HTTP %d", res.Status)
	}
	return fmt.Sprintf("HTTP %d %s", res.Status, truncateText(msg, 180))
}

func signatureReplayRetryNote(attempts []string) string {
	if len(attempts) == 0 {
		return ""
	}
	return "回放重试记录：" + strings.Join(attempts, "；")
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
func evaluateTamperedReplay(res httpResult, proto model.Protocol, caseID string, note string) []CheckReport {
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
	if note != "" {
		tamperEvidence += "；" + note
		tamperReason += "；" + note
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
