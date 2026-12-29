package cachehit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/modules/modcommon"
	"apiunit/internal/protocol"
	"apiunit/internal/store"
)

// Module 实现 Prompt Caching 命中率测试，支持 OpenAI（Chat Completions /
// Responses）与 Gemini（generateContent 隐式缓存）。
type Module struct {
	store *store.Store
}

func New(st *store.Store) *Module { return &Module{store: st} }

func (m *Module) Kind() model.RunKind { return model.KindCacheHit }
func (m *Module) Title() string       { return "缓存命中" }

func (m *Module) Validate(raw json.RawMessage) (any, error) {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("配置解析失败: %w", err)
	}
	if len(c.Targets) == 0 {
		return nil, fmt.Errorf("请至少选择一个目标")
	}
	if len(c.Targets) > 12 {
		return nil, fmt.Errorf("目标不能超过 12 个")
	}

	seen := map[string]bool{}
	targets := make([]TargetSpec, 0, len(c.Targets))
	for i := range c.Targets {
		t := c.Targets[i]
		t.TargetID = strings.TrimSpace(t.TargetID)
		t.Model = strings.TrimSpace(t.Model)
		t.Protocol = string(modcommon.NormProtocol(t.Protocol))
		t.Label = strings.TrimSpace(t.Label)
		if t.TargetID == "" || t.Model == "" {
			return nil, fmt.Errorf("第 %d 个目标缺少上游或模型", i+1)
		}
		key := t.TargetID + "\x00" + t.Model
		if seen[key] {
			continue
		}
		seen[key] = true
		if t.Label == "" {
			t.Label = fmt.Sprintf("目标 %d", i+1)
		}
		targets = append(targets, t)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("请至少选择一个有效目标")
	}
	c.Targets = targets
	c.APIStyle = strings.ToLower(strings.TrimSpace(c.APIStyle))
	switch c.APIStyle {
	case "", "chat":
		c.APIStyle = "chat"
	case "responses":
	default:
		return nil, fmt.Errorf("接口类型无效: %s", c.APIStyle)
	}

	if c.Count <= 0 {
		c.Count = 5
	}
	if c.Count > 200 {
		return nil, fmt.Errorf("每个模型的请求数不能超过 200")
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 5
	}
	if c.Concurrency > 64 {
		return nil, fmt.Errorf("并发不能超过 64")
	}
	if c.WarmupWaitMs == nil {
		v := 1000
		c.WarmupWaitMs = &v
	}
	if *c.WarmupWaitMs < 0 {
		return nil, fmt.Errorf("预热等待不能为负数")
	}
	if *c.WarmupWaitMs > 60000 {
		return nil, fmt.Errorf("预热等待不能超过 60 秒")
	}
	c.CacheKey = strings.TrimSpace(c.CacheKey)
	if len(c.CacheKey) > 256 {
		return nil, fmt.Errorf("缓存 Key 不能超过 256 个字符")
	}
	c.SystemPrompt = strings.TrimSpace(c.SystemPrompt)
	if len([]rune(c.SystemPrompt)) > 100000 {
		return nil, fmt.Errorf("System Prompt 不能超过 100000 字")
	}
	if c.PrefixRepeat <= 0 {
		c.PrefixRepeat = 80
	}
	if c.PrefixRepeat > 500 {
		return nil, fmt.Errorf("自动前缀重复次数不能超过 500")
	}
	c.UserPrompt = strings.TrimSpace(c.UserPrompt)
	if c.UserPrompt == "" {
		c.UserPrompt = "Reply with only: OK"
	}
	if len([]rune(c.UserPrompt)) > 4000 {
		return nil, fmt.Errorf("User Prompt 不能超过 4000 字")
	}
	if c.MaxOutputTokens <= 0 {
		c.MaxOutputTokens = 256
	}
	if c.MaxOutputTokens > 4096 {
		return nil, fmt.Errorf("输出上限不能超过 4096")
	}
	if c.TimeoutMs <= 0 {
		c.TimeoutMs = 120000
	}
	if c.TimeoutMs < 5000 || c.TimeoutMs > 900000 {
		return nil, fmt.Errorf("单请求超时需在 5 到 900 秒之间")
	}
	if c.Retry.MaxRetries < 0 {
		c.Retry.MaxRetries = 0
	}
	if c.Retry.MaxRetries > 5 {
		return nil, fmt.Errorf("重试次数不能超过 5")
	}
	if c.Retry.BackoffMs <= 0 {
		c.Retry.BackoffMs = 800
	}
	if c.Retry.MaxBackoffMs <= 0 {
		c.Retry.MaxBackoffMs = 5000
	}
	c.RegionHeaderRegex = strings.TrimSpace(c.RegionHeaderRegex)
	c.RegionValueRegex = strings.TrimSpace(c.RegionValueRegex)
	if len(c.RegionHeaderRegex) > 2000 || len(c.RegionValueRegex) > 20000 {
		return nil, fmt.Errorf("Region 正则过长")
	}
	if _, err := NewRegionExtractor(c.RegionHeaderRegex, c.RegionValueRegex); err != nil {
		return nil, err
	}
	if err := normalizeAnomalyConfig(&c.Anomaly); err != nil {
		return nil, err
	}

	total := int64(len(c.Targets)) * int64(c.Count)
	if c.Warmup {
		total += int64(len(c.Targets))
	}
	if total > 20000 {
		return nil, fmt.Errorf("总请求数过大（上限 20000）")
	}
	return &c, nil
}

type job struct {
	spec     TargetSpec
	info     protocol.TargetInfo
	endpoint string
}

func (m *Module) Run(ctx context.Context, sess *engine.Session, cfgAny any) error {
	cfg := cfgAny.(*Config)
	extractor, err := NewRegionExtractor(cfg.RegionHeaderRegex, cfg.RegionValueRegex)
	if err != nil {
		return err
	}
	systemPrompt := cfg.SystemPrompt
	if systemPrompt == "" {
		systemPrompt = buildLongSystemPrompt(cfg.PrefixRepeat)
	}

	jobs, skipped := m.resolveJobs(cfg)
	if len(jobs) == 0 {
		return fmt.Errorf("没有可执行的 OpenAI 兼容模型")
	}

	planned := int64(len(jobs)) * int64(cfg.Count)
	if cfg.Warmup {
		planned += int64(len(jobs))
	}
	sess.SetPlanned(planned)

	var mu sync.Mutex
	requests := make([]RequestReport, 0, planned)
	sem := make(chan struct{}, cfg.Concurrency)

	runJob := func(j job, warmup bool, index int) {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-sem }()
		if ctx.Err() != nil {
			return
		}
		sess.SetCurrentModel(j.spec.Model)
		if warmup {
			sess.SetPhase(fmt.Sprintf("预热 · %s · %s", j.spec.Label, j.spec.Model))
		} else {
			sess.SetPhase(fmt.Sprintf("第 %d/%d 次 · %s · %s", index, cfg.Count, j.spec.Label, j.spec.Model))
		}
		it, ok := runRequest(ctx, sess, cfg, j, extractor, systemPrompt, warmup, index)
		if !ok {
			return
		}
		mu.Lock()
		requests = append(requests, toRequestReport(it, warmup))
		mu.Unlock()
	}

	if cfg.Warmup {
		var wg sync.WaitGroup
		for _, j := range jobs {
			wg.Add(1)
			go func(j job) {
				defer wg.Done()
				runJob(j, true, 1)
			}(j)
		}
		wg.Wait()
		if ctx.Err() == nil && *cfg.WarmupWaitMs > 0 {
			select {
			case <-time.After(time.Duration(*cfg.WarmupWaitMs) * time.Millisecond):
			case <-ctx.Done():
			}
		}
	}

	var wg sync.WaitGroup
	for _, j := range jobs {
		for i := 1; i <= cfg.Count; i++ {
			wg.Add(1)
			go func(j job, i int) {
				defer wg.Done()
				runJob(j, false, i)
			}(j, i)
		}
	}
	wg.Wait()

	sess.SetModuleResult(buildReport(jobs, skipped, requests, cfg, sess))
	return nil
}

func (m *Module) resolveJobs(cfg *Config) ([]job, []ModelReport) {
	jobs := make([]job, 0, len(cfg.Targets))
	skipped := make([]ModelReport, 0)
	for _, spec := range cfg.Targets {
		info, err := modcommon.ResolveTarget(m.store, spec.TargetID)
		if err != nil {
			skipped = append(skipped, ModelReport{
				TargetID: spec.TargetID, TargetName: spec.Label, Model: spec.Model,
				Protocol: spec.Protocol, Error: err.Error(),
			})
			continue
		}
		proto := protocol.ResolveProtocol(info.Protocol, spec.Model)
		if spec.Protocol != "" && spec.Protocol != "auto" {
			proto = model.Protocol(spec.Protocol)
		}
		root, err := protocol.NormalizeBaseURL(info.BaseURL)
		if err != nil {
			skipped = append(skipped, ModelReport{
				TargetID: info.ID, TargetName: spec.Label, Model: spec.Model,
				Protocol: string(proto), Error: err.Error(),
			})
			continue
		}
		var endpoint string
		switch proto {
		case model.ProtocolOpenAI:
			endpoint = protocol.Endpoint(root, model.ProtocolOpenAI, spec.Model, false)
			if cfg.APIStyle == "responses" {
				endpoint = root + "/v1/responses"
			}
		case model.ProtocolGemini:
			endpoint = protocol.Endpoint(root, model.ProtocolGemini, spec.Model, false)
		default:
			skipped = append(skipped, ModelReport{
				TargetID: info.ID, TargetName: spec.Label, Model: spec.Model,
				Protocol: string(proto), Endpoint: protocol.Endpoint(root, model.ProtocolOpenAI, spec.Model, false),
				Error: "缓存命中测试仅支持 OpenAI 协议（Chat Completions / Responses）与 Gemini 协议（generateContent），已跳过",
			})
			continue
		}
		// Exec 会用 Target.Protocol 选择实际端点；这里固定为解析后的协议，
		// 避免渠道存储为 claude/auto 时仍发到 /v1/messages，或 Gemini 被误发到 OpenAI 端点。
		info.Protocol = proto
		jobs = append(jobs, job{spec: spec, info: info, endpoint: endpoint})
	}
	return jobs, skipped
}

func runRequest(ctx context.Context, sess *engine.Session, cfg *Config, j job, extractor *RegionExtractor, systemPrompt string, warmup bool, index int) (model.Item, bool) {
	proto := j.info.Protocol
	if proto == "" {
		proto = model.ProtocolOpenAI
	}
	if proto == model.ProtocolOpenAI && cfg.APIStyle == "responses" {
		return runResponses(ctx, sess, cfg, j, extractor, systemPrompt, warmup, index)
	}
	zero := 0.0
	nonce := randomHex(6)
	userPrompt := buildCacheUserPrompt(cfg, index, nonce, warmup)
	caseID := fmt.Sprintf("req_%03d", index)
	caseName := fmt.Sprintf("请求 %d", index)
	if warmup {
		caseID = "warmup"
		caseName = "预热"
	}
	msgs := []protocol.ChatMessage{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: userPrompt},
	}
	extra := map[string]any{}
	cacheKey := ""
	apiStyle := cfg.APIStyle
	if proto == model.ProtocolOpenAI && cfg.CacheKey != "" {
		extra["prompt_cache_key"] = cfg.CacheKey
		cacheKey = cfg.CacheKey
	}
	if proto == model.ProtocolGemini {
		// Gemini generateContent 使用隐式缓存（相同前缀自动命中），不支持 prompt_cache_key。
		apiStyle = string(model.ProtocolGemini)
	}
	return sess.Exec(ctx, engine.ExecRequest{
		Target: j.info, Model: j.spec.Model, Protocol: proto,
		Messages: msgs, MaxTokens: cfg.MaxOutputTokens, Temperature: &zero,
		Stream: false, Timeout: time.Duration(cfg.TimeoutMs) * time.Millisecond,
		Retry: cfg.Retry, Capture: cfg.Capture,
		CaseID: caseID, CaseName: caseName, Repetition: index,
		Meta: map[string]any{
			"targetIndex": j.spec.TargetID,
			"targetLabel": j.spec.Label,
			"warmup":      warmup,
			"repetition":  index,
			"cacheKey":    cacheKey,
			"apiStyle":    apiStyle,
		},
		RequestOverride: &protocol.ChatRequest{
			Model: j.spec.Model, Messages: msgs, MaxTokens: cfg.MaxOutputTokens,
			Temperature: &zero, ExtraBody: extra,
		},
		PostProcessOutcome: func(it *model.Item, out *protocol.Outcome) {
			it.ResponseHeaders = rawResponseHeaders(out.Header)
			region, source := extractor.Extract(out.Header)
			it.Meta["region"] = region
			it.Meta["regionHeader"] = source
			it.Meta["cacheHit"] = it.CachedTokens > 0
			if it.PromptTokens > 0 {
				it.Meta["cacheRatio"] = float64(it.CachedTokens) / float64(it.PromptTokens) * 100
			}
		},
	})
}

func buildCacheUserPrompt(cfg *Config, index int, nonce string, warmup bool) string {
	if warmup {
		return fmt.Sprintf("%s (warmup, ref %s)", cfg.UserPrompt, nonce)
	}
	prompt := fmt.Sprintf("%s (request %d, ref %s)", cfg.UserPrompt, index, nonce)
	if cfg.varyInput() {
		prompt += promptVariantPadding(index)
	}
	return prompt
}

// promptVariantPadding 在共享前缀之后追加不同长度的后缀，使总输入 Token
// 随请求变化；真实前缀缓存的比例会随之变化，而固定比例拆分保持不变。
func promptVariantPadding(index int) string {
	variant := index % 4
	if variant <= 0 {
		return ""
	}
	return " " + strings.Repeat("Additional context padding paragraph for cache variation. ", variant*2)
}

func toRequestReport(it model.Item, warmup bool) RequestReport {
	status := "error"
	if it.OK {
		if it.CachedTokens > 0 {
			status = "hit"
		} else {
			status = "miss"
		}
	}
	ratio := 0.0
	if it.PromptTokens > 0 {
		ratio = float64(it.CachedTokens) / float64(it.PromptTokens) * 100
	}
	region, _ := it.Meta["region"].(string)
	regionHeader, _ := it.Meta["regionHeader"].(string)
	targetName := it.TargetName
	if v, ok := it.Meta["targetLabel"].(string); ok && v != "" {
		targetName = v
	}
	return RequestReport{
		Index: it.Index + 1, TargetID: it.TargetID, TargetName: targetName,
		Model: it.Model, Protocol: it.Protocol, RequestTime: it.StartedAt,
		Warmup: warmup, Status: status, HTTPStatus: it.Status,
		LatencyMs: it.LatencyMs, PromptTokens: it.PromptTokens,
		CachedTokens: it.CachedTokens, CacheWriteTokens: it.CacheWriteTokens,
		CacheRatio: ratio, Region: region, RegionHeader: regionHeader,
		RequestID: it.RequestID, Error: it.ErrorMessage, ErrorType: it.ErrorType,
		Cost: it.Cost, ReasoningTokens: it.ReasoningTokens,
		ResponseModel: it.ResponseModelName(), Empty200: isEmpty200Item(it),
	}
}

func buildReport(jobs []job, skipped []ModelReport, requests []RequestReport, cfg *Config, sess *engine.Session) *Report {
	type key = cacheModelKey
	models := make(map[key]*ModelReport, len(jobs))
	latency := make(map[key]float64, len(jobs))
	for _, j := range jobs {
		k := key{j.info.ID, j.spec.Model}
		models[k] = &ModelReport{
			TargetID: j.info.ID, TargetName: j.spec.Label, Model: j.spec.Model,
			Protocol: string(j.info.Protocol), Endpoint: j.endpoint,
			Regions: map[string]int64{},
		}
	}

	summary := Summary{Models: len(jobs), Regions: map[string]int64{}}
	for _, r := range requests {
		k := key{r.TargetID, r.Model}
		m := models[k]
		if m == nil {
			continue
		}
		// 成本按整次运行累计，包含预热；其他指标只统计实测请求。
		summary.Cost += r.Cost
		if r.Warmup {
			m.Warmups++
			summary.Warmups++
			continue
		}
		m.Requests++
		summary.Requests++
		if r.Status == "error" {
			m.Failed++
			summary.Failed++
			continue
		}
		m.Succeeded++
		summary.Succeeded++
		m.InputTokens += int64(r.PromptTokens)
		summary.InputTokens += int64(r.PromptTokens)
		m.CachedTokens += int64(r.CachedTokens)
		summary.CachedTokens += int64(r.CachedTokens)
		latency[k] += r.LatencyMs
		summary.AvgLatencyMs += r.LatencyMs
		if r.Region != "" && r.Region != "-" {
			m.Regions[r.Region]++
			summary.Regions[r.Region]++
		}
		if r.Status == "hit" {
			m.Hits++
			summary.Hits++
		}
	}

	for k, m := range models {
		if m.Succeeded == 0 {
			continue
		}
		m.HitRate = float64(m.Hits) / float64(m.Succeeded) * 100
		if m.InputTokens > 0 {
			m.CacheRate = float64(m.CachedTokens) / float64(m.InputTokens) * 100
		}
		m.AvgLatencyMs = latency[k] / float64(m.Succeeded)
	}
	if summary.Succeeded > 0 {
		summary.HitRate = float64(summary.Hits) / float64(summary.Succeeded) * 100
		if summary.InputTokens > 0 {
			summary.CacheRate = float64(summary.CachedTokens) / float64(summary.InputTokens) * 100
		}
		summary.AvgLatencyMs /= float64(summary.Succeeded)
	} else {
		summary.AvgLatencyMs = 0
	}
	summary.Planned = int64(len(jobs)) * int64(cfg.Count)
	summary.ElapsedMs = float64(sess.ElapsedMs())
	analyzeCacheAnomalies(cfg, requests, models, &summary)

	outModels := make([]ModelReport, 0, len(models)+len(skipped))
	outModels = append(outModels, skipped...)
	for _, m := range models {
		outModels = append(outModels, *m)
	}
	sort.Slice(outModels, func(i, j int) bool {
		if outModels[i].TargetName != outModels[j].TargetName {
			return outModels[i].TargetName < outModels[j].TargetName
		}
		return outModels[i].Model < outModels[j].Model
	})
	sort.Slice(requests, func(i, j int) bool {
		if requests[i].TargetName != requests[j].TargetName {
			return requests[i].TargetName < requests[j].TargetName
		}
		if requests[i].Model != requests[j].Model {
			return requests[i].Model < requests[j].Model
		}
		if requests[i].Warmup != requests[j].Warmup {
			return requests[i].Warmup
		}
		return requests[i].Index < requests[j].Index
	})

	return &Report{
		Models:   outModels,
		Requests: requests,
		Summary:  summary,
		Notes: []string{
			"命中判定：上游 usage 中 cached_tokens（OpenAI）或 cachedContentTokenCount（Gemini）> 0；失败请求不计入命中率分母。",
			"缓存命中依赖相同前缀与上游实际缓存策略；本工具只测量，不强制缓存。",
			"支持 OpenAI Chat Completions / Responses 与 Gemini generateContent；Claude 的 cache_control 不在本模块口径内。",
			"Gemini 使用隐式缓存，需模型支持且前缀达到模型的最小缓存 Token；prompt_cache_key 仅对 OpenAI 生效。",
			"异常检测不预设固定比例：当成功缓存请求在多个不同输入长度下集中到同一缓存比例桶，或约分后集中在小分母整数比时，标记疑似固定比例拆分；阈值均可在配置中调整。",
			"空包 200、零思考与推理 Token 按请求统计；零思考仅在 Gemini 且 prompt Token 达到配置阈值时判定，采样不足时仅作提示不强行下结论。",
			"Region 来自响应头；不同网关的头名不统一，可在高级参数中覆盖正则。",
		},
	}
}

func (m *Module) Summary(sess *engine.Session) model.RunSummary {
	base := sess.Headline()
	if rep, ok := sess.ModuleResult().(*Report); ok {
		base.Data = rep
		models := make([]string, 0, len(rep.Models))
		for _, x := range rep.Models {
			if x.Model != "" {
				models = append(models, x.Model)
			}
		}
		base.Models = models
	}
	if sess.StopRequested() && base.Planned > base.Total {
		base.Canceled = base.Planned - base.Total
	}
	return base
}

func buildLongSystemPrompt(repeat int) string {
	const base = "You are an enterprise cloud architecture assistant. " +
		"Follow strict engineering standards covering distributed tracing, " +
		"idempotent API design, circuit breakers, exponential backoff, " +
		"zero-downtime schema migrations, observability metrics, and KV cache routing. "
	var b strings.Builder
	for i := 1; i <= repeat; i++ {
		fmt.Fprintf(&b, "[Rule %03d] %s\n", i, base)
	}
	return strings.TrimSpace(b.String())
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
