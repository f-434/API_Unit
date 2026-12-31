package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

const (
	maxTextCapture    = 256 << 10
	maxRequestCapture = 8 << 20
	maxBodyCapture    = 1 << 20
	itemChannelCap    = 4096
	batchSize         = 300
)

type RetryPolicy struct {
	MaxRetries     int  `json:"maxRetries"`
	BackoffMs      int  `json:"backoffMs"`
	MaxBackoffMs   int  `json:"maxBackoffMs"`
	RetryOn429     bool `json:"retryOn429"`
	RetryOn5xx     bool `json:"retryOn5xx"`
	RetryOnNetwork bool `json:"retryOnNetwork"`
}

type ExecRequest struct {
	Target      protocol.TargetInfo
	Model       string
	Protocol    model.Protocol
	Messages    []protocol.ChatMessage
	MaxTokens   int
	Temperature *float64
	TopP        *float64
	Stream      bool
	Stop        []string
	Seed        *int
	Timeout     time.Duration
	Retry       RetryPolicy
	Capture     bool

	TokenizerStrategy tokens.Strategy
	LocalPrompt       bool
	// LocalTokensOverride 是提示词库中按口径手工维护的本地 Token 基准。
	// 大于 0 时优先于分词器估算；来源标记为 manual。
	LocalTokensOverride int
	// LocalTokensBaseline 是命中的基准路径，用于报告回显与回填预填。
	LocalTokensBaseline string

	CaseID     string
	CaseName   string
	Category   string
	Severity   string
	Repetition int
	Meta       map[string]any

	// PostProcess runs after the response is parsed and before the item is
	// recorded/persisted. Modules use it to attach verdicts or judge results.
	PostProcess func(ctx context.Context, it *model.Item)

	// PostProcessOutcome 在 HTTP 响应解析完成后、PostProcess 之前调用。
	// 需要读取响应头（例如提取 Region）但不想落库整组响应头的模块使用它。
	PostProcessOutcome func(it *model.Item, out *protocol.Outcome)

	// RequestOverride allows a module to send a fully customized request
	// (tools, history, multimodal parts, safety settings, ...).
	RequestOverride *protocol.ChatRequest

	// AllowEmptyWithUsage 允许 2xx 但无可见内容、且响应仍上报 prompt usage 的结果按成功处理。
	// Token 审计/注入检测只需要输入 Token，max_tokens 很小时空正文不应算失败。
	AllowEmptyWithUsage bool
}

type Session struct {
	RunID string
	Kind  model.RunKind

	store   *store.Store
	client  *protocol.Client
	counter *tokens.Counter

	ctx     context.Context
	cancel  context.CancelFunc
	started time.Time

	live *liveState
	hub  *Hub

	itemCh     chan model.Item
	itemsOpen  atomic.Bool
	itemMu     sync.RWMutex
	writerDone chan struct{}
	pumpStop   chan struct{}
	pumpWG     sync.WaitGroup

	pumpOnce sync.Once
	stopFlag atomic.Bool
	finished atomic.Bool

	inflight atomic.Int64
	seq      atomic.Int64

	limiter   *rate.Limiter
	limiterMu sync.Mutex

	// samplingDrops 按“目标 + 模型”缓存本次运行中已确认不支持的采样参数
	// （例如新版 Claude 模型已废弃 temperature），后续请求直接省略，
	// 避免每次都先收到 400 再更正。
	samplingMu    sync.Mutex
	samplingDrops map[string]map[string]bool

	prices     []model.Price
	persistErr atomic.Value
	moduleRes  atomic.Value
}

func NewSession(runID string, kind model.RunKind, st *store.Store, client *protocol.Client, counter *tokens.Counter, prices []model.Price) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		RunID:         runID,
		Kind:          kind,
		store:         st,
		client:        client,
		counter:       counter,
		ctx:           ctx,
		cancel:        cancel,
		started:       time.Now(),
		live:          newLiveState(runID, string(kind)),
		hub:           newHub(),
		itemCh:        make(chan model.Item, itemChannelCap),
		writerDone:    make(chan struct{}),
		pumpStop:      make(chan struct{}),
		prices:        prices,
		samplingDrops: map[string]map[string]bool{},
	}
	s.itemsOpen.Store(true)
	return s
}

func (s *Session) StartPumps() {
	go s.writerLoop()
	s.pumpWG.Add(2)
	go func() { defer s.pumpWG.Done(); s.samplerLoop() }()
	go func() { defer s.pumpWG.Done(); s.broadcastLoop() }()
}

func (s *Session) Context() context.Context { return s.ctx }
func (s *Session) StartedAt() time.Time     { return s.started }
func (s *Session) ElapsedMs() int64         { return time.Since(s.started).Milliseconds() }

func (s *Session) SetRateLimit(rps float64) {
	s.limiterMu.Lock()
	defer s.limiterMu.Unlock()
	if rps > 0 {
		burst := int(rps)
		if burst < 1 {
			burst = 1
		}
		s.limiter = rate.NewLimiter(rate.Limit(rps), burst)
	} else {
		s.limiter = nil
	}
}

func (s *Session) waitLimit(ctx context.Context) error {
	s.limiterMu.Lock()
	lim := s.limiter
	s.limiterMu.Unlock()
	if lim == nil {
		return nil
	}
	return lim.Wait(ctx)
}

func (s *Session) SetPlanned(n int64)               { s.live.setPlanned(n) }
func (s *Session) AddPlanned(n int64)               { s.live.mu.Lock(); s.live.planned += n; s.live.mu.Unlock() }
func (s *Session) SetPhase(p string)                { s.live.setPhase(p) }
func (s *Session) SetCurrentModel(m string)         { s.live.setCurrentModel(m) }
func (s *Session) AddExtra(key string, delta int64) { s.live.addExtra(key, delta) }
func (s *Session) SetExtra(key string, v any)       { s.live.setExtra(key, v) }
func (s *Session) GetExtra(key string) any {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.extra[key]
}
func (s *Session) AddCanceled(n int64) { s.live.addCanceled(n) }
func (s *Session) Stop() {
	s.stopFlag.Store(true)
	s.cancel()
}

func (s *Session) StopRequested() bool { return s.stopFlag.Load() }
func (s *Session) Err() error          { return s.ctx.Err() }
func (s *Session) Inflight() int64     { return s.inflight.Load() }

func (s *Session) BaseSummary() model.RunSummary { return s.live.headline(float64(s.ElapsedMs())) }

func (s *Session) Headline() model.RunSummary { return s.live.headline(float64(s.ElapsedMs())) }

func (s *Session) FinalAggregate() (model.Aggregate, []model.ModelAggregate) {
	return s.live.finalAggregate(float64(s.ElapsedMs()))
}

func (s *Session) Counter() *tokens.Counter { return s.counter }

type moduleResultBox struct{ V any }

// SetModuleResult stores a module-specific report that Summary can read after
// Run returns. It is deliberately not part of Live.Extra so large reports are
// not re-broadcast over SSE every 500ms.
func (s *Session) SetModuleResult(v any) { s.moduleRes.Store(&moduleResultBox{V: v}) }

func (s *Session) ModuleResult() any {
	if v, ok := s.moduleRes.Load().(*moduleResultBox); ok && v != nil {
		return v.V
	}
	return nil
}

// Record persists an item produced outside Session.Exec. Modules that need
// request shapes Exec cannot express (OpenAI Responses, remote MCP, a
// client-side tool-call loop) use this to keep live metrics, SSE updates and
// SQLite persistence on the same path as the built-in modules.
func (s *Session) Record(it model.Item) model.Item {
	if it.RunID == "" {
		it.RunID = s.RunID
	}
	it.Index = int(s.seq.Add(1) - 1)
	if it.StartedAt == 0 {
		it.StartedAt = model.NowMs()
	}
	if it.StartOffsetMs == 0 {
		it.StartOffsetMs = float64(time.Since(s.started).Microseconds()) / 1000.0
	}
	if it.Meta == nil {
		it.Meta = map[string]any{}
	}
	if it.TotalTokens < it.PromptTokens+it.CompletionTokens {
		it.TotalTokens = it.PromptTokens + it.CompletionTokens
	}
	if it.TokenSource == "" {
		if it.PromptTokens > 0 || it.CompletionTokens > 0 {
			it.TokenSource = "usage"
		} else {
			it.TokenSource = "none"
		}
	}
	if it.Cost == 0 {
		it.Cost = s.costFor(it.Model, it)
	}
	endpoint, _ := it.Meta["endpoint"].(string)
	s.live.record(it, endpoint)
	s.enqueueItem(it)
	return it
}

// enqueueItem 在持有读锁时投递，避免与 closeItems 并发关闭通道产生竞态。
func (s *Session) enqueueItem(it model.Item) {
	s.itemMu.RLock()
	defer s.itemMu.RUnlock()
	if !s.itemsOpen.Load() {
		return
	}
	select {
	case s.itemCh <- it:
	default:
		// Never block generation on the writer; persistence is best-effort
		// once the buffer is saturated.
		s.live.addExtra("persistDropped", 1)
	}
}

func (s *Session) LiveSnapshot() *model.Live {
	l := s.live.snapshot(false)
	return &l
}

func (s *Session) Subscribe() (int, chan []byte, []byte, bool) {
	id, ch, ok := s.hub.subscribe()
	if !ok {
		return 0, nil, nil, false
	}
	live := s.live.snapshot(false)
	live.Status = s.live.currentStatus()
	return id, ch, frame("snapshot", live), true
}

func (s *Session) Unsubscribe(id int) { s.hub.unsubscribe(id) }

func (s *Session) publishFinal(status model.RunStatus, errMsg string) {
	s.live.setStatus(string(status))
	if errMsg != "" {
		s.live.setError(errMsg)
	}
	s.live.sampleActive(0)
	live := s.live.snapshot(true)
	live.Status = string(status)
	live.ActiveConcurrency = 0
	s.hub.broadcast(frame("snapshot", live))
	done := map[string]any{"runId": s.RunID, "status": string(status), "error": errMsg}
	s.hub.broadcast(frame("done", done))
	s.hub.close()
}

func (s *Session) broadcastLoop() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.pumpStop:
			return
		case <-t.C:
			if !s.hub.hasSubscribers() {
				continue
			}
			live := s.live.snapshot(false)
			live.Status = s.live.currentStatus()
			if b, err := json.Marshal(live); err == nil {
				s.hub.broadcast([]byte("event: update\ndata: " + string(b) + "\n\n"))
			}
		}
	}
}

func (s *Session) samplerLoop() {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-s.pumpStop:
			return
		case <-t.C:
			s.live.sampleActive(s.inflight.Load())
		}
	}
}

func (s *Session) writerLoop() {
	defer close(s.writerDone)
	batch := make([]model.Item, 0, batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := s.store.InsertItems(batch); err != nil {
			log.Printf("persist run %s items: %v", s.RunID, err)
			s.persistErr.Store(err.Error())
		}
		batch = batch[:0]
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case it, ok := <-s.itemCh:
			if !ok {
				flush()
				return
			}
			batch = append(batch, it)
			if len(batch) >= batchSize {
				flush()
			}
		case <-t.C:
			flush()
		}
	}
}

func (s *Session) closeItems() {
	s.itemMu.Lock()
	if s.itemsOpen.CompareAndSwap(true, false) {
		close(s.itemCh)
	}
	s.itemMu.Unlock()
	<-s.writerDone
}

func (s *Session) stopPumps() {
	s.pumpOnce.Do(func() {
		close(s.pumpStop)
		s.pumpWG.Wait()
	})
}

// Exec performs one logical request (with optional retries) and records it.
// The boolean return is false when the request was canceled by a run stop.
func (s *Session) Exec(ctx context.Context, req ExecRequest) (model.Item, bool) {
	startOffset := float64(time.Since(s.started).Microseconds()) / 1000.0
	index := int(s.seq.Add(1) - 1)
	startedAt := model.NowMs()
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	strategy := tokens.NormalizeStrategy(string(req.TokenizerStrategy))
	maxAttempts := retryAttempts(req.Retry)
	backoff := req.Retry.BackoffMs
	if backoff <= 0 {
		backoff = 500
	}
	maxBackoff := req.Retry.MaxBackoffMs
	if maxBackoff <= 0 {
		maxBackoff = 5000
	}

	var chatReq protocol.ChatRequest
	if req.RequestOverride != nil {
		chatReq = *req.RequestOverride
		if len(chatReq.Messages) == 0 {
			chatReq.Messages = req.Messages
		}
		if req.MaxTokens > 0 {
			chatReq.MaxTokens = req.MaxTokens
		}
		if req.Temperature != nil {
			chatReq.Temperature = req.Temperature
		}
		if req.TopP != nil {
			chatReq.TopP = req.TopP
		}
		if len(req.Stop) > 0 {
			chatReq.Stop = req.Stop
		}
		if req.Seed != nil {
			chatReq.Seed = req.Seed
		}
	} else {
		chatReq = protocol.ChatRequest{
			Model:       req.Model,
			Messages:    req.Messages,
			MaxTokens:   req.MaxTokens,
			Temperature: req.Temperature,
			TopP:        req.TopP,
			Stream:      req.Stream,
			Stop:        req.Stop,
			Seed:        req.Seed,
		}
	}
	chatReq.Model = req.Model
	chatReq.Stream = req.Stream
	msgs := chatReq.Messages
	target := req.Target
	if target.Protocol == "" {
		target.Protocol = req.Protocol
	}
	// 同一运行内按“目标 + 模型”复用采样参数兼容性结论，直接省略已知
	// 不被支持的参数，避免每个请求都先失败一次再更正。
	capKey := samplingCacheKey(target.ID, req.Model)
	droppedParams := s.applyKnownSamplingDrops(capKey, &chatReq)

	s.inflight.Add(1)
	defer s.inflight.Add(-1)

	attemptStart := time.Now()
	var out *protocol.Outcome
	var lastErr error
	attempts := 0
	emptyCompletionAllowed := false
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attempts = attempt
		if err := s.waitLimit(ctx); err != nil {
			lastErr = err
			break
		}
		actx, cancel := context.WithTimeout(ctx, timeout)
		attemptStart = time.Now()
		out, lastErr = s.client.Do(actx, target, chatReq)
		cancel()
		// 采样参数兼容性动态更正：上游明确拒绝 temperature / top_p / top_k
		// 时（例如新版 Claude 返回 400 “`temperature` is deprecated for this
		// model.”），移除对应参数后立即重试。这类更正不占用用户配置的
		// 失败重试次数；每轮至少移除一个参数，因此循环必然收敛。
		for lastErr == nil && out != nil && !out.OK {
			removed := protocol.StripSamplingParams(&chatReq, protocol.RejectedSamplingParams(out))
			if len(removed) == 0 {
				break
			}
			s.rememberSamplingDrops(capKey, removed)
			droppedParams = append(droppedParams, removed...)
			if err := s.waitLimit(ctx); err != nil {
				lastErr = err
				break
			}
			actx, cancel := context.WithTimeout(ctx, timeout)
			attemptStart = time.Now()
			out, lastErr = s.client.Do(actx, target, chatReq)
			cancel()
		}
		if allowEmptyOutcomeWithUsage(out, req.AllowEmptyWithUsage) {
			out.OK = true
			out.ErrorCode = ""
			out.ErrorMessage = ""
			emptyCompletionAllowed = true
		}
		if lastErr == nil && out != nil && out.OK {
			break
		}
		if attempt >= maxAttempts || !shouldRetry(out, lastErr, req.Retry, ctx) {
			break
		}
		delay := millisecondsDuration(backoff)
		maxDelay := millisecondsDuration(maxBackoff)
		for i := 1; i < attempt; i++ {
			if delay >= maxDelay/2 {
				delay = maxDelay
				break
			}
			delay *= 2
		}
		if delay > maxDelay {
			delay = maxDelay
		}
		if ra := retryAfter(out); ra > delay {
			delay = ra
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			lastErr = ctx.Err()
		}
		if ctx.Err() != nil {
			break
		}
	}

	canceled := errors.Is(ctx.Err(), context.Canceled) || errors.Is(lastErr, context.Canceled)
	if canceled {
		s.live.addCanceled(1)
		it := model.Item{
			RunID: s.RunID, Index: index, Attempts: attempts, TargetID: target.ID, TargetName: target.Name,
			Model: req.Model, Protocol: string(resolveProtocolName(target, req)), StartedAt: startedAt,
			StartOffsetMs: startOffset, Status: 0, OK: false, ErrorType: "canceled", ErrorMessage: "请求已取消",
			CaseID: req.CaseID, CaseName: req.CaseName, Category: req.Category, Severity: req.Severity,
			Repetition: req.Repetition, Meta: copyMeta(req.Meta),
		}
		return it, false
	}

	it := model.Item{
		RunID: s.RunID, Index: index, Attempts: attempts,
		TargetID: target.ID, TargetName: target.Name, Model: req.Model,
		Protocol: string(resolveProtocolName(target, req)),
		CaseID:   req.CaseID, CaseName: req.CaseName, Category: req.Category, Severity: req.Severity,
		Repetition: req.Repetition, StartedAt: startedAt, StartOffsetMs: startOffset,
		Meta: copyMeta(req.Meta),
	}
	if out != nil {
		it.Status = out.Status
		it.OK = out.OK
		it.LatencyMs = out.LatencyMs
		it.TTFTMs = out.TTFTMs
		it.GenerationMs = out.GenerationMs
		it.RequestID = out.RequestID
		it.FinishReason = out.FinishReason
		it.PromptTokens = out.Usage.Prompt
		it.CompletionTokens = out.Usage.Completion
		it.TotalTokens = out.Usage.Total
		it.CachedTokens = out.Usage.Cached
		it.CacheWriteTokens = out.Usage.CacheWrite
		it.ReasoningTokens = out.Usage.Reasoning
	}
	if it.LatencyMs == 0 {
		it.LatencyMs = float64(time.Since(attemptStart).Microseconds()) / 1000.0
	}

	estimated := false
	localTokens := 0
	localSource := ""
	needLocal := req.LocalPrompt || it.PromptTokens == 0
	if req.LocalTokensOverride > 0 && strategy != tokens.StrategyNone {
		// 手工维护的基准对该渠道的口径而言就是实际输入 Token 数，
		// 同时用于在响应缺少 usage 时兜底。
		localTokens = req.LocalTokensOverride
		localSource = "manual"
		if it.OK && it.PromptTokens == 0 {
			it.PromptTokens = localTokens
			estimated = true
		}
	} else if needLocal && len(msgs) > 0 && strategy != tokens.StrategyNone {
		if strategy == tokens.StrategyOnline {
			octx, ocancel := context.WithTimeout(ctx, 20*time.Second)
			r, oerr := s.counter.CountOnline(octx, target, req.Model, msgs)
			ocancel()
			if oerr == nil {
				localTokens = r.Tokens
				localSource = r.Source
				if it.OK && it.PromptTokens == 0 {
					it.PromptTokens = r.Tokens
					estimated = true
				}
			} else {
				r = s.counter.CountChat(req.Model, msgs, tokens.StrategyAuto)
				localTokens = r.Tokens
				localSource = r.Source
				it.Meta = ensureMeta(it.Meta)
				it.Meta["onlineCountError"] = oerr.Error()
				if it.OK && it.PromptTokens == 0 {
					it.PromptTokens = r.Tokens
					estimated = true
				}
			}
		} else {
			r := s.counter.CountChat(req.Model, msgs, strategy)
			localTokens = r.Tokens
			localSource = r.Source
			if it.OK && it.PromptTokens == 0 {
				it.PromptTokens = r.Tokens
				estimated = true
			}
		}
	}
	if it.OK && it.CompletionTokens == 0 && out != nil {
		textToCount := out.Text
		if textToCount == "" {
			textToCount = out.Reasoning
		}
		if textToCount != "" {
			r := s.counter.CountText(req.Model, textToCount, strategy)
			it.CompletionTokens = r.Tokens
			estimated = true
		}
	}
	if it.TotalTokens < it.PromptTokens+it.CompletionTokens {
		it.TotalTokens = it.PromptTokens + it.CompletionTokens
	}
	switch {
	case out != nil && out.Usage.Reported && out.Usage.PromptKnown && out.Usage.CompKnown:
		if estimated {
			it.TokenSource = "mixed"
		} else {
			it.TokenSource = "usage"
		}
	case it.PromptTokens > 0 || it.CompletionTokens > 0:
		if estimated || (out != nil && !out.Usage.Reported) {
			it.TokenSource = "estimated"
		} else {
			it.TokenSource = "mixed"
		}
	default:
		it.TokenSource = "none"
	}
	it.LocalPromptTokens = localTokens
	it.Cost = s.costFor(req.Model, it)
	if out != nil && out.GenerationMs > 0 {
		if it.CompletionTokens > 1 {
			it.TPOTMs = out.GenerationMs / float64(it.CompletionTokens-1)
		} else if out.TextChunks > 1 {
			it.TPOTMs = out.GenerationMs / float64(out.TextChunks-1)
		}
	}
	if out != nil {
		text := out.Text
		if text == "" {
			text = out.Reasoning
		}
		it.OutputPreview = preview(text, 600)
		if req.Capture {
			if len(text) > maxTextCapture || len(out.RequestJSON) > maxRequestCapture || len(out.ResponseJSON) > maxBodyCapture {
				out.Truncated = true
			}
			it.OutputText = truncateBytes(text, maxTextCapture)
			it.RequestJSON = truncateBytes(out.RequestJSON, maxRequestCapture)
			it.ResponseJSON = truncateBytes(out.ResponseJSON, maxBodyCapture)
		}
	}

	if !it.OK {
		it.ErrorType, it.ErrorMessage = classifyFailure(out, lastErr, &it)
	}
	if it.Meta == nil {
		it.Meta = map[string]any{}
	}
	if emptyCompletionAllowed {
		it.Meta["emptyCompletionAllowed"] = true
	}
	it.Meta["attempts"] = attempts
	if len(droppedParams) > 0 {
		// 记录本次请求为了让上游接受而省略的采样参数，便于在运行详情里核对。
		it.Meta["droppedParams"] = dedupeStrings(droppedParams)
	}
	it.Meta["localPromptTokens"] = localTokens
	if localSource != "" {
		it.Meta["localSource"] = localSource
	}
	if localSource == "manual" && req.LocalTokensBaseline != "" {
		it.Meta["localBaseline"] = req.LocalTokensBaseline
	}
	if out != nil {
		it.Meta["endpoint"] = out.Endpoint
		it.Meta["responseBytes"] = out.ResponseBytes
		it.Meta["chunkCount"] = out.ChunkCount
		it.Meta["usageReported"] = out.Usage.Reported
		it.Meta["promptUsage"] = out.Usage.PromptKnown
		it.Meta["completionUsage"] = out.Usage.CompKnown
		if out.Truncated {
			it.Meta["truncated"] = true
		}
		if out.ErrorCode != "" {
			it.Meta["errorCode"] = out.ErrorCode
		}
		if out.UpstreamModel != "" {
			// Keep the actual response model even when it matches the request:
			// the UI shows it as a first-class column and older runs only have
			// the meta copy.
			it.ResponseModel = out.UpstreamModel
			it.Meta["upstreamModel"] = out.UpstreamModel
		}
	}
	if s.persistErr.Load() != nil {
		it.Meta["persistWarning"] = s.persistErr.Load()
	}

	endpoint := ""
	if out != nil {
		endpoint = out.Endpoint
	}
	if req.PostProcessOutcome != nil && out != nil {
		req.PostProcessOutcome(&it, out)
	}
	if req.PostProcess != nil {
		req.PostProcess(ctx, &it)
	}
	s.live.record(it, endpoint)
	s.enqueueItem(it)
	return it, true
}

// allowEmptyOutcomeWithUsage 判断一个原本被判为 empty 的 2xx 响应能否在
// token 审计场景下按成功处理：必须仍上报了有效的 prompt usage，安全拦截/拒绝
// 等错误码（blocked）不在此列。
func allowEmptyOutcomeWithUsage(out *protocol.Outcome, allowed bool) bool {
	if !allowed || out == nil || out.OK {
		return false
	}
	if out.Status < 200 || out.Status >= 300 {
		return false
	}
	if out.ErrorCode != "empty" {
		return false
	}
	return out.Usage.PromptKnown && out.Usage.Prompt > 0
}

func resolveProtocolName(t protocol.TargetInfo, req ExecRequest) model.Protocol {
	if req.Protocol != "" && req.Protocol != model.ProtocolAuto {
		return req.Protocol
	}
	if t.Protocol != "" && t.Protocol != model.ProtocolAuto {
		return t.Protocol
	}
	return model.InferProtocol(req.Model)
}

func (s *Session) EstimateCost(modelName string, prompt, completion, cached, write int) float64 {
	return s.costFor(modelName, model.Item{
		PromptTokens: prompt, CompletionTokens: completion,
		CachedTokens: cached, CacheWriteTokens: write,
	})
}

func (s *Session) costFor(modelName string, it model.Item) float64 {
	price, ok := matchPrice(s.prices, modelName)
	if !ok {
		return 0
	}
	cached := float64(it.CachedTokens)
	write := float64(it.CacheWriteTokens)
	prompt := float64(it.PromptTokens) - cached - write
	if prompt < 0 {
		prompt = 0
	}
	cost := prompt/1e6*price.InputPerM + cached/1e6*price.CacheReadPerM +
		write/1e6*price.CacheWritePerM + float64(it.CompletionTokens)/1e6*price.OutputPerM
	// 防御异常价格/Token 数导致 +Inf，避免摘要无法序列化。
	if math.IsNaN(cost) || math.IsInf(cost, 0) {
		return 0
	}
	return cost
}

func matchPrice(prices []model.Price, modelName string) (model.Price, bool) {
	m := strings.ToLower(strings.TrimSpace(modelName))
	last := m
	if i := strings.LastIndexAny(m, "/:"); i >= 0 {
		last = m[i+1:]
	}
	for _, p := range prices {
		pat := strings.ToLower(strings.TrimSpace(p.Pattern))
		if pat == "" {
			continue
		}
		if pat == m || pat == last {
			return p, true
		}
		if strings.Contains(pat, "*") && (wildcardMatch(pat, m) || wildcardMatch(pat, last)) {
			return p, true
		}
	}
	return model.Price{}, false
}

func wildcardMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "" {
			continue
		}
		idx := strings.Index(s, parts[i])
		if idx < 0 {
			return false
		}
		s = s[idx+len(parts[i]):]
	}
	tail := parts[len(parts)-1]
	return strings.HasSuffix(s, tail)
}

// samplingCacheKey 以“目标 + 模型”为键缓存采样参数兼容性，模型名统一小写，
// 避免大小写差异导致缓存不命中。
func samplingCacheKey(targetID, modelName string) string {
	return targetID + "\x00" + strings.ToLower(strings.TrimSpace(modelName))
}

// applyKnownSamplingDrops 在发送前移除本次运行中已确认不支持的采样参数，
// 返回实际移除的参数名。
func (s *Session) applyKnownSamplingDrops(key string, req *protocol.ChatRequest) []string {
	s.samplingMu.Lock()
	drops := s.samplingDrops[key]
	s.samplingMu.Unlock()
	if len(drops) == 0 {
		return nil
	}
	params := make([]string, 0, len(drops))
	for p := range drops {
		params = append(params, p)
	}
	return protocol.StripSamplingParams(req, params)
}

// rememberSamplingDrops 记住上游拒绝的采样参数，供同一运行内的后续请求复用。
func (s *Session) rememberSamplingDrops(key string, params []string) {
	if len(params) == 0 {
		return
	}
	s.samplingMu.Lock()
	defer s.samplingMu.Unlock()
	set := s.samplingDrops[key]
	if set == nil {
		set = map[string]bool{}
		s.samplingDrops[key] = set
	}
	for _, p := range params {
		set[p] = true
	}
}

// dedupeStrings 按出现顺序去重。
func dedupeStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

const maxDuration = time.Duration(1<<63 - 1)

// millisecondsDuration 将毫秒数换算为 time.Duration，超出范围时饱和，
// 避免取消上限后的极大退避值溢出为负数。
func millisecondsDuration(ms int) time.Duration {
	if ms <= 0 {
		return 0
	}
	if int64(ms) > int64(maxDuration)/int64(time.Millisecond) {
		return maxDuration
	}
	return time.Duration(ms) * time.Millisecond
}

func retryAttempts(p RetryPolicy) int {
	n := p.MaxRetries
	if n < 0 {
		n = 0
	}
	maxInt := int(^uint(0) >> 1)
	if n >= maxInt {
		return maxInt
	}
	return n + 1
}

func shouldRetry(out *protocol.Outcome, err error, p RetryPolicy, ctx context.Context) bool {
	if p.MaxRetries <= 0 || ctx.Err() != nil {
		return false
	}
	if err != nil {
		if !p.RetryOnNetwork {
			return false
		}
		return !errors.Is(err, context.Canceled)
	}
	if out == nil {
		return false
	}
	switch out.Status {
	case 429:
		return p.RetryOn429
	case 408, 409, 425:
		return p.RetryOn5xx
	}
	if out.Status >= 500 {
		return p.RetryOn5xx
	}
	if out.Status == 0 {
		return p.RetryOnNetwork
	}
	// Protocol/stream hiccups on a 2xx are worth one retry when enabled.
	if out.Status >= 200 && out.Status < 300 && out.ErrorMessage != "" &&
		(out.StreamError || out.ErrorCode == "protocol" || out.ErrorCode == "empty") {
		return p.RetryOn5xx
	}
	return false
}

func retryAfter(out *protocol.Outcome) time.Duration {
	if out == nil || out.Header == nil {
		return 0
	}
	v := strings.TrimSpace(out.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if sec, err := strconv.Atoi(v); err == nil && sec > 0 && sec <= 10 {
		return time.Duration(sec) * time.Second
	}
	if t, err := time.Parse(time.RFC1123, v); err == nil {
		d := time.Until(t)
		if d > 0 && d <= 10*time.Second {
			return d
		}
	}
	return 0
}

func classifyFailure(out *protocol.Outcome, err error, it *model.Item) (string, string) {
	if err != nil {
		msg := err.Error()
		if out != nil && out.ErrorMessage != "" {
			msg = out.ErrorMessage
		}
		if errors.Is(err, context.DeadlineExceeded) || protocol.IsTimeout(err) {
			return "timeout", msg
		}
		return "network", msg
	}
	if out == nil {
		return "network", "没有收到响应"
	}
	if out.Status >= 400 {
		msg := out.ErrorMessage
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", out.Status)
		}
		if out.ErrorCode != "" && !strings.Contains(msg, out.ErrorCode) {
			msg = "[" + out.ErrorCode + "] " + msg
		}
		switch out.Status {
		case 401, 403:
			if strings.Contains(strings.ToLower(out.ErrorCode+" "+msg), "quota") {
				return "quota", msg
			}
			return "auth", msg
		case 429:
			return "rate_limit", msg
		case 404:
			return "not_found", msg
		case 503:
			if strings.Contains(strings.ToLower(out.ErrorCode+" "+msg), "model_not_found") ||
				strings.Contains(strings.ToLower(msg), "no available channel") {
				return "no_channel", msg
			}
			return "server", msg
		case 400, 422:
			return "bad_request", msg
		}
		if out.Status >= 500 {
			return "server", msg
		}
		return "client", msg
	}
	msg := out.ErrorMessage
	if out.ErrorCode != "" && !strings.Contains(msg, out.ErrorCode) {
		msg = "[" + out.ErrorCode + "] " + msg
	}
	switch out.ErrorCode {
	case "parse":
		return "parse", msg
	case "prompt_blocked", "blocked":
		return "blocked", msg
	case "empty":
		return "empty", msg
	case "protocol":
		return "protocol", msg
	}
	if out.StreamError {
		return "stream", msg
	}
	return "api", msg
}

// preview 将空白折叠为单个空格并截断到 n 个字符，避免为超大响应创建临时切片。
func preview(s string, n int) string {
	if n <= 0 {
		return ""
	}
	var b strings.Builder
	count := 0
	needSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				needSpace = true
			}
			continue
		}
		if count >= n {
			break
		}
		if needSpace {
			if count >= n {
				break
			}
			b.WriteByte(' ')
			count++
			needSpace = false
		}
		if count >= n {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func ensureMeta(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func copyMeta(m map[string]any) map[string]any {
	if len(m) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(m)+4)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func frame(event string, payload any) []byte {
	b, err := json.Marshal(payload)
	if err != nil {
		b = []byte(`{}`)
	}
	return []byte("event: " + event + "\ndata: " + string(b) + "\n\n")
}

func (l *liveState) currentStatus() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.status == "" {
		return string(model.StatusRunning)
	}
	return l.status
}

// FinishSession stops pumps, flushes results and publishes the final state.
func (s *Session) FinishSession(status model.RunStatus, errMsg string) {
	s.finished.Store(true)
	s.cancel()
	s.stopPumps()
	s.closeItems()
	s.publishFinal(status, errMsg)
}
