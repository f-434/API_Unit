package protocol

import (
	"strings"
	"unicode/utf8"
)

// maxStreamText 限制单次响应累积的正文/推理文本，避免不可信上游持续推流打爆内存。
const maxStreamText = 8 << 20

// appendLimited 追加文本但不超过 limit，返回是否发生截断。截断点回退到完整
// UTF-8 字符边界，避免产生非法文本。使用 Builder 避免字符串拼接的 O(n²) 复制。
func appendLimited(dst *strings.Builder, s string, limit int) bool {
	if s == "" {
		return false
	}
	remaining := limit - dst.Len()
	if remaining <= 0 {
		return true
	}
	if len(s) <= remaining {
		dst.WriteString(s)
		return false
	}
	cut := remaining
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	dst.WriteString(s[:cut])
	return true
}

func (o *Outcome) appendText(s string) {
	if appendLimited(&o.textBuf, s, maxStreamText) {
		o.Truncated = true
	}
}

func (o *Outcome) appendReasoning(s string) {
	if appendLimited(&o.reasoningBuf, s, maxStreamText) {
		o.Truncated = true
	}
}

// finalizeText 把累积的文本写入对外的 Text/Reasoning 字段。
func (o *Outcome) finalizeText() {
	o.Text = o.textBuf.String()
	o.Reasoning = o.reasoningBuf.String()
}
