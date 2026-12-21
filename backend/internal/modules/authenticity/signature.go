package authenticity

import (
	"fmt"
	"strings"

	"apiunit/internal/model"
)

// runGeminiSignature verifies that a Gemini thought signature is not merely
// present but enforced by the upstream:
//
//  1. ask the model to call a function and capture the functionCall part with
//     its thoughtSignature;
//  2. replay the same call with the real signature + a functionResponse. A
//     real endpoint accepts it and uses the tool result;
//  3. replay with a deliberately corrupted signature. A real Gemini endpoint
//     returns 4xx because the signature cannot be validated. A relay that
//     ignores signatures typically returns 200.
func (r *modelRun) runGeminiSignature() {
	first, res1 := r.geminiSignatureFirst()
	r.observe(res1)
	funcOK := first.Name == "check_flight" && strings.EqualFold(argString(first.Args, "flight"), "AA100")
	partSig := first.PartSignature
	replaySig := first.Signature
	checks := []CheckReport{
		{
			ID: "SG1", Group: GroupSignature, Name: "签名探针第 1 轮请求成功",
			Status: boolStatus(res1.Err == nil && res1.statusOK(), httpEvidence(res1), fmt.Sprintf("HTTP %d", res1.Status)),
			Weight: WeightHard, Evidence: httpEvidence(res1), CaseID: "sig.gemini.turn1",
			DurationMs: int64(res1.LatencyMs),
		},
		{
			ID: "SG2", Group: GroupSignature, Name: "实际产生 check_flight 工具调用",
			Status: boolStatus(funcOK, "未产生 check_flight(AA100) 调用", "check_flight(AA100)"),
			Weight: WeightCapability, Evidence: fmt.Sprintf("name=%q args=%v", first.Name, first.Args), CaseID: "sig.gemini.turn1",
		},
		{
			ID: "SG3", Group: GroupSignature, Name: "functionCall 携带 thoughtSignature",
			Status: boolStatus(strings.TrimSpace(partSig) != "", "functionCall 没有 thoughtSignature", "存在 thoughtSignature"),
			Weight: WeightCapability, Evidence: fmt.Sprintf("signature_len=%d", len(partSig)), CaseID: "sig.gemini.turn1",
		},
		{
			ID: "SG3b", Group: GroupSignature, Name: "thoughtSignature 格式合理",
			Status: signatureFormatStatus(partSig), Weight: WeightMetadata,
			Evidence: fmt.Sprintf("signature_len=%d", len(partSig)), CaseID: "sig.gemini.turn1",
		},
	}
	if signatureUnsupported(res1) {
		for i := range checks {
			checks[i].Status = StatusNA
			checks[i].Evidence = "上游声明不支持 function calling / includeThoughts: " + truncateText(strings.TrimSpace(string(res1.Body)), 240)
		}
		r.add(checks...)
		r.record(res1, "sig.gemini.turn1", "思维签名：第 1 轮", GroupSignature, "", checks...)
		return
	}
	r.add(checks...)
	r.record(res1, "sig.gemini.turn1", "思维签名：第 1 轮工具调用", GroupSignature, "", checks...)

	if !funcOK || strings.TrimSpace(replaySig) == "" {
		r.add(CheckReport{
			ID: "SG6", Group: GroupSignature, Name: "伪造 thoughtSignature 应被上游拒绝",
			Status: StatusNA, Weight: WeightHard, CaseID: "sig.gemini.turn1",
			Evidence: "未拿到真实 signature，无法执行伪造回放",
		})
		return
	}

	// Valid replay: the upstream must accept the real signature and consume the
	// functionResponse.
	validRes := r.geminiSignatureReplay(replaySig)
	r.observe(validRes)
	validParsed := parseGemini(validRes.Body)
	r.captureGemini(validParsed)
	validChecks := evaluateValidReplay(validRes, r.lastText, "sig.gemini.turn2.valid")
	r.add(validChecks...)
	r.record(validRes, "sig.gemini.turn2.valid", "思维签名：真实 signature 回放", GroupSignature, r.lastText, validChecks...)
	if validRes.Err != nil || !validRes.statusOK() {
		r.add(replayFailedTamperCheck(model.ProtocolGemini, "sig.gemini.turn2.tamper"))
		return
	}

	// Tampered replay: a genuine Gemini validates the signature and rejects it.
	tamperRes := r.geminiSignatureReplay("xxxxxxxxxxxx")
	r.observe(tamperRes)
	tamperChecks := evaluateTamperedReplay(tamperRes, model.ProtocolGemini, "sig.gemini.turn2.tamper")
	r.add(tamperChecks...)
	r.record(tamperRes, "sig.gemini.turn2.tamper", "思维签名：伪造 signature 回放", GroupSignature, "", tamperChecks...)
}

type signatureCall struct {
	Name          string
	Args          map[string]any
	Signature     string // 实际用于回放的签名（functionCall 缺失时可用同响应 sibling thought 签名）
	PartSignature string // functionCall part 本身携带的签名，用于 SG3 判定
}

func (r *modelRun) geminiSignatureFirst() (signatureCall, httpResult) {
	contents := []any{map[string]any{
		"role":  "user",
		"parts": []any{map[string]any{"text": "查一下航班 AA100 的状态"}},
	}}
	body := geminiSignatureBody(contents)
	res := r.postWithRetry(r.ctx, r.endpoint, r.headers, body, r.timeout())
	parsed := parseGemini(res.Body)
	r.captureGemini(parsed)
	if len(parsed.FunctionCalls) == 0 {
		return signatureCall{}, res
	}
	call := parsed.FunctionCalls[0]
	args := parseArgsValue(call.Args)
	partSig := call.Signature
	replaySig := partSig
	if replaySig == "" && len(parsed.ThoughtSignatures) > 0 {
		// Some Gemini versions attach the signature to a sibling thought part.
		// Fall back to that signature only for replay; SG3 reports the exact
		// functionCall part separately.
		replaySig = parsed.ThoughtSignatures[0]
	}
	return signatureCall{Name: call.Name, Args: args, Signature: replaySig, PartSignature: partSig}, res
}

func (r *modelRun) geminiSignatureReplay(signature string) httpResult {
	contents := []any{
		map[string]any{
			"role":  "user",
			"parts": []any{map[string]any{"text": "查一下航班 AA100 的状态"}},
		},
		map[string]any{
			"role": "model",
			"parts": []any{map[string]any{
				"functionCall":     map[string]any{"name": "check_flight", "args": map[string]any{"flight": "AA100"}},
				"thoughtSignature": signature,
			}},
		},
		map[string]any{
			"role": "user",
			"parts": []any{map[string]any{
				"functionResponse": map[string]any{
					"name":     "check_flight",
					"response": map[string]any{"status": "delayed", "departure_time": "12 PM"},
				},
			}},
		},
	}
	return r.postWithRetry(r.ctx, r.endpoint, r.headers, geminiSignatureBody(contents), r.timeout())
}

func geminiSignatureBody(contents []any) map[string]any {
	return map[string]any{
		"contents": contents,
		"tools": []any{map[string]any{
			"functionDeclarations": []any{map[string]any{
				"name":        "check_flight",
				"description": "查询航班状态",
				"parameters": map[string]any{
					"type":       "OBJECT",
					"properties": map[string]any{"flight": map[string]any{"type": "STRING"}},
					"required":   []string{"flight"},
				},
			}},
		}},
		"generationConfig": map[string]any{
			"thinkingConfig": map[string]any{"includeThoughts": true},
		},
	}
}

func signatureUnsupported(res httpResult) bool {
	if res.Status != 400 && res.Status != 422 {
		return false
	}
	s := strings.ToLower(string(res.Body))
	if !strings.Contains(s, "thinking") && !strings.Contains(s, "thought") &&
		!strings.Contains(s, "function") && !strings.Contains(s, "tool") {
		return false
	}
	for _, phrase := range []string{"not support", "unsupported", "does not support", "不支持", "unknown field", "cannot find field"} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}

func signatureFormatStatus(sig string) string {
	s := strings.TrimSpace(sig)
	if s == "" {
		return StatusNA
	}
	if len(s) < 32 {
		return StatusWarn
	}
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '+' || r == '/' || r == '=' || r == '-' || r == '_':
		default:
			return StatusWarn
		}
	}
	return StatusPass
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if v, ok := args[key]; ok {
		return fmt.Sprintf("%v", v)
	}
	return ""
}
