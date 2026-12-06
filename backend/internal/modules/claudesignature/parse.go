package claudesignature

import (
	"fmt"
	"strings"
)

// ParseInput 是一个待解析的签名。Label 用于在批量结果中定位来源，
// 留空时由 ParseSignatures 生成默认序号。
type ParseInput struct {
	Label     string `json:"label,omitempty"`
	Signature string `json:"signature"`
}

// ParseResult 是单个签名的离线解析结果。解析失败时 Signature 为空，
// Error 记录原因；成功时 Error 为空。
type ParseResult struct {
	Label     string         `json:"label"`
	Signature *SignatureInfo `json:"signature,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// ParseSummary 汇总一次批量解析的成功与失败数量。
type ParseSummary struct {
	Total  int `json:"total"`
	OK     int `json:"ok"`
	Failed int `json:"failed"`
}

// ParseResponse 是离线解析接口的完整响应。
type ParseResponse struct {
	Items   []ParseResult `json:"items"`
	Summary ParseSummary  `json:"summary"`
}

// ParseSignatures 批量解析签名，单个失败不会中断其余项。
// 它复用采样路径的 analyzeSignature；离线输入只有签名本身，拿不到响应块类型，
// 因此解析成功的项按 thinking 标记。redacted_thinking 的 data 不是 protobuf
// 签名，仍会按解析失败返回，与脚本 --parse 的边界一致。
func ParseSignatures(inputs []ParseInput) ParseResponse {
	out := ParseResponse{Items: make([]ParseResult, 0, len(inputs))}
	for i, in := range inputs {
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		signature := strings.TrimSpace(in.Signature)
		if signature == "" {
			out.Items = append(out.Items, ParseResult{Label: label, Error: "签名为空"})
			out.Summary.Failed++
			continue
		}
		info, err := analyzeSignature(signature, label)
		if err != nil {
			out.Items = append(out.Items, ParseResult{Label: label, Error: err.Error()})
			out.Summary.Failed++
			continue
		}
		if info.BlockType == "" {
			info.BlockType = "thinking"
		}
		out.Items = append(out.Items, ParseResult{Label: label, Signature: info})
		out.Summary.OK++
	}
	out.Summary.Total = len(out.Items)
	return out
}
