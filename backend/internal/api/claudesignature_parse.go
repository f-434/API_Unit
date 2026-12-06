package api

import (
	"fmt"
	"net/http"
	"strings"

	"apiunit/internal/modules/claudesignature"
)

const (
	maxParseItems     = 200
	maxParseTextBytes = 2 << 20
	maxParseSignature = 2 << 20
)

// handleClaudeSignatureParse 提供离线签名解析，等价于脚本的
// --parse / --parse-file：可直接传若干签名，也可以传一段按行分隔的文本。
func (s *Server) handleClaudeSignatureParse(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Items []claudesignature.ParseInput `json:"items"`
		Text  string                       `json:"text"`
	}
	if err := decodeLenient(r, &req, 4<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Items) > maxParseItems {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("一次最多解析 %d 个签名", maxParseItems))
		return
	}
	if len(req.Text) > maxParseTextBytes {
		apiError(w, http.StatusBadRequest, "文本过大（上限 2MB）")
		return
	}

	items := make([]claudesignature.ParseInput, 0, len(req.Items)+16)
	for _, item := range req.Items {
		if len(item.Signature) > maxParseSignature {
			apiError(w, http.StatusBadRequest, "单个签名过大（上限 2MB）")
			return
		}
		items = append(items, item)
	}

	// 逐行读取，超过上限立即拒绝，不把整段文本拆成百万个临时字符串。
	text := strings.ReplaceAll(req.Text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if text != "" {
		lineNo := 0
		for len(text) > 0 {
			lineNo++
			idx := strings.IndexByte(text, '\n')
			var line string
			if idx < 0 {
				line, text = text, ""
			} else {
				line, text = text[:idx], text[idx+1:]
			}
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if len(line) > maxParseSignature {
				apiError(w, http.StatusBadRequest, "单个签名过大（上限 2MB）")
				return
			}
			if len(items) >= maxParseItems {
				apiError(w, http.StatusBadRequest, fmt.Sprintf("一次最多解析 %d 个签名", maxParseItems))
				return
			}
			items = append(items, claudesignature.ParseInput{
				Label:     fmt.Sprintf("text:%d", lineNo),
				Signature: line,
			})
		}
	}
	if len(items) == 0 {
		apiError(w, http.StatusBadRequest, "没有可解析的签名")
		return
	}
	writeJSON(w, http.StatusOK, claudesignature.ParseSignatures(items))
}
