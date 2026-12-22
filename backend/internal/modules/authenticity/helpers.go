package authenticity

import (
	"encoding/json"
	"fmt"
	"strings"
)

func parseArgs(raw string) map[string]any {
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) == nil {
		return m
	}
	return map[string]any{}
}

func parseArgsValue(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, _ := json.Marshal(v)
	return parseArgs(string(raw))
}

func boolStatus(ok bool, failEvidence, passEvidence string) string {
	if ok {
		return StatusPass
	}
	return StatusFail
}

func httpEvidence(res httpResult) string {
	if res.Err != nil {
		return "网络错误: " + res.Err.Error()
	}
	return fmt.Sprintf("HTTP %d %s", res.Status, truncateText(strings.TrimSpace(string(res.Body)), 300))
}

func appendFallback(existing, extra string) string {
	if existing == "" {
		return extra
	}
	return existing + "；" + extra
}
