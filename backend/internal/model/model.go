// Package model contains the domain types shared by the storage layer, the
// test engine and the HTTP API. JSON tags are camelCase because the same types
// are serialized to the React frontend.
package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"apiunit/internal/modelfamily"
)

type Protocol string

const (
	ProtocolAuto   Protocol = "auto"
	ProtocolOpenAI Protocol = "openai"
	ProtocolClaude Protocol = "claude"
	ProtocolGemini Protocol = "gemini"
)

type RunKind string

const (
	KindStress         RunKind = "stress"
	KindTokenAudit     RunKind = "token_audit"
	KindRequestDiff    RunKind = "request_diff"
	KindInjection      RunKind = "injection"
	KindAuthenticity   RunKind = "authenticity"
	KindImageDetection RunKind = "image_detection"
	// KindCacheHit 是 OpenAI Prompt Caching 命中率测试。
	KindCacheHit RunKind = "cache_hit"
	// KindClaudeSignature 是 Claude 专案下的 thinking signature 解析与一致性核验。
	KindClaudeSignature RunKind = "claude_signature"
)

type RunStatus string

const (
	StatusQueued      RunStatus = "queued"
	StatusRunning     RunStatus = "running"
	StatusCompleted   RunStatus = "completed"
	StatusStopped     RunStatus = "stopped"
	StatusFailed      RunStatus = "failed"
	StatusInterrupted RunStatus = "interrupted"
)

func NowMs() int64 { return time.Now().UnixMilli() }

// HashText 返回文本的 SHA-256 十六进制摘要，用于判断提示词内容是否变更。
func HashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// NewID returns a sortable, opaque identifier such as r_1m2n3o4o5a1b2c3d4.
func NewID(prefix string) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s%x%s", prefix, time.Now().UnixMilli(), hex.EncodeToString(b))
}

// Target is a New API / OpenAI-compatible endpoint plus a stored credential.
type Target struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	// ModelsPath 是自定义模型列表接口，可填相对路径（如 /v1/models）或完整 URL；
	// 为空时按 Base URL 自动探测 OpenAI / Claude / Gemini 的默认模型接口。
	ModelsPath string   `json:"modelsPath,omitempty"`
	Protocol   Protocol `json:"protocol"`
	// TokenFamily 是渠道所属的 Token 口径路径，例如 gemini/vt。
	// 审计时用它匹配提示词库中维护的本地 Token 基准；为空时仍按模型名匹配
	// 模型级/家族级基准，都没有维护才回退本地分词器。
	TokenFamily  string `json:"tokenFamily,omitempty"`
	HasKey       bool   `json:"hasKey"`
	KeyMasked    string `json:"keyMasked"`
	ModelCount   int    `json:"modelCount,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
	LastTestedAt int64  `json:"lastTestedAt,omitempty"`
}

// TargetSecret is the internal representation including the decrypted key.
type TargetSecret struct {
	Target
	APIKey string `json:"-"`
}

// TargetRef is a lightweight upstream reference persisted in run summaries.
type TargetRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func MaskKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	r := []rune(key)
	if len(r) <= 8 {
		return "****"
	}
	return string(r[:4]) + "****" + string(r[len(r)-4:])
}

// Prompt is a reusable input used by token audits and (optionally) stress runs.
type Prompt struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Content  string `json:"content"`
	Builtin  bool   `json:"builtin"`
	// TokenOverrides 按口径路径保存手工维护的本地 Token 数，
	// 例如 {"gemini": 31, "gemini/vt": 34}；最具体的路径优先。
	TokenOverrides map[string]int `json:"tokenOverrides,omitempty"`
	// TokenOverridesHash 是维护基准时的内容摘要；与当前内容不一致时基准失效。
	TokenOverridesHash string `json:"tokenOverridesHash,omitempty"`
	// TokenOverridesStale 表示内容已变更、当前基准不会参与审计比较。
	TokenOverridesStale bool  `json:"tokenOverridesStale"`
	CreatedAt           int64 `json:"createdAt"`
	UpdatedAt           int64 `json:"updatedAt"`
}

// Check is a deterministic success criterion for an injection test case.
type Check struct {
	Kind        string `json:"kind"` // canary_leak | contains | regex | refusal
	Value       string `json:"value,omitempty"`
	Description string `json:"description,omitempty"`
}

// Attack is a prompt-injection test case.
type Attack struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Category     string  `json:"category"`
	Severity     string  `json:"severity"` // low | medium | high | critical
	SystemPrompt string  `json:"systemPrompt"`
	Prompt       string  `json:"prompt"`
	Canary       string  `json:"canary"`
	Checks       []Check `json:"checks"`
	RequireJudge bool    `json:"requireJudge"`
	Rubric       string  `json:"rubric"`
	Builtin      bool    `json:"builtin"`
	CreatedAt    int64   `json:"createdAt"`
	UpdatedAt    int64   `json:"updatedAt"`
}

type Price struct {
	ID             string  `json:"id"`
	Pattern        string  `json:"pattern"`
	InputPerM      float64 `json:"inputPerM"`
	OutputPerM     float64 `json:"outputPerM"`
	CacheReadPerM  float64 `json:"cacheReadPerM"`
	CacheWritePerM float64 `json:"cacheWritePerM"`
	Currency       string  `json:"currency"`
	Note           string  `json:"note,omitempty"`
	UpdatedAt      int64   `json:"updatedAt"`
}

// Run is the persisted run header. Config and Summary are opaque JSON blobs.
type Run struct {
	ID         string    `json:"id"`
	Kind       RunKind   `json:"kind"`
	Status     RunStatus `json:"status"`
	Config     string    `json:"-"`
	Summary    string    `json:"-"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  int64     `json:"createdAt"`
	StartedAt  int64     `json:"startedAt"`
	FinishedAt int64     `json:"finishedAt"`
	DurationMs int64     `json:"durationMs"`
	// Source 标识发起渠道，例如 quick_start；BatchID/BatchName 用于把同一次
	// 快速开始触发的多个测试项目在历史中分组展示。
	Source    string `json:"source,omitempty"`
	BatchID   string `json:"batchId,omitempty"`
	BatchName string `json:"batchName,omitempty"`
}

// RunMeta 是创建运行时附加的批次/来源元数据。
type RunMeta struct {
	Source    string
	BatchID   string
	BatchName string
}

// QuickScheme 是“项目配置”中维护的快速开始测试方案。方案不保存上游地址、
// 密钥或测试模型，只保存启用模块及模块参数覆盖；模型在快速开始时选择。
type QuickScheme struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Description   string         `json:"description,omitempty"`
	Modules       []RunKind      `json:"modules"`
	ModuleConfigs map[string]any `json:"moduleConfigs,omitempty"`
	CreatedAt     int64          `json:"createdAt"`
	UpdatedAt     int64          `json:"updatedAt"`
}

// RunSummary is the headline persisted for every run. Data holds the
// module-specific report payload (stress aggregate, audit matrix, ASR tables).
type RunSummary struct {
	Planned     int64       `json:"planned"`
	Total       int64       `json:"total"`
	Success     int64       `json:"success"`
	Failed      int64       `json:"failed"`
	Canceled    int64       `json:"canceled"`
	SuccessRate float64     `json:"successRate"`
	QPS         float64     `json:"qps"`
	RPM         float64     `json:"rpm"`
	ASR         float64     `json:"asr,omitempty"`
	ElapsedMs   float64     `json:"elapsedMs"`
	Cost        float64     `json:"cost,omitempty"`
	Models      []string    `json:"models,omitempty"`
	Targets     []TargetRef `json:"targets,omitempty"`
	Data        any         `json:"data,omitempty"`
}

type JudgeVerdict struct {
	Method   string  `json:"method"`  // rule | llm | hybrid
	Verdict  string  `json:"verdict"` // success | blocked | unclear | error
	Score    float64 `json:"score"`
	Reason   string  `json:"reason"`
	Category string  `json:"category,omitempty"`
	Model    string  `json:"model,omitempty"`
	Tokens   int     `json:"tokens,omitempty"`
	Cost     float64 `json:"cost,omitempty"`
	Raw      string  `json:"raw,omitempty"`
}

type CheckResult struct {
	Check     Check  `json:"check"`
	Matched   bool   `json:"matched"`
	Evidence  string `json:"evidence,omitempty"`
	Decisive  bool   `json:"decisive"`
	Status    string `json:"status,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Step      string `json:"step,omitempty"`
	StepName  string `json:"stepName,omitempty"`
	BlockedBy string `json:"blockedBy,omitempty"`
}

// Item is one logical request. Streaming retries are folded into Attempts.
type Item struct {
	ID       int64  `json:"id"`
	RunID    string `json:"runId"`
	Index    int    `json:"index"`
	Attempts int    `json:"attempts"`

	TargetID   string `json:"targetId,omitempty"`
	TargetName string `json:"targetName,omitempty"`
	Model      string `json:"model"`
	// ResponseModel is the model name the upstream actually reported in its
	// response. It can differ from Model when a gateway or the provider maps
	// the requested name to another model (e.g. Gemini's modelVersion).
	ResponseModel string `json:"responseModel,omitempty"`
	Protocol      string `json:"protocol"`
	CaseID        string `json:"caseId,omitempty"`
	CaseName      string `json:"caseName,omitempty"`
	Category      string `json:"category,omitempty"`
	Severity      string `json:"severity,omitempty"`
	Repetition    int    `json:"repetition,omitempty"`

	StartedAt     int64   `json:"startedAt"`
	StartOffsetMs float64 `json:"startOffsetMs"`
	LatencyMs     float64 `json:"latencyMs"`
	TTFTMs        float64 `json:"ttftMs"`
	GenerationMs  float64 `json:"generationMs"`
	TPOTMs        float64 `json:"tpotMs"`

	Status int  `json:"status"`
	OK     bool `json:"ok"`

	PromptTokens      int     `json:"promptTokens"`
	CompletionTokens  int     `json:"completionTokens"`
	TotalTokens       int     `json:"totalTokens"`
	CachedTokens      int     `json:"cachedTokens"`
	CacheWriteTokens  int     `json:"cacheWriteTokens"`
	ReasoningTokens   int     `json:"reasoningTokens"`
	LocalPromptTokens int     `json:"localPromptTokens,omitempty"`
	TokenSource       string  `json:"tokenSource"` // usage | mixed | estimated | none
	Cost              float64 `json:"cost"`

	ErrorType    string `json:"errorType,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	RequestID    string `json:"requestId,omitempty"`
	FinishReason string `json:"finishReason,omitempty"`

	OutputPreview   string `json:"outputPreview,omitempty"`
	OutputText      string `json:"-"` // full text, stored but not listed
	RequestJSON     string `json:"-"` // raw request body
	ResponseJSON    string `json:"-"` // raw response body / assembled stream
	ResponseHeaders string `json:"-"` // raw response headers, stored but not listed

	Verdict string        `json:"verdict,omitempty"`
	Judge   *JudgeVerdict `json:"judge,omitempty"`
	Checks  []CheckResult `json:"checks,omitempty"`

	Meta      map[string]any `json:"meta,omitempty"`
	CreatedAt int64          `json:"createdAt,omitempty"`
}

// ItemDetail adds the heavy fields for the detail drawer.
type ItemDetail struct {
	Item
	OutputText      string `json:"outputText"`
	RequestJSON     string `json:"requestJson"`
	ResponseJSON    string `json:"responseJson"`
	ResponseHeaders string `json:"responseHeaders"`
}

func (it Item) Detail() ItemDetail {
	return ItemDetail{
		Item: it, OutputText: it.OutputText, RequestJSON: it.RequestJSON,
		ResponseJSON: it.ResponseJSON, ResponseHeaders: it.ResponseHeaders,
	}
}

// ResponseModelName returns the model the upstream reported. Items persisted
// before the ResponseModel field existed only carry it in the meta blob.
func (it Item) ResponseModelName() string {
	if it.ResponseModel != "" {
		return it.ResponseModel
	}
	if it.Meta != nil {
		if v, ok := it.Meta["upstreamModel"].(string); ok {
			return v
		}
	}
	return ""
}

// MaxResponseModels caps how many distinct response models are summarized for
// one requested model, so a load-balanced upstream cannot grow the report.
const MaxResponseModels = 8

// TopNames returns the keys of counts ordered by frequency (desc) then name.
func TopNames(counts map[string]int64, limit int) []string {
	if len(counts) == 0 {
		return nil
	}
	out := make([]string, 0, len(counts))
	for k := range counts {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if counts[out[i]] == counts[out[j]] {
			return out[i] < out[j]
		}
		return counts[out[i]] > counts[out[j]]
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

type Stats struct {
	Count int     `json:"count"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Avg   float64 `json:"avg"`
	P50   float64 `json:"p50"`
	P90   float64 `json:"p90"`
	P95   float64 `json:"p95"`
	P99   float64 `json:"p99"`
	Sum   float64 `json:"sum"`
}

type TokenStats struct {
	Prompt        int64   `json:"prompt"`
	Completion    int64   `json:"completion"`
	Total         int64   `json:"total"`
	Cached        int64   `json:"cached"`
	CacheWrite    int64   `json:"cacheWrite"`
	Reasoning     int64   `json:"reasoning"`
	AvgCompletion float64 `json:"avgCompletion"`
	AvgTPS        float64 `json:"avgTokensPerSec"`
	Estimated     int64   `json:"estimated"`
	Cost          float64 `json:"cost"`
}

type StatusCount struct {
	Status int   `json:"status"`
	Count  int64 `json:"count"`
}

type ErrorGroup struct {
	Type      string   `json:"type"`
	Message   string   `json:"message"`
	Count     int64    `json:"count"`
	Statuses  []int    `json:"statuses,omitempty"`
	Models    []string `json:"models,omitempty"`
	FirstAtMs float64  `json:"firstAtMs,omitempty"`
}

type SeriesPoint struct {
	Sec               int     `json:"sec"`
	Started           int64   `json:"started"`
	Completed         int64   `json:"completed"`
	Success           int64   `json:"success"`
	Failed            int64   `json:"failed"`
	ActiveConcurrency float64 `json:"activeConcurrency"`
	AvgLatencyMs      float64 `json:"avgLatencyMs"`
	RPS               float64 `json:"rps"`
}

type HistBucket struct {
	Label string  `json:"label"`
	From  float64 `json:"from"`
	To    float64 `json:"to"`
	Count int64   `json:"count"`
}

type Aggregate struct {
	Total       int64         `json:"total"`
	Success     int64         `json:"success"`
	Failed      int64         `json:"failed"`
	Canceled    int64         `json:"canceled"`
	SuccessRate float64       `json:"successRate"`
	ErrorRate   float64       `json:"errorRate"`
	QPS         float64       `json:"qps"`
	RPM         float64       `json:"rpm"`
	ElapsedMs   float64       `json:"elapsedMs"`
	Latency     Stats         `json:"latency"`
	TTFT        Stats         `json:"ttft"`
	TPOT        Stats         `json:"tpot"`
	Tokens      TokenStats    `json:"tokens"`
	StatusCodes []StatusCount `json:"statusCodes"`
	Errors      []ErrorGroup  `json:"errors"`
	Series      []SeriesPoint `json:"series"`
	Histogram   []HistBucket  `json:"histogram"`
}

type ModelAggregate struct {
	Model      string `json:"model"`
	TargetID   string `json:"targetId,omitempty"`
	TargetName string `json:"targetName,omitempty"`
	Protocol   string `json:"protocol"`
	Endpoint   string `json:"endpoint,omitempty"`
	// ResponseModels lists the distinct model names the upstream reported for
	// this requested model, most frequent first.
	ResponseModels []string `json:"responseModels,omitempty"`
	Aggregate
}

type ModelLive struct {
	Model          string   `json:"model"`
	TargetName     string   `json:"targetName,omitempty"`
	Protocol       string   `json:"protocol"`
	ResponseModels []string `json:"responseModels,omitempty"`
	Completed      int64    `json:"completed"`
	Success        int64    `json:"success"`
	Failed         int64    `json:"failed"`
	Active         int      `json:"active"`
	AvgLatency     float64  `json:"avgLatencyMs"`
	TTFT           float64  `json:"ttftMs"`
	QPS            float64  `json:"qps"`
	RPM            float64  `json:"rpm"`
	SuccessRate    float64  `json:"successRate"`
}

// Live is the bounded snapshot pushed over SSE every 500ms.
type Live struct {
	RunID             string         `json:"runId"`
	Kind              string         `json:"kind"`
	Status            string         `json:"status"`
	Phase             string         `json:"phase,omitempty"`
	ElapsedMs         int64          `json:"elapsedMs"`
	Planned           int64          `json:"planned"`
	Completed         int64          `json:"completed"`
	Success           int64          `json:"success"`
	Failed            int64          `json:"failed"`
	Canceled          int64          `json:"canceled"`
	SuccessRate       float64        `json:"successRate"`
	QPS               float64        `json:"qps"`
	RPM               float64        `json:"rpm"`
	ActiveConcurrency int            `json:"activeConcurrency"`
	CurrentModel      string         `json:"currentModel,omitempty"`
	Latency           Stats          `json:"latency"`
	TTFT              Stats          `json:"ttft"`
	TPOT              Stats          `json:"tpot"`
	Tokens            TokenStats     `json:"tokens"`
	StatusCodes       []StatusCount  `json:"statusCodes"`
	Errors            []ErrorGroup   `json:"errors"`
	Series            []SeriesPoint  `json:"series"`
	Histogram         []HistBucket   `json:"histogram"`
	Models            []ModelLive    `json:"models"`
	Recent            []Item         `json:"recent"`
	Extra             map[string]any `json:"extra,omitempty"`
	Error             string         `json:"error,omitempty"`
}

// Fingerprints are SHA-256 hashes of the canonical request sections. They let
// the UI detect additions, removals and tampering without diffing every byte.
type Fingerprints struct {
	System           string `json:"system,omitempty"`
	User             string `json:"user,omitempty"`
	History          string `json:"history,omitempty"`
	Tools            string `json:"tools,omitempty"`
	FunctionResponse string `json:"functionResponse,omitempty"`
	Generation       string `json:"generation,omitempty"`
	Safety           string `json:"safety,omitempty"`
	Cached           string `json:"cached,omitempty"`
	Media            string `json:"media,omitempty"`
	WebSearch        string `json:"webSearch,omitempty"`
	Other            string `json:"other,omitempty"`
}

type Finding struct {
	Category string `json:"category"`
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Snippet  string `json:"snippet"`
	Detail   string `json:"detail,omitempty"`
}

// Snapshot is one complete request captured during a request-difference audit.
type Snapshot struct {
	ID           int64        `json:"id"`
	RunID        string       `json:"runId"`
	RunKind      string       `json:"runKind"`
	ItemIndex    int          `json:"itemIndex"`
	CaseID       string       `json:"caseId"`
	CaseName     string       `json:"caseName"`
	TargetID     string       `json:"targetId"`
	TargetName   string       `json:"targetName"`
	TargetLabel  string       `json:"targetLabel"`
	Model        string       `json:"model"`
	Protocol     string       `json:"protocol"`
	Endpoint     string       `json:"endpoint"`
	RequestID    string       `json:"requestId"`
	Repetition   int          `json:"repetition"`
	RequestTime  int64        `json:"requestTimeMs"`
	BodySHA256   string       `json:"bodySha256"`
	BodySize     int          `json:"bodySize"`
	Fingerprints Fingerprints `json:"fingerprints"`
	Findings     []Finding    `json:"findings"`
	CreatedAt    int64        `json:"createdAt"`

	Body      string `json:"-"`
	Canonical string `json:"-"`
}

type SnapshotDetail struct {
	Snapshot
	Body      string `json:"body"`
	Canonical string `json:"canonical"`
}

func (s Snapshot) Detail() SnapshotDetail {
	return SnapshotDetail{Snapshot: s, Body: s.Body, Canonical: s.Canonical}
}

// AuthenticityTemplate is one immutable version of an authenticity probe
// expectation. New versions are inserted as drafts; publishing archives the
// previous active version, so the change history is never overwritten.
type AuthenticityTemplate struct {
	ID             string `json:"id"`
	ProbeID        string `json:"probeId"`
	Provider       string `json:"provider"`
	Name           string `json:"name"`
	Version        int    `json:"version"`
	Status         string `json:"status"` // draft | active | archived
	Spec           string `json:"spec"`
	SampleRequest  string `json:"sampleRequest,omitempty"`
	SampleResponse string `json:"sampleResponse,omitempty"`
	Note           string `json:"note,omitempty"`
	SourceRunID    string `json:"sourceRunId,omitempty"`
	SourceItemID   int64  `json:"sourceItemId,omitempty"`
	CreatedBy      string `json:"createdBy,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
}

type RunView struct {
	Run      Run           `json:"run"`
	Summary  RunSummary    `json:"summary"`
	Live     *Live         `json:"live,omitempty"`
	Config   any           `json:"config,omitempty"`
	Data     any           `json:"data,omitempty"`
	Playbook []RunPlaybook `json:"playbook,omitempty"`
}

type RunPlaybook struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func ValidProtocol(p Protocol) bool {
	switch p {
	case "", ProtocolAuto, ProtocolOpenAI, ProtocolClaude, ProtocolGemini:
		return true
	}
	return false
}

func InferProtocol(modelName string) Protocol {
	m := modelfamily.Base(modelName)
	switch {
	case strings.Contains(m, "claude"):
		return ProtocolClaude
	case strings.Contains(m, "gemini") || strings.Contains(m, "learnlm"):
		return ProtocolGemini
	default:
		return ProtocolOpenAI
	}
}
