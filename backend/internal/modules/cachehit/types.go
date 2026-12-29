package cachehit

import "apiunit/internal/engine"

// TargetSpec 是一个“上游 + 模型”的组合。缓存命中测试支持 OpenAI
// （Chat Completions / Responses）与 Gemini（generateContent）；其他协议会在报告中标记为未执行。
type TargetSpec struct {
	TargetID string `json:"targetId"`
	Model    string `json:"model"`
	Protocol string `json:"protocol,omitempty"`
	Label    string `json:"label,omitempty"`
}

// Config 是一次 Prompt Caching 命中率测试的配置。
type Config struct {
	Targets         []TargetSpec       `json:"targets"`
	Count           int                `json:"count"`        // 每个模型的实测请求数
	Concurrency     int                `json:"concurrency"`  // 实测阶段的在途请求数
	Warmup          bool               `json:"warmup"`       // 是否先发送预热请求
	WarmupWaitMs    *int               `json:"warmupWaitMs"` // 预热后等待时间；nil 表示未设置
	APIStyle        string             `json:"apiStyle"`     // chat | responses（仅 OpenAI 生效）
	CacheKey        string             `json:"cacheKey"`     // 可选 prompt_cache_key（仅 OpenAI 生效）
	SystemPrompt    string             `json:"systemPrompt"` // 留空自动生成
	PrefixRepeat    int                `json:"prefixRepeat"` // 自动前缀重复次数
	UserPrompt      string             `json:"userPrompt"`
	MaxOutputTokens int                `json:"maxOutputTokens"`
	TimeoutMs       int                `json:"timeoutMs"`
	Retry           engine.RetryPolicy `json:"retry"`
	Capture         bool               `json:"capture"` // 保存请求/响应正文
	// RegionHeaderRegex / RegionValueRegex 用于适配不同网关的 Region 响应头。
	RegionHeaderRegex string `json:"regionHeaderRegex,omitempty"`
	RegionValueRegex  string `json:"regionValueRegex,omitempty"`
	// VaryInput 控制是否在共享前缀后追加不同长度的后缀，用于让总输入
	// Token 数产生差异，从而区分自然前缀缓存与固定比例拆分。nil 默认开启。
	VaryInput *bool `json:"varyInput,omitempty"`
	// Anomaly 控制通用异常检测阈值；全部可配置，代码不写死任何固定比例。
	Anomaly AnomalyConfig `json:"anomaly,omitempty"`
}

// AnomalyConfig 是缓存命中异常检测的通用配置。
type AnomalyConfig struct {
	Enabled                     *bool   `json:"enabled,omitempty"`
	MinSamples                  int     `json:"minSamples,omitempty"`
	RatioPrecision              int     `json:"ratioPrecision,omitempty"`
	ConcentrationThresholdPct   float64 `json:"concentrationThresholdPct,omitempty"`
	MinDistinctInputs           int     `json:"minDistinctInputs,omitempty"`
	MaxSimpleDenominator        int     `json:"maxSimpleDenominator,omitempty"`
	ZeroThinkingMinPromptTokens int     `json:"zeroThinkingMinPromptTokens,omitempty"`
}

func (c *Config) varyInput() bool {
	if c.VaryInput == nil {
		return true
	}
	return *c.VaryInput
}

func (a *AnomalyConfig) enabled() bool {
	if a.Enabled == nil {
		return true
	}
	return *a.Enabled
}

// Report 是持久化到 RunSummary.Data 的模块报告。
type Report struct {
	Models   []ModelReport   `json:"models"`
	Requests []RequestReport `json:"requests"`
	Summary  Summary         `json:"summary"`
	Notes    []string        `json:"notes"`
}

// Summary 是整个运行的汇总。命中率与缓存占比只统计实测且成功的请求，
// 预热和失败请求不进入分母。
type Summary struct {
	Models           int              `json:"models"`
	Requests         int64            `json:"requests"`
	Planned          int64            `json:"planned"`
	Succeeded        int64            `json:"succeeded"`
	Failed           int64            `json:"failed"`
	Warmups          int64            `json:"warmups"`
	Hits             int64            `json:"hits"`
	HitRate          float64          `json:"hitRate"`
	InputTokens      int64            `json:"inputTokens"`
	CachedTokens     int64            `json:"cachedTokens"`
	CacheRate        float64          `json:"cacheRate"`
	AvgLatencyMs     float64          `json:"avgLatencyMs"`
	Regions          map[string]int64 `json:"regions,omitempty"`
	ElapsedMs        float64          `json:"elapsedMs"`
	Cost             float64          `json:"cost"`
	FixedRatioCount  int64            `json:"fixedRatioCount"`
	SuspiciousModels int              `json:"suspiciousModels"`
	Empty200         int64            `json:"empty200"`
	ZeroThinking     int64            `json:"zeroThinking"`
	ReasoningTokens  int64            `json:"reasoningTokens"`
}

// ModelReport 是一个上游 + 模型的汇总。
type ModelReport struct {
	TargetID              string           `json:"targetId"`
	TargetName            string           `json:"targetName"`
	Model                 string           `json:"model"`
	Protocol              string           `json:"protocol"`
	Endpoint              string           `json:"endpoint,omitempty"`
	Requests              int64            `json:"requests"`
	Succeeded             int64            `json:"succeeded"`
	Failed                int64            `json:"failed"`
	Warmups               int64            `json:"warmups"`
	Hits                  int64            `json:"hits"`
	HitRate               float64          `json:"hitRate"`
	InputTokens           int64            `json:"inputTokens"`
	CachedTokens          int64            `json:"cachedTokens"`
	CacheRate             float64          `json:"cacheRate"`
	AvgLatencyMs          float64          `json:"avgLatencyMs"`
	Regions               map[string]int64 `json:"regions,omitempty"`
	Error                 string           `json:"error,omitempty"`
	ReasoningTokens       int64            `json:"reasoningTokens"`
	AvgReasoningTokens    float64          `json:"avgReasoningTokens"`
	Empty200              int64            `json:"empty200"`
	ZeroThinking          int64            `json:"zeroThinking"`
	ZeroThinkingRate      float64          `json:"zeroThinkingRate"`
	SuspiciousFixedRatio  bool             `json:"suspiciousFixedRatio"`
	FixedRatioCount       int64            `json:"fixedRatioCount"`
	FixedRatioRate        float64          `json:"fixedRatioRate"`
	DominantCacheRatioPct float64          `json:"dominantCacheRatioPct,omitempty"`
	FixedRatioMetric      string           `json:"fixedRatioMetric,omitempty"`
	FixedRatioRule        string           `json:"fixedRatioRule,omitempty"`
	AnomalyFlags          []string         `json:"anomalyFlags,omitempty"`
	Groups                []BehaviorGroup  `json:"groups,omitempty"`
}

// BehaviorGroup 是按异常行为聚类后的子线画像；没有渠道 ID 响应头时只能
// 区分行为类型，无法映射到具体上游账号。
type BehaviorGroup struct {
	Key                string  `json:"key"`
	Name               string  `json:"name"`
	Requests           int64   `json:"requests"`
	Succeeded          int64   `json:"succeeded"`
	Failed             int64   `json:"failed"`
	Hits               int64   `json:"hits"`
	HitRate            float64 `json:"hitRate"`
	InputTokens        int64   `json:"inputTokens"`
	CachedTokens       int64   `json:"cachedTokens"`
	CacheRate          float64 `json:"cacheRate"`
	AvgLatencyMs       float64 `json:"avgLatencyMs"`
	AvgReasoningTokens float64 `json:"avgReasoningTokens"`
	Empty200           int64   `json:"empty200"`
	ZeroThinking       int64   `json:"zeroThinking"`
}

// RequestReport 是单条请求的命中记录。
type RequestReport struct {
	Index            int      `json:"index"`
	TargetID         string   `json:"targetId"`
	TargetName       string   `json:"targetName"`
	Model            string   `json:"model"`
	Protocol         string   `json:"protocol"`
	RequestTime      int64    `json:"requestTime"`
	Warmup           bool     `json:"warmup"`
	Status           string   `json:"status"` // hit | miss | error
	HTTPStatus       int      `json:"httpStatus"`
	LatencyMs        float64  `json:"latencyMs"`
	PromptTokens     int      `json:"promptTokens"`
	CachedTokens     int      `json:"cachedTokens"`
	CacheWriteTokens int      `json:"cacheWriteTokens"`
	CacheRatio       float64  `json:"cacheRatio"`
	Region           string   `json:"region,omitempty"`
	RegionHeader     string   `json:"regionHeader,omitempty"`
	RequestID        string   `json:"requestId,omitempty"`
	Error            string   `json:"error,omitempty"`
	ErrorType        string   `json:"errorType,omitempty"`
	Cost             float64  `json:"cost"`
	ReasoningTokens  int      `json:"reasoningTokens,omitempty"`
	ResponseModel    string   `json:"responseModel,omitempty"`
	Empty200         bool     `json:"empty200,omitempty"`
	ZeroThinking     bool     `json:"zeroThinking,omitempty"`
	Flags            []string `json:"flags,omitempty"`
}
