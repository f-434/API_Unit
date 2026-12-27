package cachehit

import (
	"net/http"
	"strings"
)

// rawResponseHeaders 按 HTTP 报文格式输出完整响应头，保留所有头字段与值，
// 不做筛选、提取或改写。
func rawResponseHeaders(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	var b strings.Builder
	_ = h.Write(&b)
	return b.String()
}
