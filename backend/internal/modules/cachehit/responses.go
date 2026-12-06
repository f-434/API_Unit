package cachehit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/netguard"
	"apiunit/internal/protocol"
)

const maxResponsesBody = 32 << 20

// responsesHTTP 只用于 OpenAI Responses 接口；Session.Exec 目前只覆盖
// Chat Completions，因此这里保留独立的请求/解析路径，并用 Session.Record
// 接入实时指标与落库。
var responsesHTTP = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
		ExpectContinueTimeout: time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) == 0 {
			return nil
		}
		if len(via) >= 3 {
			return fmt.Errorf("重定向次数过多")
		}
		origin := via[0]
		if req.URL.Host != origin.URL.Host {
			return fmt.Errorf("拒绝跨主机重定向")
		}
		if origin.URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("拒绝 HTTPS 降级重定向")
		}
		return nil
	},
}

type responsesAttempt struct {
	status    int
	header    http.Header
	body      []byte
	latencyMs float64
	attempts  int
	err       error
	canceled  bool
}

type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

type responsesOutput struct {
	Type    string `json:"type"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responsesResult struct {
	ID     string            `json:"id"`
	Model  string            `json:"model"`
	Output []responsesOutput `json:"output"`
	Usage  responsesUsage    `json:"usage"`
	Error  *struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
}

func runResponses(ctx context.Context, sess *engine.Session, cfg *Config, j job, extractor *RegionExtractor, systemPrompt string, warmup bool, index int) (model.Item, bool) {
	startedAt := model.NowMs()
	nonce := randomHex(6)
	userPrompt := fmt.Sprintf("%s (request %d, ref %s)", cfg.UserPrompt, index, nonce)
	caseID := fmt.Sprintf("req_%03d", index)
	caseName := fmt.Sprintf("请求 %d", index)
	if warmup {
		userPrompt = fmt.Sprintf("%s (warmup, ref %s)", cfg.UserPrompt, nonce)
		caseID = "warmup"
		caseName = "预热"
	}
	payload := map[string]any{
		"model": j.spec.Model,
		"input": []map[string]any{
			{"role": "developer", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
		"max_output_tokens": cfg.MaxOutputTokens,
	}
	if cfg.CacheKey != "" {
		payload["prompt_cache_key"] = cfg.CacheKey
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		it := recordResponsesItem(sess, cfg, j, extractor, startedAt, warmup, index, caseID, caseName, responsesAttempt{}, nil, fmt.Errorf("请求序列化失败: %w", err))
		return it, true
	}
	if err := netguard.CheckURL(j.endpoint); err != nil {
		it := recordResponsesItem(sess, cfg, j, extractor, startedAt, warmup, index, caseID, caseName, responsesAttempt{}, raw, err)
		return it, true
	}
	res := doResponses(ctx, cfg, j, raw)
	if res.canceled {
		return model.Item{}, false
	}
	it := recordResponsesItem(sess, cfg, j, extractor, startedAt, warmup, index, caseID, caseName, res, raw, res.err)
	return it, true
}

func doResponses(ctx context.Context, cfg *Config, j job, payload []byte) responsesAttempt {
	var last responsesAttempt
	for attempt := 0; attempt <= cfg.Retry.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(cfg.Retry.BackoffMs) * time.Millisecond
			for i := 1; i < attempt; i++ {
				delay *= 2
				if delay > time.Duration(cfg.Retry.MaxBackoffMs)*time.Millisecond {
					delay = time.Duration(cfg.Retry.MaxBackoffMs) * time.Millisecond
					break
				}
			}
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return responsesAttempt{canceled: true}
			}
		}
		actx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMs)*time.Millisecond)
		req, err := http.NewRequestWithContext(actx, http.MethodPost, j.endpoint, bytes.NewReader(payload))
		if err != nil {
			cancel()
			return responsesAttempt{err: err, attempts: attempt + 1}
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "apiunit/"+protocol.Version)
		if key := strings.TrimSpace(j.info.APIKey); key != "" {
			if strings.HasPrefix(strings.ToLower(key), "bearer ") {
				req.Header.Set("Authorization", key)
			} else {
				req.Header.Set("Authorization", "Bearer "+key)
			}
		}

		started := time.Now()
		resp, err := responsesHTTP.Do(req)
		if err != nil {
			latency := float64(time.Since(started).Microseconds()) / 1000.0
			cancel()
			if ctx.Err() != nil {
				return responsesAttempt{canceled: true}
			}
			last = responsesAttempt{err: err, latencyMs: latency, attempts: attempt + 1}
			if !cfg.Retry.RetryOnNetwork {
				return last
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponsesBody))
		_ = resp.Body.Close()
		latency := float64(time.Since(started).Microseconds()) / 1000.0
		cancel()
		last = responsesAttempt{status: resp.StatusCode, header: resp.Header, body: body, latencyMs: latency, attempts: attempt + 1}
		if readErr != nil {
			last.err = readErr
			if cfg.Retry.RetryOnNetwork {
				continue
			}
			return last
		}
		if resp.StatusCode == http.StatusTooManyRequests && cfg.Retry.RetryOn429 {
			last.err = fmt.Errorf("HTTP 429")
			continue
		}
		if resp.StatusCode >= 500 && cfg.Retry.RetryOn5xx {
			last.err = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		return last
	}
	return last
}

func recordResponsesItem(sess *engine.Session, cfg *Config, j job, extractor *RegionExtractor, startedAt int64, warmup bool, index int, caseID, caseName string, res responsesAttempt, reqBody []byte, reqErr error) model.Item {
	region, regionHeader := extractor.Extract(res.header)
	it := model.Item{
		RunID:      sess.RunID,
		TargetID:   j.info.ID,
		TargetName: j.info.Name,
		Model:      j.spec.Model,
		Protocol:   string(model.ProtocolOpenAI),
		CaseID:     caseID,
		CaseName:   caseName,
		Repetition: index,
		StartedAt:  startedAt,
		LatencyMs:  res.latencyMs,
		Attempts:   res.attempts,
		Status:     res.status,
		Meta: map[string]any{
			"targetIndex":  j.spec.TargetID,
			"targetLabel":  j.spec.Label,
			"warmup":       warmup,
			"repetition":   index,
			"cacheKey":     cfg.CacheKey,
			"endpoint":     j.endpoint,
			"apiStyle":     "responses",
			"region":       region,
			"regionHeader": regionHeader,
		},
	}
	it.RequestID = responseRequestID(res.header)

	var parsed responsesResult
	parseErr := json.Unmarshal(res.body, &parsed)
	switch {
	case res.status == 0 && reqErr != nil:
		it.OK = false
		it.ErrorType = "network"
		it.ErrorMessage = truncateText(reqErr.Error(), 600)
	case res.status < 200 || res.status >= 300:
		it.OK = false
		it.ErrorType = "http"
		msg := strings.TrimSpace(string(res.body))
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
			if parsed.Error.Code != "" {
				msg += " (" + parsed.Error.Code + ")"
			}
		}
		it.ErrorMessage = truncateText(msg, 600)
	case reqErr != nil:
		it.OK = false
		it.ErrorType = "network"
		it.ErrorMessage = truncateText(reqErr.Error(), 600)
	case parseErr != nil:
		it.OK = false
		it.ErrorType = "parse"
		it.ErrorMessage = "响应解析失败: " + parseErr.Error()
	case parsed.Error != nil:
		it.OK = false
		it.ErrorType = "http"
		it.ErrorMessage = truncateText(parsed.Error.Message, 600)
	default:
		it.OK = true
		it.ResponseModel = parsed.Model
		it.PromptTokens = parsed.Usage.InputTokens
		it.CompletionTokens = parsed.Usage.OutputTokens
		it.TotalTokens = parsed.Usage.TotalTokens
		it.CachedTokens = parsed.Usage.InputTokensDetails.CachedTokens
		it.TokenSource = "usage"
		text := responsesText(parsed)
		it.OutputPreview = truncateText(text, 600)
		if cfg.Capture {
			it.OutputText = truncateText(text, 256<<10)
		}
		if it.PromptTokens == 0 {
			it.OK = false
			it.ErrorType = "no_usage"
			it.ErrorMessage = "响应缺少 usage.input_tokens"
			it.TokenSource = "none"
		}
	}
	if it.RequestID == "" {
		it.RequestID = parsed.ID
	}
	it.Meta["cacheHit"] = it.CachedTokens > 0
	if it.PromptTokens > 0 {
		it.Meta["cacheRatio"] = float64(it.CachedTokens) / float64(it.PromptTokens) * 100
	}
	if cfg.Capture {
		it.RequestJSON = truncateText(string(reqBody), 8<<20)
		if len(res.body) > 0 {
			it.ResponseJSON = truncateText(string(res.body), 1<<20)
		}
	}
	return sess.Record(it)
}

func responsesText(res responsesResult) string {
	var b strings.Builder
	for _, out := range res.Output {
		for _, part := range out.Content {
			if part.Text == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

func responseRequestID(h http.Header) string {
	for _, key := range []string{"oneapi-request-id", "x-oneapi-request-id", "x-request-id", "request-id"} {
		if v := strings.TrimSpace(h.Get(key)); v != "" {
			return v
		}
	}
	return ""
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
