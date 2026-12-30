package authenticity

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"apiunit/internal/model"
	"apiunit/internal/netguard"
)

const (
	streamDefaultPrompt        = "请用英文逐行写出从 1 到 200 的每个数字的英文写法（例如 one, two, three ...），每行一个，不要省略，不要解释。"
	streamDefaultMaxTokens     = 4096
	streamDefaultTimeoutMs     = 180000
	streamDefaultMinTotalMs    = 1500
	streamDefaultBurstWindowMs = 150
	streamDefaultCount         = 3
	streamCaseID               = "stream.sse"
	streamCaptureLimit         = 1 << 20
	streamMaxReadBytes         = 8 << 20
	streamMaxEvents            = 20000
	streamTimelineMaxPoints    = 1000
)

// DefaultStreamConfig 返回与后端校验一致的流式响应检测默认参数。
func DefaultStreamConfig() StreamConfig {
	return StreamConfig{
		Prompt:        streamDefaultPrompt,
		MaxTokens:     streamDefaultMaxTokens,
		TimeoutMs:     streamDefaultTimeoutMs,
		MinTotalMs:    streamDefaultMinTotalMs,
		BurstWindowMs: streamDefaultBurstWindowMs,
		Count:         streamDefaultCount,
	}
}

func normalizeStreamConfig(c *StreamConfig) error {
	prompt := strings.TrimSpace(c.Prompt)
	if prompt == "" {
		prompt = streamDefaultPrompt
	}
	if len([]rune(prompt)) > 4000 {
		return fmt.Errorf("流式检测提示词不能超过 4000 个字符")
	}
	c.Prompt = prompt
	if c.MaxTokens <= 0 {
		c.MaxTokens = streamDefaultMaxTokens
	}
	if c.MaxTokens < 256 || c.MaxTokens > 16384 {
		return fmt.Errorf("流式检测输出上限必须在 256-16384 之间")
	}
	if c.TimeoutMs <= 0 {
		c.TimeoutMs = streamDefaultTimeoutMs
	}
	if c.TimeoutMs < 1000 || c.TimeoutMs > 900000 {
		return fmt.Errorf("流式检测超时必须在 1-900 秒之间")
	}
	if c.MinTotalMs <= 0 {
		c.MinTotalMs = streamDefaultMinTotalMs
	}
	if c.MinTotalMs > 600000 {
		return fmt.Errorf("流式检测最短判定时长不能超过 600 秒")
	}
	if c.BurstWindowMs <= 0 {
		c.BurstWindowMs = streamDefaultBurstWindowMs
	}
	if c.BurstWindowMs < 10 || c.BurstWindowMs > 60000 {
		return fmt.Errorf("流式检测到达批次窗口必须在 0.01-60 秒之间")
	}
	if c.Count == 0 {
		c.Count = streamDefaultCount
	}
	if c.Count < 1 || c.Count > 10 {
		return fmt.Errorf("流式检测次数必须在 1-10 之间")
	}
	return nil
}

func (r *modelRun) streamConfig() StreamConfig {
	cfg := r.cfg.Stream
	_ = normalizeStreamConfig(&cfg)
	return cfg
}

type streamEvent struct {
	Name string
	Data string
	AtMs float64
}

type streamHTTPResult struct {
	Status       int
	Header       http.Header
	ContentType  string
	Endpoint     string
	RequestJSON  string
	ResponseJSON string
	HeaderMs     float64
	TotalMs      float64
	LatencyMs    float64
	Events       []streamEvent
	Truncated    bool
	LimitReached bool
	Err          error
	ReadErr      error
}

type streamAnalysis struct {
	EventCount     int
	Malformed      int
	ContentChunks  int
	ContentRunes   int
	ContentTimes   []float64
	ContentText    string
	FirstEventMs   float64
	LastEventMs    float64
	MessageID      string
	Model          string
	FinishReason   string
	Terminal       bool
	DoneSeen       bool
	Usage          usageInfo
	Summary        string
	HardViolations []string
	Warnings       []string
}

type streamEvaluation struct {
	Checks     []CheckReport
	Output     string
	Meta       map[string]any
	Usage      usageInfo
	MessageID  string
	Model      string
	Finish     string
	RunError   string
	Suspicious bool
}

func (r *modelRun) streamTimeout(cfg StreamConfig) time.Duration {
	if cfg.TimeoutMs > 0 {
		return time.Duration(cfg.TimeoutMs) * time.Millisecond
	}
	return r.timeout()
}

func (r *modelRun) streamHeaders(endpoint string) map[string]string {
	h := authHeaders(r.job.target, r.job.spec, r.protocolName, endpoint)
	h["Accept"] = "text/event-stream"
	h["Cache-Control"] = "no-cache"
	// Vertex AI 原生端点使用 OAuth access token（Authorization: Bearer），
	// 不接受 AI Studio 的 x-goog-api-key。
	if r.protocolName == model.ProtocolGemini && isVertexURL(endpoint) {
		key := strings.TrimSpace(r.job.target.APIKey)
		delete(h, "x-goog-api-key")
		if key != "" {
			h["Authorization"] = bearerValue(key)
		}
	}
	return h
}

func (r *modelRun) streamRequestBody(cfg StreamConfig) map[string]any {
	switch r.protocolName {
	case model.ProtocolClaude:
		body := claudeBody(r.job.model, []any{
			map[string]any{"role": "user", "content": cfg.Prompt},
		}, "", RequestConfig{MaxTokens: cfg.MaxTokens})
		body["stream"] = true
		return body
	case model.ProtocolGemini:
		body := geminiBody(r.job.model, []any{
			map[string]any{
				"role":  "user",
				"parts": []any{map[string]any{"text": cfg.Prompt}},
			},
		}, RequestConfig{MaxTokens: cfg.MaxTokens})
		return body
	default:
		body := openAIChatBody(r.job.model, []any{
			map[string]any{"role": "user", "content": cfg.Prompt},
		}, RequestConfig{MaxTokens: cfg.MaxTokens})
		body["stream"] = true
		body["stream_options"] = map[string]any{"include_usage": true}
		return body
	}
}

func streamElapsedMs(start, at time.Time) float64 {
	return float64(at.Sub(start).Microseconds()) / 1000.0
}

func roundMs(v float64) float64 {
	return math.Round(v*10) / 10
}

// formatSeconds 把毫秒格式化成秒，供报告证据展示。
func formatSeconds(ms float64) string {
	s := ms / 1000
	if s < 1 {
		return fmt.Sprintf("%.3fs", s)
	}
	return fmt.Sprintf("%.2fs", s)
}

// compactTimelineMs 保留每个内容块的到达时间用于前端时间线，超过上限时均匀抽样。
func compactTimelineMs(times []float64, max int) []float64 {
	if len(times) == 0 {
		return []float64{}
	}
	if max <= 0 || len(times) <= max {
		return append([]float64(nil), times...)
	}
	if max == 1 {
		return []float64{times[0]}
	}
	out := make([]float64, 0, max)
	step := float64(len(times)-1) / float64(max-1)
	for i := 0; i < max; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx >= len(times) {
			idx = len(times) - 1
		}
		out = append(out, times[idx])
	}
	return out
}

// postStreamOnce 以流式方式读取一次请求，记录每个 SSE 事件的到达时间。
// 与 r.do 不同，这里不会等待响应体全部读完，而是边读边解析，以便判断
// 上游是否真的逐块发送。
func (r *modelRun) postStreamOnce(ctx context.Context, endpoint string, headers map[string]string, body any, timeout time.Duration) streamHTTPResult {
	out := streamHTTPResult{Endpoint: endpoint}
	if err := netguard.CheckURL(endpoint); err != nil {
		out.Err = err
		return out
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		out.Err = err
		return out
	}
	out.RequestJSON = string(rawBody)
	start := time.Now()
	actx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		actx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(actx, http.MethodPost, endpoint, strings.NewReader(string(rawBody)))
	if err != nil {
		out.Err = err
		return out
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "text/event-stream")
	}
	req.Header.Set("User-Agent", "apiunit-authenticity/1.0")
	resp, err := rawClient.Do(req)
	out.HeaderMs = streamElapsedMs(start, time.Now())
	if err != nil {
		out.Err = err
		out.TotalMs = out.HeaderMs
		out.LatencyMs = out.HeaderMs
		return out
	}
	defer resp.Body.Close()
	out.Status = resp.StatusCode
	out.Header = resp.Header
	out.ContentType = resp.Header.Get("Content-Type")

	limit := int64(streamCaptureLimit)
	if max := r.cfg.Thresholds.MaxResponseBytes; max > 0 && max < limit {
		limit = max
	}
	var raw strings.Builder
	truncated := false
	addRaw := func(s string) {
		if truncated || s == "" {
			return
		}
		if int64(raw.Len())+int64(len(s)) > limit {
			allow := limit - int64(raw.Len())
			if allow > 0 {
				raw.WriteString(s[:allow])
			}
			truncated = true
			return
		}
		raw.WriteString(s)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		overLimit := int64(len(data)) > limit
		if overLimit {
			data = data[:limit]
		}
		addRaw(string(data))
		if overLimit {
			truncated = true
		}
		if readErr != nil && out.ReadErr == nil {
			out.ReadErr = readErr
		}
		out.ResponseJSON = raw.String()
		out.TotalMs = streamElapsedMs(start, time.Now())
		out.LatencyMs = out.TotalMs
		out.Truncated = truncated
		return out
	}

	// 用 LimitedReader 同时约束单行与总读取量，避免异常上游无视 max_tokens
	// 持续吐流导致内存或 CPU 耗尽。
	limited := &io.LimitedReader{R: resp.Body, N: streamMaxReadBytes + 1}
	br := bufio.NewReaderSize(limited, 64*1024)
	readBytes := int64(0)
	var eventName string
	var dataLines []string
	flush := func(at time.Time) {
		if eventName == "" && len(dataLines) == 0 {
			return
		}
		if len(out.Events) >= streamMaxEvents {
			out.LimitReached = true
			eventName = ""
			dataLines = dataLines[:0]
			return
		}
		out.Events = append(out.Events, streamEvent{
			Name: eventName,
			Data: strings.Join(dataLines, "\n"),
			AtMs: roundMs(streamElapsedMs(start, at)),
		})
		eventName = ""
		dataLines = dataLines[:0]
	}
	for {
		line, rerr := br.ReadString('\n')
		if len(line) > 0 {
			readBytes += int64(len(line))
			if readBytes > streamMaxReadBytes {
				out.LimitReached = true
				break
			}
			addRaw(line)
			trimmed := strings.TrimRight(line, "\r\n")
			switch {
			case trimmed == "":
				flush(time.Now())
			case strings.HasPrefix(trimmed, ":"):
				// SSE 注释/心跳行，仅保留原始响应。
			default:
				field, value, found := strings.Cut(trimmed, ":")
				if !found {
					field, value = trimmed, ""
				}
				value = strings.TrimPrefix(value, " ")
				switch field {
				case "event":
					eventName = value
				case "data":
					dataLines = append(dataLines, value)
				}
			}
			if out.LimitReached {
				break
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				flush(time.Now())
			} else {
				out.ReadErr = rerr
			}
			break
		}
	}
	out.ResponseJSON = raw.String()
	out.TotalMs = streamElapsedMs(start, time.Now())
	out.LatencyMs = out.TotalMs
	out.Truncated = truncated || out.LimitReached
	return out
}

// streamAuthFailureBody 在通用鉴权判断之外再覆盖常见 400 鉴权文案。
func streamAuthFailureBody(body []byte) bool {
	if isAuthFailureBody(body) {
		return true
	}
	low := strings.ToLower(string(body))
	for _, kw := range []string{
		"incorrect api key", "invalid api key", "api key", "api_key",
		"authentication", "unauthorized", "permission denied", "access denied",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func streamModelNotFoundBody(low string) bool {
	return strings.Contains(low, "model_not_found") ||
		(strings.Contains(low, "model") && (strings.Contains(low, "not found") || strings.Contains(low, "does not exist") || strings.Contains(low, "not exist")))
}

// streamOptionsFallbackAllowed 判断 400/422 是否适合去掉可选的
// stream_options 再试一次。明确是鉴权、模型不存在或无关参数错误的请求
// 不回退，避免掩盖真实配置问题或多发一次请求。
func streamOptionsFallbackAllowed(body []byte) bool {
	if streamAuthFailureBody(body) {
		return false
	}
	low := strings.ToLower(string(body))
	if streamModelNotFoundBody(low) {
		return false
	}
	if strings.Contains(low, "stream_options") || strings.Contains(low, "include_usage") {
		return true
	}
	for _, kw := range []string{
		"invalid request body", "unknown parameter", "unrecognized",
		"extra inputs", "unexpected parameter", "invalid parameter",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func (r *modelRun) postStreamWithRetry(ctx context.Context, endpoint string, headers map[string]string, body map[string]any, timeout time.Duration) streamHTTPResult {
	attempts := r.cfg.Retry.MaxRetries + 1
	if attempts < 1 {
		attempts = 1
	}
	var last streamHTTPResult
	streamOptRetried := false
	for i := 1; i <= attempts; i++ {
		last = r.postStreamOnce(ctx, endpoint, headers, body, timeout)
		r.pendingStreamAttempts = append(r.pendingStreamAttempts, last)
		if ctx.Err() != nil {
			return last
		}
		// 旧版 Azure api-version 或部分兼容网关不接受 stream_options，
		// 去掉后立即重试一次，不占用普通重试预算。
		if last.Err == nil && !streamOptRetried && (last.Status == http.StatusBadRequest || last.Status == http.StatusUnprocessableEntity) {
			if _, ok := body["stream_options"]; ok && streamOptionsFallbackAllowed([]byte(last.ResponseJSON)) {
				delete(body, "stream_options")
				streamOptRetried = true
				i--
				continue
			}
		}
		netErr := last.Err != nil || last.ReadErr != nil
		if last.Err == nil {
			if (last.Status == http.StatusTooManyRequests && r.cfg.Retry.RetryOn429) ||
				(last.Status >= 500 && r.cfg.Retry.RetryOn5xx) ||
				(last.Status == http.StatusRequestTimeout && r.cfg.Retry.RetryOn5xx) {
				// retry
			} else if !netErr || !r.cfg.Retry.RetryOnNetwork {
				return last
			}
		} else if !r.cfg.Retry.RetryOnNetwork {
			return last
		}
		if i == attempts {
			break
		}
		delay := time.Duration(r.cfg.Retry.BackoffMs) * time.Millisecond
		for k := 1; k < i; k++ {
			delay *= 2
			if delay > time.Duration(r.cfg.Retry.MaxBackoffMs)*time.Millisecond {
				delay = time.Duration(r.cfg.Retry.MaxBackoffMs) * time.Millisecond
				break
			}
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return last
		}
	}
	return last
}

type streamAttempt struct {
	index int
	res   streamHTTPResult
	ev    streamEvaluation
}

var streamCheckDefs = []struct {
	id   string
	name string
}{
	{"SF1", "流式传输为 SSE 事件流"},
	{"SF2", "流式事件字段符合官方规范"},
	{"SF3", "回答内容按增量分块返回"},
	{"SF4", "流式事件到达时间分布正常"},
}

func streamCheckName(id string) string {
	for _, def := range streamCheckDefs {
		if def.id == id {
			return def.name
		}
	}
	return id
}

func (r *modelRun) runStreamCheck() {
	cfg := r.streamConfig()
	count := cfg.Count
	if count <= 0 {
		count = streamDefaultCount
	}
	endpoint, err := resolveStreamEndpoint(r.job.target, r.job.spec, r.protocolName, r.job.model)
	if err != nil {
		reason := "流式端点解析失败: " + err.Error()
		r.setRunError(reason)
		r.add(CheckReport{
			ID: "SF1", Group: GroupStream, Name: streamCheckName("SF1"),
			Status: StatusFail, Weight: WeightHard, CaseID: streamCaseID,
			Evidence: reason,
		})
		r.add(
			streamNA("SF2", streamCheckName("SF2"), "流式端点解析失败"),
			streamNA("SF3", streamCheckName("SF3"), "流式端点解析失败"),
			streamNA("SF4", streamCheckName("SF4"), "流式端点解析失败"),
		)
		return
	}
	headers := r.streamHeaders(endpoint)
	attempts := make([]streamAttempt, 0, count)
	stopReason := ""
	for i := 1; i <= count; i++ {
		if r.ctx.Err() != nil {
			stopReason = "运行取消"
			break
		}
		if count > 1 {
			r.stage(fmt.Sprintf("流式响应检测 %d/%d", i, count))
		}
		body := r.streamRequestBody(cfg)
		res := r.postStreamWithRetry(r.ctx, endpoint, headers, body, r.streamTimeout(cfg))
		ev := evaluateStream(r.protocolName, res, cfg)
		caseID := fmt.Sprintf("%s.%d", streamCaseID, i)
		if ev.Meta == nil {
			ev.Meta = map[string]any{}
		}
		ev.Meta["streamIndex"] = i
		ev.Meta["streamTotal"] = count
		ev.Meta["streamPrompt"] = cfg.Prompt
		if ev.RunError != "" && i < count {
			ev.Meta["streamStoppedEarly"] = true
		}
		for j := range ev.Checks {
			ev.Checks[j].CaseID = caseID
		}
		r.recordStreamItem(res, endpoint, ev, caseID, fmt.Sprintf("流式响应检测（第 %d/%d 次）", i, count))
		attempts = append(attempts, streamAttempt{index: i, res: res, ev: ev})
		if ev.RunError != "" {
			r.setRunError(ev.RunError)
			if r.ctx.Err() != nil {
				stopReason = "运行取消"
			} else {
				stopReason = "执行错误"
			}
			break
		}
	}
	if r.ctx.Err() != nil && len(attempts) < count && stopReason == "" {
		stopReason = "运行取消"
	}
	if len(attempts) == 0 {
		reason := "流式检测未执行任何请求"
		if stopReason != "" {
			reason += "（" + stopReason + "）"
		}
		r.add(
			CheckReport{ID: "SF1", Group: GroupStream, Name: streamCheckName("SF1"), Status: StatusFail, Weight: WeightHard, CaseID: streamCaseID, Evidence: reason},
			streamNA("SF2", streamCheckName("SF2"), reason),
			streamNA("SF3", streamCheckName("SF3"), reason),
			streamNA("SF4", streamCheckName("SF4"), reason),
		)
		return
	}
	checks, suspicious := aggregateStreamChecks(attempts, cfg, count, stopReason)
	r.streamSuspicious = suspicious
	r.add(checks...)
}

func aggregateStreamChecks(attempts []streamAttempt, cfg StreamConfig, configuredCount int, stopReason string) ([]CheckReport, bool) {
	suspicious := false
	totalDuration := int64(0)
	for _, a := range attempts {
		if a.ev.Suspicious {
			suspicious = true
		}
		totalDuration += int64(a.res.TotalMs)
	}
	out := make([]CheckReport, 0, len(streamCheckDefs))
	for _, def := range streamCheckDefs {
		statuses := make([]string, 0, len(attempts))
		details := make([]streamAttemptCheck, 0, len(attempts))
		for _, a := range attempts {
			c := findStreamCheck(a.ev.Checks, def.id)
			if c == nil {
				continue
			}
			statuses = append(statuses, c.Status)
			details = append(details, streamAttemptCheck{index: a.index, check: *c})
		}
		status := aggregateStreamStatus(statuses)
		evidence := aggregateStreamEvidence(def.id, status, details, attempts, configuredCount, stopReason)
		caseID := ""
		if len(details) > 0 {
			caseID = details[0].check.CaseID
		}
		out = append(out, CheckReport{
			ID: def.id, Group: GroupStream, Name: def.name,
			Status: status, Weight: WeightHard, Evidence: evidence,
			CaseID: caseID, DurationMs: totalDuration,
		})
	}
	return out, suspicious
}

type streamAttemptCheck struct {
	index int
	check CheckReport
}

func findStreamCheck(checks []CheckReport, id string) *CheckReport {
	for i := range checks {
		if checks[i].ID == id {
			return &checks[i]
		}
	}
	return nil
}

func aggregateStreamStatus(statuses []string) string {
	if len(statuses) == 0 {
		return StatusNA
	}
	allNA := true
	anyFail, anyWarn, anyNA := false, false, false
	for _, s := range statuses {
		if s != StatusNA {
			allNA = false
		}
		switch s {
		case StatusFail:
			anyFail = true
		case StatusWarn:
			anyWarn = true
		case StatusNA:
			anyNA = true
		}
	}
	if allNA {
		return StatusNA
	}
	if anyFail {
		return StatusFail
	}
	if anyWarn || anyNA {
		return StatusWarn
	}
	return StatusPass
}

func streamStatusLabel(s string) string {
	switch s {
	case StatusPass:
		return "通过"
	case StatusFail:
		return "失败"
	case StatusWarn:
		return "警告"
	case StatusNA:
		return "N/A"
	}
	return s
}

func aggregateStreamEvidence(id, status string, details []streamAttemptCheck, attempts []streamAttempt, configuredCount int, stopReason string) string {
	if configuredCount == 1 && len(attempts) == 1 && len(details) == 1 {
		return details[0].check.Evidence
	}
	stopNote := ""
	if len(attempts) < configuredCount && stopReason != "" {
		stopNote = fmt.Sprintf("实际执行 %d/%d 次，后续请求因%s已停止", len(attempts), configuredCount, stopReason)
	}
	if status == StatusPass {
		summary := streamPassSummary(id, attempts, configuredCount)
		notes := make([]string, 0, 2)
		if stopNote != "" {
			notes = append(notes, stopNote)
		}
		for _, d := range details {
			if strings.Contains(d.check.Evidence, "已截断") {
				notes = append(notes, fmt.Sprintf("第 %d/%d 次：原始响应已截断", d.index, configuredCount))
			}
		}
		if len(notes) > 0 {
			summary += "；" + strings.Join(notes, "；")
		}
		return summary
	}
	passCount, failCount, warnCount, naCount := 0, 0, 0, 0
	for _, d := range details {
		switch d.check.Status {
		case StatusPass:
			passCount++
		case StatusFail:
			failCount++
		case StatusWarn:
			warnCount++
		case StatusNA:
			naCount++
		}
	}
	parts := make([]string, 0, len(details)+2)
	if len(attempts) < configuredCount {
		parts = append(parts, fmt.Sprintf("已执行 %d/%d 次（通过 %d，失败 %d，警告 %d，N/A %d）",
			len(attempts), configuredCount, passCount, failCount, warnCount, naCount))
	} else {
		parts = append(parts, fmt.Sprintf("%d 次结果：通过 %d，失败 %d，警告 %d，N/A %d",
			configuredCount, passCount, failCount, warnCount, naCount))
	}
	if stopNote != "" {
		parts = append(parts, stopNote)
	}
	for _, d := range details {
		if d.check.Status == StatusPass {
			continue
		}
		parts = append(parts, fmt.Sprintf("第 %d/%d 次（%s）：%s",
			d.index, configuredCount, streamStatusLabel(d.check.Status), truncateText(d.check.Evidence, 500)))
	}
	return strings.Join(parts, "；")
}

func streamMetricBool(ev streamEvaluation, key string) (bool, bool) {
	metrics, ok := ev.Meta["streamMetrics"].(map[string]any)
	if !ok || metrics == nil {
		return false, false
	}
	v, ok := metrics[key].(bool)
	return v, ok
}

func streamPassSummary(id string, attempts []streamAttempt, configuredCount int) string {
	n := len(attempts)
	eventCounts := make([]float64, 0, n)
	contentChunks := make([]float64, 0, n)
	contentRunes := make([]float64, 0, n)
	ttfts := make([]float64, 0, n)
	spans := make([]float64, 0, n)
	totals := make([]float64, 0, n)
	batches := make([]float64, 0, n)
	maxGaps := make([]float64, 0, n)
	usableTiming := 0
	for _, a := range attempts {
		appendMetric := func(dst *[]float64, key string) {
			if v, ok := streamMetricNumber(a.ev, key); ok {
				*dst = append(*dst, v)
			}
		}
		appendMetric(&eventCounts, "eventCount")
		appendMetric(&contentChunks, "contentChunks")
		appendMetric(&contentRunes, "contentRunes")
		appendMetric(&ttfts, "ttftMs")
		appendMetric(&spans, "spanMs")
		appendMetric(&totals, "totalMs")
		appendMetric(&batches, "bursts")
		appendMetric(&maxGaps, "maxGapMs")
		if usable, ok := streamMetricBool(a.ev, "timingUsable"); ok && usable {
			usableTiming++
		}
	}
	switch id {
	case "SF1":
		return fmt.Sprintf("%d/%d 次返回 SSE 事件流；事件数 %s", n, configuredCount, streamRangeCount(eventCounts))
	case "SF2":
		return fmt.Sprintf("%d/%d 次流式字段与终止标记符合规范；事件数 %s", n, configuredCount, streamRangeCount(eventCounts))
	case "SF3":
		return fmt.Sprintf("%d/%d 次分块正常；内容块数 %s；字符数 %s",
			n, configuredCount, streamRangeCount(contentChunks), streamRangeCount(contentRunes))
	case "SF4":
		prefix := fmt.Sprintf("%d/%d 次时间分布正常", n, configuredCount)
		if _, ok := streamMetricBool(attempts[0].ev, "timingUsable"); ok {
			switch {
			case usableTiming == 0:
				prefix = fmt.Sprintf("%d/%d 次总耗时低于判定阈值，时间分布未评估（仅供参考）", n, configuredCount)
			case usableTiming < n:
				prefix = fmt.Sprintf("%d/%d 次时间分布正常，%d 次总耗时低于判定阈值未评估（仅供参考）", n, configuredCount, n-usableTiming)
			}
		}
		return fmt.Sprintf("%s；TTFT %s；首末内容跨度 %s；总耗时 %s；到达批次 %s；最大间隔 %s",
			prefix, streamRangeSeconds(ttfts), streamRangeSeconds(spans), streamRangeSeconds(totals),
			streamRangeCount(batches), streamRangeSeconds(maxGaps))
	}
	return fmt.Sprintf("%d/%d 次通过", n, configuredCount)
}

func streamMetricNumber(ev streamEvaluation, key string) (float64, bool) {
	metrics, ok := ev.Meta["streamMetrics"].(map[string]any)
	if !ok || metrics == nil {
		return 0, false
	}
	switch v := metrics[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func streamRangeCount(vals []float64) string {
	if len(vals) == 0 {
		return "-"
	}
	minV, maxV := vals[0], vals[0]
	for _, v := range vals[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if minV == maxV {
		return fmt.Sprintf("%.0f", minV)
	}
	return fmt.Sprintf("%.0f–%.0f", minV, maxV)
}

func streamRangeSeconds(vals []float64) string {
	if len(vals) == 0 {
		return "-"
	}
	minV, maxV := vals[0], vals[0]
	for _, v := range vals[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if minV == maxV {
		return formatSeconds(minV)
	}
	return formatSeconds(minV) + "–" + formatSeconds(maxV)
}

func evaluateStream(proto model.Protocol, res streamHTTPResult, cfg StreamConfig) streamEvaluation {
	out := streamEvaluation{}
	sf1 := CheckReport{
		ID: "SF1", Group: GroupStream, Name: "流式传输为 SSE 事件流",
		Weight: WeightHard, CaseID: streamCaseID, DurationMs: int64(res.TotalMs),
	}
	// 1. 网络/HTTP 错误。
	if res.Err != nil {
		sf1.Status = StatusFail
		sf1.Evidence = "流式请求网络错误: " + truncateText(res.Err.Error(), 300)
		out.RunError = sf1.Evidence
		out.Meta = streamEarlyMeta(res, cfg, sf1.Evidence, false)
		out.Checks = append(out.Checks, sf1)
		out.Checks = append(out.Checks, streamNA("SF2", "流式事件字段符合官方规范", "流式请求未成功"),
			streamNA("SF3", "回答内容按增量分块返回", "流式请求未成功"),
			streamNA("SF4", "流式事件到达时间分布正常", "流式请求未成功"))
		return out
	}
	if res.Status < 200 || res.Status >= 300 {
		bodyText := strings.TrimSpace(res.ResponseJSON)
		if ok, reason := streamUnsupportedReason(res.Status, bodyText); ok {
			sf1.Status = StatusNA
			sf1.Evidence = reason
			out.Meta = streamEarlyMeta(res, cfg, reason, false)
			out.Checks = append(out.Checks, sf1)
			out.Checks = append(out.Checks, streamNA("SF2", "流式事件字段符合官方规范", "上游不支持流式请求"),
				streamNA("SF3", "回答内容按增量分块返回", "上游不支持流式请求"),
				streamNA("SF4", "流式事件到达时间分布正常", "上游不支持流式请求"))
			return out
		}
		sf1.Status = StatusFail
		body := truncateText(bodyText, 300)
		if body == "" {
			body = http.StatusText(res.Status)
		}
		sf1.Evidence = fmt.Sprintf("HTTP %d %s", res.Status, body)
		out.Meta = streamEarlyMeta(res, cfg, sf1.Evidence, false)
		out.Checks = append(out.Checks, sf1)
		if res.Status == 400 && streamAuthFailureBody([]byte(res.ResponseJSON)) {
			out.RunError = "流式请求鉴权失败（HTTP 400）"
		} else if res.Status == 401 || res.Status == 403 || res.Status == 408 || res.Status == 429 || res.Status >= 500 || res.Status == 404 {
			out.RunError = fmt.Sprintf("流式请求返回 HTTP %d，无法完成检测", res.Status)
		}
		reason := fmt.Sprintf("流式请求返回 HTTP %d", res.Status)
		out.Checks = append(out.Checks, streamNA("SF2", "流式事件字段符合官方规范", reason),
			streamNA("SF3", "回答内容按增量分块返回", reason),
			streamNA("SF4", "流式事件到达时间分布正常", reason))
		return out
	}

	trimmed := strings.TrimSpace(res.ResponseJSON)
	contentType := strings.ToLower(res.ContentType)
	sseContentType := strings.Contains(contentType, "text/event-stream")

	if len(res.Events) == 0 {
		sf1.Status = StatusFail
		nonSSE := strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")
		switch {
		case nonSSE && streamJSONError(trimmed):
			sf1.Evidence = "请求 stream=true，但上游返回 2xx JSON 错误体而非 SSE 事件流: " + truncateText(trimmed, 240)
		case nonSSE:
			sf1.Evidence = "请求 stream=true，但上游返回普通 JSON 而非 SSE 事件流（疑似缓冲后一次性返回）"
			out.Suspicious = true
		default:
			sf1.Evidence = "响应未包含可解析的 SSE 事件（响应体为空或格式异常）"
		}
		out.Meta = streamEarlyMeta(res, cfg, sf1.Evidence, out.Suspicious)
		out.Checks = append(out.Checks, sf1)
		out.Checks = append(out.Checks, streamNA("SF2", "流式事件字段符合官方规范", "未返回 SSE 事件流"),
			streamNA("SF3", "回答内容按增量分块返回", "未返回 SSE 事件流"),
			streamNA("SF4", "流式事件到达时间分布正常", "未返回 SSE 事件流"))
		return out
	}

	if sseContentType {
		sf1.Status = StatusPass
		sf1.Evidence = fmt.Sprintf("Content-Type=%s；SSE 事件 %d 个", res.ContentType, len(res.Events))
	} else {
		sf1.Status = StatusWarn
		sf1.Evidence = fmt.Sprintf("响应体为 SSE，但 Content-Type=%q 不是 text/event-stream；SSE 事件 %d 个", res.ContentType, len(res.Events))
	}
	if res.Truncated && !res.LimitReached {
		sf1.Evidence += "；原始响应超过捕获上限，展示内容已截断"
	}
	out.Checks = append(out.Checks, sf1)

	var a streamAnalysis
	switch proto {
	case model.ProtocolClaude:
		a = analyzeClaudeStream(res.Events)
	case model.ProtocolGemini:
		a = analyzeGeminiStream(res.Events)
	default:
		a = analyzeOpenAIStream(res.Events)
	}
	if res.ReadErr != nil {
		a.HardViolations = append(a.HardViolations, "流读取中断: "+res.ReadErr.Error())
		out.RunError = "流式读取中断: " + res.ReadErr.Error()
	}
	if res.LimitReached {
		a.HardViolations = append(a.HardViolations, fmt.Sprintf(
			"流式响应超过解析上限（%d 字节 / %d 个事件），已提前停止读取", streamMaxReadBytes, streamMaxEvents))
	}
	if a.Malformed > 0 {
		a.Warnings = append(a.Warnings, fmt.Sprintf("%d 个 SSE 数据块不是合法 JSON", a.Malformed))
	}

	out.Output = truncateText(a.ContentText, 8000)
	out.Usage = a.Usage
	out.MessageID = a.MessageID
	out.Model = a.Model
	out.Finish = a.FinishReason

	sf2 := CheckReport{
		ID: "SF2", Group: GroupStream, Name: "流式事件字段符合官方规范",
		Weight: WeightHard, CaseID: streamCaseID,
	}
	if len(a.HardViolations) > 0 {
		sf2.Status = StatusFail
		sf2.Evidence = strings.Join(a.HardViolations, "；")
		if len(a.Warnings) > 0 {
			sf2.Evidence += "；" + strings.Join(a.Warnings, "；")
		}
	} else if len(a.Warnings) > 0 {
		sf2.Status = StatusWarn
		sf2.Evidence = strings.Join(a.Warnings, "；")
	} else {
		sf2.Status = StatusPass
	}
	if sf2.Evidence == "" {
		sf2.Evidence = a.Summary
	} else if a.Summary != "" {
		sf2.Evidence += "；" + a.Summary
	}
	out.Checks = append(out.Checks, sf2)

	firstContentMs, lastContentMs, spanMs, maxGapMs, bursts := computeStreamTiming(a.ContentTimes, cfg.BurstWindowMs)
	totalMs := res.TotalMs
	// completion_tokens 可能包含隐藏推理 token，扣除 reasoning 避免把短回答
	// 误判为“大块一次性返回”。
	visibleCompletion := a.Usage.Completion
	if proto != model.ProtocolGemini && a.Usage.Reasoning > 0 {
		// OpenAI / Claude 的 completion/output token 包含推理 token；
		// Gemini 的 thoughtsTokenCount 独立于 candidatesTokenCount，不能扣减。
		visibleCompletion -= a.Usage.Reasoning
	}
	if visibleCompletion < 0 {
		visibleCompletion = 0
	}
	substantial := a.ContentRunes >= 80 || visibleCompletion >= 100
	cleanStream := res.ReadErr == nil && !res.LimitReached && a.Terminal
	if proto == model.ProtocolOpenAI {
		cleanStream = cleanStream && a.DoneSeen && a.FinishReason != ""
	}
	structuralStrong := cleanStream && a.ContentChunks == 1 && substantial
	avgRunesPerChunk := 0
	if a.ContentChunks > 0 {
		avgRunesPerChunk = a.ContentRunes / a.ContentChunks
	}
	chunkingAnomaly := cleanStream && a.ContentChunks >= 2 && a.ContentRunes >= 300 &&
		(a.ContentChunks <= 3 || avgRunesPerChunk >= 150)
	rawTimingAnomaly := a.ContentChunks > 0 &&
		spanMs <= float64(cfg.BurstWindowMs) &&
		firstContentMs >= totalMs*0.8
	timingUsable := totalMs >= float64(cfg.MinTotalMs)
	timingAnomaly := timingUsable && rawTimingAnomaly
	timingStrong := timingAnomaly && (structuralStrong || chunkingAnomaly)

	sf3 := CheckReport{
		ID: "SF3", Group: GroupStream, Name: "回答内容按增量分块返回",
		Weight: WeightHard, CaseID: streamCaseID, DurationMs: int64(totalMs),
	}
	switch {
	case !cleanStream:
		sf3.Status = StatusNA
		sf3.Evidence = fmt.Sprintf("流未正常结束，不评估分块伪流式（已观察 %d 个内容块，约 %d 字符）", a.ContentChunks, a.ContentRunes)
	case a.ContentChunks == 0:
		sf3.Status = StatusFail
		sf3.Evidence = "流式响应中没有可解析的内容增量"
	case structuralStrong:
		sf3.Status = StatusFail
		sf3.Evidence = fmt.Sprintf("整个回答仅 1 个内容块（约 %d 字符），不符合官方流式增量返回", a.ContentRunes)
	case a.ContentChunks == 1:
		sf3.Status = StatusWarn
		sf3.Evidence = fmt.Sprintf("仅 1 个内容块，但输出较短（%d 字符），无法可靠判断", a.ContentRunes)
	case chunkingAnomaly:
		sf3.Status = StatusWarn
		sf3.Evidence = fmt.Sprintf("输出较长（%d 字符）但仅 %d 个内容块（平均每块约 %d 字符），分块偏少", a.ContentRunes, a.ContentChunks, avgRunesPerChunk)
	default:
		sf3.Status = StatusPass
		sf3.Evidence = fmt.Sprintf("收到 %d 个内容块（约 %d 字符）", a.ContentChunks, a.ContentRunes)
	}
	if a.Usage.Reported && a.Usage.Completion > 0 {
		sf3.Evidence += fmt.Sprintf("；usage completion_tokens=%d", a.Usage.Completion)
		if a.Usage.Reasoning > 0 {
			sf3.Evidence += fmt.Sprintf("（reasoning=%d）", a.Usage.Reasoning)
		}
	}
	out.Checks = append(out.Checks, sf3)

	sf4 := CheckReport{
		ID: "SF4", Group: GroupStream, Name: "流式事件到达时间分布正常",
		Weight: WeightHard, CaseID: streamCaseID, DurationMs: int64(totalMs),
	}
	if len(a.ContentTimes) == 0 {
		sf4.Status = StatusNA
		sf4.Evidence = "没有内容事件可用于到达时间分析"
	} else if !cleanStream {
		sf4.Status = StatusNA
		sf4.Evidence = fmt.Sprintf("流未正常结束，不评估到达时间伪流式（已观察 %d 个内容块）", a.ContentChunks)
	} else {
		metric := fmt.Sprintf(
			"TTFT %s；首末内容跨度 %s；总耗时 %s；到达批次 %d 次；最大间隔 %s；窗口 %s",
			formatSeconds(firstContentMs), formatSeconds(spanMs), formatSeconds(totalMs),
			bursts, formatSeconds(maxGapMs), formatSeconds(float64(cfg.BurstWindowMs)),
		)
		switch {
		case !timingUsable:
			sf4.Status = StatusPass
			sf4.Evidence = metric + fmt.Sprintf("；总耗时低于判定阈值 %s，时间分布仅供参考", formatSeconds(float64(cfg.MinTotalMs)))
			if rawTimingAnomaly {
				sf4.Status = StatusWarn
				sf4.Evidence += "；内容块集中在响应末尾（总耗时低于判定阈值，仅供参考）"
			}
		case timingStrong:
			sf4.Status = StatusFail
			sf4.Evidence = metric + "；内容块全部集中在响应末尾窗口内，疑似服务端缓冲后一次性返回"
		case timingAnomaly:
			sf4.Status = StatusWarn
			if a.ContentChunks <= 1 {
				sf4.Evidence = metric + "；内容块集中在响应末尾，但仅 1 个内容块，分块数量不足以判定伪流式"
			} else {
				sf4.Evidence = metric + "；内容块到达高度集中，疑似上游缓冲（分块数正常，仅作警告）"
			}
		default:
			sf4.Status = StatusPass
			sf4.Evidence = metric
		}
	}
	out.Checks = append(out.Checks, sf4)

	if cleanStream && (structuralStrong || timingStrong) {
		out.Suspicious = true
	}

	violations := make([]string, 0, len(a.HardViolations)+len(a.Warnings))
	for _, v := range a.HardViolations {
		violations = append(violations, "error: "+v)
	}
	for _, v := range a.Warnings {
		violations = append(violations, "warn: "+v)
	}
	firstEventMs, lastEventMs := 0.0, 0.0
	if len(res.Events) > 0 {
		firstEventMs = res.Events[0].AtMs
		lastEventMs = res.Events[len(res.Events)-1].AtMs
	}
	metrics := map[string]any{
		"httpStatus":         res.Status,
		"contentType":        res.ContentType,
		"headerMs":           roundMs(res.HeaderMs),
		"totalMs":            roundMs(totalMs),
		"ttftMs":             roundMs(firstContentMs),
		"spanMs":             roundMs(spanMs),
		"lastContentMs":      roundMs(lastContentMs),
		"firstEventMs":       roundMs(firstEventMs),
		"lastEventMs":        roundMs(lastEventMs),
		"eventCount":         a.EventCount,
		"malformedEvents":    a.Malformed,
		"contentChunks":      a.ContentChunks,
		"contentRunes":       a.ContentRunes,
		"bursts":             bursts,
		"maxGapMs":           roundMs(maxGapMs),
		"burstWindowMs":      cfg.BurstWindowMs,
		"minTotalMs":         cfg.MinTotalMs,
		"finishReason":       a.FinishReason,
		"terminal":           a.Terminal,
		"doneSeen":           a.DoneSeen,
		"responseId":         a.MessageID,
		"upstreamModel":      a.Model,
		"usageReported":      a.Usage.Reported,
		"timingUsable":       timingUsable,
		"timingAnomaly":      timingAnomaly,
		"cleanStream":        cleanStream,
		"structuralPseudo":   structuralStrong,
		"timingStrongPseudo": timingStrong,
		"rawTruncated":       res.Truncated,
		"readLimitReached":   res.LimitReached,
		"pseudoStream":       out.Suspicious,
	}
	out.Meta = map[string]any{
		"stream":           true,
		"streamMetrics":    metrics,
		"streamViolations": violations,
		"streamSummary":    a.Summary,
		"streamTimelineMs": compactTimelineMs(a.ContentTimes, streamTimelineMaxPoints),
	}
	return out
}

// streamUnsupportedReason 只把上游明确不支持/未实现流式接口的 400/404/405
// 记为 N/A；鉴权、限流、网络、模型不存在和 5xx 仍作为执行错误或失败处理。
func streamUnsupportedReason(status int, body string) (bool, string) {
	if status == http.StatusMethodNotAllowed {
		return true, "上游不支持流式请求（HTTP 405）"
	}
	if status != http.StatusBadRequest && status != http.StatusNotFound && status != http.StatusUnprocessableEntity {
		return false, ""
	}
	if streamAuthFailureBody([]byte(body)) {
		return false, ""
	}
	low := strings.ToLower(body)
	if streamModelNotFoundBody(low) {
		return false, ""
	}
	// 去掉 upstream / stream_options 再检查 stream，避免把这两个词误判为
	// 流式能力错误。
	norm := strings.ReplaceAll(strings.ReplaceAll(low, "upstream", ""), "stream_options", "")
	streamMention := strings.Contains(norm, "stream") || strings.Contains(low, "sse")
	if !streamMention {
		return false, ""
	}
	hasUnsupported := false
	for _, kw := range []string{
		"not supported", "unsupported", "does not support", "not implemented",
		"not available", "not allowed", "not enabled", "streaming disabled",
		"stream disabled", "unknown parameter",
	} {
		if strings.Contains(low, kw) {
			hasUnsupported = true
			break
		}
	}
	// 404 且明确提到 stream/sse（如 streamGenerateContent not found）视为不支持。
	if status == http.StatusNotFound || hasUnsupported {
		return true, fmt.Sprintf("上游不支持流式请求（HTTP %d）: %s", status, truncateText(body, 240))
	}
	return false, ""
}

func streamBaseMetrics(res streamHTTPResult, cfg StreamConfig) map[string]any {
	firstEventMs, lastEventMs := 0.0, 0.0
	if len(res.Events) > 0 {
		firstEventMs = res.Events[0].AtMs
		lastEventMs = res.Events[len(res.Events)-1].AtMs
	}
	return map[string]any{
		"httpStatus":       res.Status,
		"contentType":      res.ContentType,
		"headerMs":         roundMs(res.HeaderMs),
		"totalMs":          roundMs(res.TotalMs),
		"ttftMs":           0.0,
		"spanMs":           0.0,
		"firstEventMs":     roundMs(firstEventMs),
		"lastEventMs":      roundMs(lastEventMs),
		"eventCount":       len(res.Events),
		"contentChunks":    0,
		"contentRunes":     0,
		"burstWindowMs":    cfg.BurstWindowMs,
		"minTotalMs":       cfg.MinTotalMs,
		"rawTruncated":     res.Truncated,
		"readLimitReached": res.LimitReached,
		"pseudoStream":     false,
	}
}

func streamEarlyMeta(res streamHTTPResult, cfg StreamConfig, summary string, pseudo bool) map[string]any {
	metrics := streamBaseMetrics(res, cfg)
	metrics["pseudoStream"] = pseudo
	return map[string]any{
		"stream":           true,
		"streamMetrics":    metrics,
		"streamSummary":    summary,
		"streamViolations": []string{},
		"streamTimelineMs": []float64{},
	}
}

func streamNA(id, name, evidence string) CheckReport {
	return CheckReport{ID: id, Group: GroupStream, Name: name, Status: StatusNA, Weight: WeightHard, Evidence: evidence}
}

func streamJSONError(body string) bool {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		return false
	}
	v, ok := m["error"]
	if !ok || v == nil {
		return false
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return true
}

func computeStreamTiming(times []float64, windowMs int) (first, last, span, maxGap float64, bursts int) {
	if len(times) == 0 {
		return 0, 0, 0, 0, 0
	}
	first = times[0]
	last = times[len(times)-1]
	span = last - first
	if span < 0 {
		span = 0
	}
	bursts = 1
	w := float64(windowMs)
	if w <= 0 {
		w = 150
	}
	for i := 1; i < len(times); i++ {
		gap := times[i] - times[i-1]
		if gap < 0 {
			gap = 0
		}
		if gap > maxGap {
			maxGap = gap
		}
		if gap > w {
			bursts++
		}
	}
	return
}

func addStreamContent(a *streamAnalysis, content *strings.Builder, text string, atMs float64) {
	if text == "" {
		return
	}
	a.ContentChunks++
	a.ContentTimes = append(a.ContentTimes, atMs)
	a.ContentRunes += len([]rune(text))
	content.WriteString(text)
}

func analyzeOpenAIStream(events []streamEvent) streamAnalysis {
	var a streamAnalysis
	var content strings.Builder
	var firstID, firstModel string
	var firstCreated float64
	createdSeen := false
	finishCount := 0
	roleSeen := false
	choicesSeen := false
	objectWarned := false
	for _, ev := range events {
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			continue
		}
		a.EventCount++
		if data == "[DONE]" {
			a.DoneSeen = true
			a.Terminal = true
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			a.Malformed++
			continue
		}
		if errObj := getMap(chunk, "error"); errObj != nil {
			msg := firstString(errObj, "message")
			if msg == "" {
				msg = truncateText(data, 200)
			}
			a.HardViolations = append(a.HardViolations, "流式响应中包含 error 对象: "+truncateText(msg, 240))
			continue
		}
		if obj := getString(chunk, "object"); obj != "" {
			if obj != "chat.completion.chunk" {
				a.HardViolations = append(a.HardViolations, fmt.Sprintf("chunk object=%q 不是 chat.completion.chunk", obj))
			}
		} else if !objectWarned {
			objectWarned = true
			a.Warnings = append(a.Warnings, "部分 chunk 缺少 object 字段")
		}
		if id := getString(chunk, "id"); id != "" {
			if firstID == "" {
				firstID = id
			} else if id != firstID {
				a.Warnings = append(a.Warnings, "流内 chunk id 发生变化: "+firstID+" -> "+id)
			}
		}
		if modelName := getString(chunk, "model"); modelName != "" {
			if firstModel == "" {
				firstModel = modelName
			} else if modelName != firstModel {
				a.Warnings = append(a.Warnings, "流内 chunk model 发生变化: "+firstModel+" -> "+modelName)
			}
		}
		if created := getFloat(chunk, "created"); created > 0 {
			if !createdSeen {
				createdSeen = true
				firstCreated = created
			} else if created != firstCreated {
				a.Warnings = append(a.Warnings, "流内 chunk created 发生变化")
			}
		}
		if u := getMap(chunk, "usage"); u != nil {
			a.Usage = openAIUsageFromMap(u)
		}
		choices := getSlice(chunk, "choices")
		if len(choices) > 0 {
			choicesSeen = true
		}
		eventText := ""
		eventReasoning := ""
		eventTool := ""
		for _, item := range choices {
			choice, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if fr := getString(choice, "finish_reason"); fr != "" {
				a.FinishReason = fr
				finishCount++
			}
			delta := getMap(choice, "delta")
			if delta == nil {
				continue
			}
			if role := getString(delta, "role"); role != "" {
				roleSeen = true
			}
			if s := contentText(delta["content"]); s != "" {
				eventText += s
			}
			if s := firstString(delta, "reasoning_content", "reasoning"); s != "" {
				eventReasoning += s
			}
			for _, rawCall := range getSlice(delta, "tool_calls") {
				call, ok := rawCall.(map[string]any)
				if !ok {
					continue
				}
				if fn := getMap(call, "function"); fn != nil {
					eventTool += getString(fn, "name") + getString(fn, "arguments")
				}
			}
		}
		if eventText != "" || eventReasoning != "" || eventTool != "" {
			total := eventText
			if total == "" {
				total = eventReasoning
			}
			if total == "" {
				total = eventTool
			}
			addStreamContent(&a, &content, total, ev.AtMs)
		}
	}
	a.MessageID = firstID
	a.Model = firstModel
	if !choicesSeen {
		a.Warnings = append(a.Warnings, "响应中未出现 choices 字段")
	}
	if !roleSeen {
		a.Warnings = append(a.Warnings, "未观察到 role delta（首个 chunk 通常带 role=assistant）")
	}
	if finishCount > 1 {
		a.Warnings = append(a.Warnings, fmt.Sprintf("finish_reason 出现 %d 次", finishCount))
	}
	if !a.Terminal {
		if a.FinishReason != "" {
			a.Terminal = true
			a.Warnings = append(a.Warnings, "缺少 data: [DONE] 终止标记")
		} else {
			a.HardViolations = append(a.HardViolations, "缺少 finish_reason 与 [DONE] 终止标记")
		}
	} else if a.FinishReason == "" {
		a.Warnings = append(a.Warnings, "收到 [DONE] 但未观察到 finish_reason")
	}
	a.Summary = fmt.Sprintf("OpenAI Chat：事件 %d 个，id=%q，model=%q，finish_reason=%q，[DONE]=%v",
		a.EventCount, truncateText(firstID, 80), truncateText(firstModel, 80), a.FinishReason, a.DoneSeen)
	a.ContentText = content.String()
	return a
}

func openAIUsageFromMap(u map[string]any) usageInfo {
	return usageInfo{
		Prompt:     getInt(u, "prompt_tokens"),
		Completion: getInt(u, "completion_tokens"),
		Total:      getInt(u, "total_tokens"),
		Cached:     getInt(u, "prompt_tokens_details", "cached_tokens"),
		Reasoning:  getInt(u, "completion_tokens_details", "reasoning_tokens"),
		Reported:   true,
	}
}

func analyzeClaudeStream(events []streamEvent) streamAnalysis {
	var a streamAnalysis
	var content strings.Builder
	seenStart := false
	seenStop := false
	pingCount := 0
	firstNonPing := ""
	messageID := ""
	modelName := ""
	inputTokens, cacheRead, cacheWrite, outputTokens, thinkingTokens := 0, 0, 0, 0, 0
	usageSeen := false
	blockCount := 0
	stopCount := 0
	for _, ev := range events {
		data := strings.TrimSpace(ev.Data)
		if data == "" && ev.Name == "" {
			continue
		}
		a.EventCount++
		var m map[string]any
		if data != "" {
			if err := json.Unmarshal([]byte(data), &m); err != nil {
				a.Malformed++
				continue
			}
		}
		typ := getString(m, "type")
		if typ == "" {
			typ = ev.Name
		}
		if ev.Name != "" && typ != "" && ev.Name != typ {
			a.Warnings = append(a.Warnings, fmt.Sprintf("SSE event 名 %q 与 data.type %q 不一致", ev.Name, typ))
		}
		if typ == "ping" {
			pingCount++
			continue
		}
		if firstNonPing == "" {
			firstNonPing = typ
		}
		if errObj := getMap(m, "error"); errObj != nil {
			msg := firstString(errObj, "message")
			if msg == "" {
				msg = truncateText(data, 200)
			}
			a.HardViolations = append(a.HardViolations, "流式响应中包含 error 事件: "+truncateText(msg, 240))
			continue
		}
		switch typ {
		case "message_start":
			seenStart = true
			if msg := getMap(m, "message"); msg != nil {
				messageID = getString(msg, "id")
				modelName = getString(msg, "model")
				if u := getMap(msg, "usage"); u != nil {
					usageSeen = true
					inputTokens = maxInt(inputTokens, getInt(u, "input_tokens"))
					cacheRead = maxInt(cacheRead, getInt(u, "cache_read_input_tokens"))
					cacheWrite = maxInt(cacheWrite, getInt(u, "cache_creation_input_tokens"))
					outputTokens = maxInt(outputTokens, getInt(u, "output_tokens"))
					thinkingTokens = maxInt(thinkingTokens, getInt(u, "output_tokens_details", "thinking_tokens"))
				}
			} else {
				a.Warnings = append(a.Warnings, "message_start 缺少 message 对象")
			}
		case "content_block_start":
			blockCount++
			if block := getMap(m, "content_block"); block != nil {
				text := ""
				switch getString(block, "type") {
				case "text":
					text = getString(block, "text")
				case "thinking":
					text = getString(block, "thinking")
				}
				if text != "" {
					addStreamContent(&a, &content, text, ev.AtMs)
				}
			}
		case "content_block_delta":
			delta := getMap(m, "delta")
			if delta == nil {
				continue
			}
			switch getString(delta, "type") {
			case "text_delta":
				if s := getString(delta, "text"); s != "" {
					addStreamContent(&a, &content, s, ev.AtMs)
				}
			case "thinking_delta":
				if s := getString(delta, "thinking"); s != "" {
					addStreamContent(&a, &content, s, ev.AtMs)
				}
			case "input_json_delta":
				if s := getString(delta, "partial_json"); s != "" {
					addStreamContent(&a, &content, s, ev.AtMs)
				}
			case "signature_delta":
				// signature 是 thinking 块结束时的完整性签名，不是正文增量。
			default:
				if s := getString(delta, "text"); s != "" {
					addStreamContent(&a, &content, s, ev.AtMs)
				} else if s := getString(delta, "thinking"); s != "" {
					addStreamContent(&a, &content, s, ev.AtMs)
				}
			}
		case "content_block_stop":
			stopCount++
		case "message_delta":
			if d := getMap(m, "delta"); d != nil {
				if sr := getString(d, "stop_reason"); sr != "" {
					a.FinishReason = sr
				}
				if s := getString(d, "thinking"); s != "" {
					addStreamContent(&a, &content, s, ev.AtMs)
				}
			}
			if sr := getString(m, "stop_reason"); sr != "" {
				a.FinishReason = sr
			}
			if u := getMap(m, "usage"); u != nil {
				usageSeen = true
				inputTokens = maxInt(inputTokens, getInt(u, "input_tokens"))
				cacheRead = maxInt(cacheRead, getInt(u, "cache_read_input_tokens"))
				cacheWrite = maxInt(cacheWrite, getInt(u, "cache_creation_input_tokens"))
				outputTokens = maxInt(outputTokens, getInt(u, "output_tokens"))
				thinkingTokens = maxInt(thinkingTokens, getInt(u, "output_tokens_details", "thinking_tokens"))
			}
		case "message_stop":
			seenStop = true
			a.Terminal = true
		default:
			if u := getMap(m, "usage"); u != nil {
				usageSeen = true
				inputTokens = maxInt(inputTokens, getInt(u, "input_tokens"))
				outputTokens = maxInt(outputTokens, getInt(u, "output_tokens"))
			}
		}
	}
	a.MessageID = messageID
	a.Model = modelName
	if usageSeen {
		prompt := inputTokens + cacheRead + cacheWrite
		a.Usage = usageInfo{
			Prompt: prompt, Completion: outputTokens, Total: prompt + outputTokens,
			Cached: cacheRead, CacheWrite: cacheWrite, Reasoning: thinkingTokens, Reported: true,
		}
	}
	if !seenStart {
		a.HardViolations = append(a.HardViolations, "缺少 message_start 事件")
	} else if firstNonPing != "message_start" {
		a.Warnings = append(a.Warnings, "首个非 ping 事件不是 message_start，而是 "+firstNonPing)
	}
	if !seenStop {
		a.HardViolations = append(a.HardViolations, "缺少 message_stop 终止事件")
	}
	if messageID == "" && seenStart {
		a.Warnings = append(a.Warnings, "message_start 未返回 message.id")
	}
	if modelName == "" && seenStart {
		a.Warnings = append(a.Warnings, "message_start 未返回 message.model")
	}
	if blockCount > 0 && stopCount < blockCount {
		a.Warnings = append(a.Warnings, fmt.Sprintf("content_block_stop 数量（%d）少于 content_block_start（%d）", stopCount, blockCount))
	}
	a.Summary = fmt.Sprintf("Claude Messages：事件 %d 个，message.id=%q，model=%q，stop_reason=%q，ping=%d",
		a.EventCount, truncateText(messageID, 80), truncateText(modelName, 80), a.FinishReason, pingCount)
	a.ContentText = content.String()
	return a
}

func analyzeGeminiStream(events []streamEvent) streamAnalysis {
	var a streamAnalysis
	var content strings.Builder
	responseID := ""
	modelVersion := ""
	usageSeen := false
	finishCount := 0
	for _, ev := range events {
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			a.DoneSeen = true
			continue
		}
		a.EventCount++
		var chunk map[string]any
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			a.Malformed++
			continue
		}
		if errObj := getMap(chunk, "error"); errObj != nil {
			msg := firstString(errObj, "message")
			if msg == "" {
				msg = truncateText(data, 200)
			}
			a.HardViolations = append(a.HardViolations, "流式响应中包含 error 对象: "+truncateText(msg, 240))
			continue
		}
		if pf := getMap(chunk, "promptFeedback"); pf != nil {
			if br := getString(pf, "blockReason"); br != "" {
				a.HardViolations = append(a.HardViolations, "请求被安全策略拦截: "+br)
			}
		}
		if id := getString(chunk, "responseId"); id != "" {
			if responseID == "" {
				responseID = id
			} else if id != responseID {
				a.Warnings = append(a.Warnings, "流内 responseId 发生变化: "+responseID+" -> "+id)
			}
		}
		if mv := getString(chunk, "modelVersion"); mv != "" {
			if modelVersion == "" {
				modelVersion = mv
			} else if mv != modelVersion {
				a.Warnings = append(a.Warnings, "流内 modelVersion 发生变化: "+modelVersion+" -> "+mv)
			}
		}
		if u := getMap(chunk, "usageMetadata"); u != nil {
			usageSeen = true
			if v := getInt(u, "promptTokenCount"); v > 0 {
				a.Usage.Prompt = v
			}
			if v := getInt(u, "candidatesTokenCount"); v > 0 {
				a.Usage.Completion = v
			}
			if v := getInt(u, "totalTokenCount"); v > 0 {
				a.Usage.Total = v
			}
			if v := getInt(u, "cachedContentTokenCount"); v > 0 {
				a.Usage.Cached = v
			}
			if v := getInt(u, "thoughtsTokenCount"); v > 0 {
				a.Usage.Reasoning = v
			}
			a.Usage.Reported = true
		}
		eventText := ""
		eventChunk := false
		for _, rawCand := range getSlice(chunk, "candidates") {
			cand, ok := rawCand.(map[string]any)
			if !ok {
				continue
			}
			if fr := getString(cand, "finishReason"); fr != "" {
				a.FinishReason = fr
				finishCount++
			}
			content := getMap(cand, "content")
			if content == nil {
				continue
			}
			for _, rawPart := range getSlice(content, "parts") {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				if s := getString(part, "text"); s != "" {
					eventChunk = true
					eventText += s
				}
				if fc := getMap(part, "functionCall"); fc != nil {
					eventChunk = true
					eventText += getString(fc, "name") + jsonPretty(fc["args"])
				}
				if ec := firstNonNilMap(part, "executableCode", "executable_code"); ec != nil {
					eventChunk = true
					eventText += getString(ec, "code")
				}
				if cr := firstNonNilMap(part, "codeExecutionResult", "code_execution_result"); cr != nil {
					eventChunk = true
					eventText += getString(cr, "output")
				}
			}
		}
		if eventChunk && eventText != "" {
			addStreamContent(&a, &content, eventText, ev.AtMs)
		}
	}
	a.MessageID = responseID
	a.Model = modelVersion
	if usageSeen && a.Usage.Total == 0 {
		a.Usage.Total = a.Usage.Prompt + a.Usage.Completion
	}
	if finishCount > 1 {
		a.Warnings = append(a.Warnings, fmt.Sprintf("finishReason 出现 %d 次", finishCount))
	}
	if a.FinishReason != "" {
		a.Terminal = true
	} else {
		a.HardViolations = append(a.HardViolations, "缺少 finishReason 终止标记")
	}
	if responseID == "" {
		a.Warnings = append(a.Warnings, "响应未返回 responseId")
	}
	if modelVersion == "" {
		a.Warnings = append(a.Warnings, "响应未返回 modelVersion")
	}
	a.Summary = fmt.Sprintf("Gemini GenerateContent：事件 %d 个，responseId=%q，modelVersion=%q，finishReason=%q",
		a.EventCount, truncateText(responseID, 80), truncateText(modelVersion, 80), a.FinishReason)
	a.ContentText = content.String()
	return a
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (r *modelRun) buildStreamRecordItem(res streamHTTPResult, endpoint string, ev streamEvaluation, caseID, caseName string) model.Item {
	hr := httpResult{
		Status:       res.Status,
		Header:       res.Header,
		Body:         []byte(res.ResponseJSON),
		RequestJSON:  res.RequestJSON,
		ResponseJSON: res.ResponseJSON,
		LatencyMs:    res.TotalMs,
		Endpoint:     endpoint,
		Err:          res.Err,
	}
	status := primaryStatus(ev.Checks)
	secrets := r.secretValues()
	it := model.Item{
		TargetID:      r.job.target.ID,
		TargetName:    r.job.target.Name,
		Model:         r.job.model,
		ResponseModel: ev.Model,
		Protocol:      string(r.protocolName),
		CaseID:        caseID,
		CaseName:      caseName,
		Category:      GroupStream,
		Severity:      primaryWeight(ev.Checks),
		Status:        res.Status,
		OK:            status == StatusPass || status == StatusWarn,
		LatencyMs:     res.TotalMs,
		FinishReason:  ev.Finish,
		OutputText:    ev.Output,
		OutputPreview: previewText(ev.Output),
		RequestJSON:   redactSecrets(res.RequestJSON, secrets),
		ResponseJSON:  redactSecrets(res.ResponseJSON, secrets),
		RequestID:     ev.MessageID,
		Attempts:      1,
		Repetition:    r.job.repetition,
		Verdict:       status,
		Meta: map[string]any{
			"endpoint":     redactSecrets(endpoint, secrets),
			"httpStatus":   res.Status,
			"checkStatus":  status,
			"authenticity": true,
			"repetition":   r.job.repetition,
		},
	}
	for k, v := range ev.Meta {
		it.Meta[k] = v
	}
	if ev.Model != "" {
		it.Meta["upstreamModel"] = ev.Model
	}
	if res.Truncated || res.LimitReached {
		it.Meta["truncated"] = true
	}
	if len(ev.Checks) > 0 {
		it.Meta["checkId"] = ev.Checks[0].ID
		it.Meta["checkName"] = ev.Checks[0].Name
		it.Meta["evidence"] = ev.Checks[0].Evidence
		ids := make([]string, 0, len(ev.Checks))
		for _, c := range ev.Checks {
			ids = append(ids, c.ID)
		}
		it.Meta["checkIds"] = ids
	}
	if headers := responseHeaderSnapshot(res.Header, secrets); len(headers) > 0 {
		it.Meta["responseHeaders"] = headers
	}
	applyUsage(&it, ev.Usage)
	for _, c := range ev.Checks {
		annotateSignatureStep(&c)
		it.Checks = append(it.Checks, model.CheckResult{
			Check:     model.Check{Kind: "authenticity", Value: c.ID, Description: c.Name},
			Matched:   c.Status == StatusPass,
			Evidence:  c.Evidence,
			Decisive:  c.Weight == WeightHard || c.Weight == WeightCapability,
			Status:    c.Status,
			Reason:    c.Reason,
			Step:      c.Step,
			StepName:  c.StepName,
			BlockedBy: c.BlockedBy,
		})
	}
	if res.Err != nil {
		it.ErrorType = "network"
		it.ErrorMessage = redactSecrets(res.Err.Error(), secrets)
	} else if res.ReadErr != nil {
		it.ErrorType = "network"
		it.ErrorMessage = redactSecrets(res.ReadErr.Error(), secrets)
	} else if res.Status >= 400 && status == StatusFail {
		it.ErrorType = "probe"
		it.ErrorMessage = redactSecrets(truncateText(strings.TrimSpace(string(hr.Body)), 500), secrets)
	}
	return it
}

func (r *modelRun) recordStreamItem(res streamHTTPResult, endpoint string, ev streamEvaluation, caseID, caseName string) model.Item {
	attempts := r.pendingStreamAttempts
	r.pendingStreamAttempts = nil
	if len(attempts) > 1 {
		for i := 0; i < len(attempts)-1; i++ {
			attempt := attempts[i]
			attemptEv := evaluateStream(r.protocolName, attempt, r.streamConfig())
			it := r.buildStreamRecordItem(attempt, endpoint, attemptEv, caseID, caseName)
			it.Meta["attempt"] = true
			it.Meta["attemptIndex"] = i + 1
			it.Meta["attemptTotal"] = len(attempts)
			if attempt.Err != nil || attempt.ReadErr != nil || attempt.Status < 200 || attempt.Status >= 300 {
				it.OK = false
				it.Verdict = StatusFail
				it.Meta["checkStatus"] = StatusFail
			}
			r.sess.Record(it)
		}
	}
	it := r.buildStreamRecordItem(res, endpoint, ev, caseID, caseName)
	if len(attempts) > 1 {
		it.Meta["attemptTotal"] = len(attempts)
	}
	return r.sess.Record(it)
}
