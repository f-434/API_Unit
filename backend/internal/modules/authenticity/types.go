// Package authenticity implements the model-authenticity test kind. It uses
// interface fingerprints, response source detection, model identity/consistency
// checks, thinking-signature verification and optional tool tests (built-in
// tools, hosted MCP/proof page, advisor, intelligence).
package authenticity

import (
	"encoding/json"
	"regexp"
	"strings"

	"apiunit/internal/engine"
)

const (
	VerdictAuthentic    = "authentic"
	VerdictLikely       = "likely"
	VerdictSuspicious   = "suspicious"
	VerdictCounterfeit  = "counterfeit"
	VerdictInconclusive = "inconclusive"
	VerdictError        = "error"
)

const (
	StatusPass = "pass"
	StatusFail = "fail"
	StatusNA   = "na"
	StatusWarn = "warn"
)

const (
	WeightHard       = "hard"
	WeightCapability = "capability"
	WeightMetadata   = "metadata"
	WeightSoft       = "soft"
)

const (
	GroupFingerprint  = "fingerprint"
	GroupSource       = "source"
	GroupIdentity     = "identity"
	GroupConsistency  = "consistency"
	GroupSignature    = "signature"
	GroupIntelligence = "intelligence"
	GroupAdvisor      = "advisor"
	GroupHosted       = "hosted"
	GroupStream       = "stream"
	GroupIntegrity    = "integrity"
	GroupCustom       = "custom"
)

const (
	hostedProfileGeneric = "generic"
	hostedProfileLegacy  = "t1y-legacy"
	hostedProfileCustom  = "custom"
)

type Config struct {
	Targets      []TargetSpec       `json:"targets"`
	Concurrency  int                `json:"concurrency"`
	Repetitions  int                `json:"repetitions"` // full per-model suite repetitions
	TimeoutMs    int                `json:"timeoutMs"`
	Retry        engine.RetryPolicy `json:"retry"`
	Checks       ChecksConfig       `json:"checks"`
	Intelligence IntelligenceConfig `json:"intelligence"`
	Advisor      AdvisorConfig      `json:"advisor"`
	Hosted       HostedConfig       `json:"hosted"`
	BuiltinTool  BuiltinToolConfig  `json:"builtinTool"`
	Stream       StreamConfig       `json:"stream"`
	Integrity    IntegrityConfig    `json:"integrity"`
	Thresholds   Thresholds         `json:"thresholds"`
	// CustomProbes lets advanced users add protocol-agnostic probes without a
	// code change. Each probe is one HTTP request plus deterministic
	// expectations; its request/response is stored like every built-in probe.
	CustomProbes []CustomProbe `json:"customProbes,omitempty"`
}

type CustomProbe struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Protocol string            `json:"protocol,omitempty"` // empty/auto = all protocols
	Method   string            `json:"method,omitempty"`   // POST (default) / GET
	Path     string            `json:"path"`               // relative to the target root, or an absolute URL
	Headers  map[string]string `json:"headers,omitempty"`
	Body     any               `json:"body,omitempty"`
	Expected []Expectation     `json:"expected,omitempty"`
}

type Expectation struct {
	Type  string `json:"type"` // status | json_path | contains | regex | header
	Path  string `json:"path,omitempty"`
	Value string `json:"value,omitempty"`
}

type TargetSpec struct {
	TargetID   string   `json:"targetId"`
	Models     []string `json:"models"`
	Protocol   string   `json:"protocol,omitempty"`
	Label      string   `json:"label,omitempty"`
	AuthMode   string   `json:"authMode,omitempty"`   // api-key (default) | bearer
	APIVersion string   `json:"apiVersion,omitempty"` // Azure only
	// APIStyle 选择 OpenAI 协议的来源探针接口：chat（默认）/ responses / auto。
	// 仅影响来源探针；指纹、身份与一致性仍走 Chat Completions。
	APIStyle string `json:"apiStyle,omitempty"`
}

type ChecksConfig struct {
	Fingerprint bool `json:"fingerprint"`
	Source      bool `json:"source"`
	Identity    bool `json:"identity"`
	Consistency bool `json:"consistency"`
	Signature   bool `json:"signature"`
	// Intelligence 是可选的“智力测试”：让模型生成一段 SVG 骑行动画，
	// 检查输出是否为完整、可预览的 HTML/SVG。默认关闭。
	Intelligence bool `json:"intelligence"`
	// Advisor 是可选的“Claude Advisor Tool”测试：验证 Messages API 的
	// advisor_20260301 服务端工具能被上游接受并实际返回建议。默认关闭。
	Advisor bool `json:"advisor"`
	// BuiltinTool 是可选的“内置工具调用”测试：通过各协议官方内置代码执行
	// 工具（Gemini codeExecution / Claude code_execution / OpenAI code_interpreter）
	// 完成一次确定性计算并校验工具调用与结果。默认关闭。
	BuiltinTool bool `json:"builtinTool"`
	// Stream 是可选的“流式响应真实性”测试：按 StreamConfig.Count 串行发起
	// 多次真实流式请求，校验 SSE 协议字段、回答分块增量与各事件到达时间分布，
	// 识别等模型全部生成完才一次性返回的伪流式。默认关闭。
	Stream bool `json:"stream"`
	// Integrity 是可选的“输入/响应完整性”测试（Gemini）：非法 fileData、
	// 提示词透传与 Token 对账、空包 200、长上下文思考与签名比例等。
	Integrity bool `json:"integrity"`
}

// IntegrityConfig 控制输入/响应完整性检测的参数。所有阈值都可配置，避免
// 把某一次渠道异常的数值写死进检测逻辑。
type IntegrityConfig struct {
	// PromptIDs 引用提示词库中的提示词；默认使用内置模型身份提示词。
	PromptIDs []string `json:"promptIds,omitempty"`
	// AnomalyThresholdPct 用于上游 promptTokenCount 与本地/校准基准的偏差判定，
	// 以及零思考比例等统计告警阈值。
	AnomalyThresholdPct float64 `json:"anomalyThresholdPct,omitempty"`
	// FileURI 是非法 fileData 探针的地址模板；留空时每次运行生成随机不存在地址。
	// 支持 {nonce} 占位符。
	FileURI string `json:"fileUri,omitempty"`
	// FileSamples 是非法 fileData 探针的重复次数，用于覆盖轮询子线。
	FileSamples int `json:"fileSamples,omitempty"`
	// LongContextTokens 是长上下文思考探针的目标输入 Token 数，同时作为
	// 零思考判定的最小输入长度。
	LongContextTokens int `json:"longContextTokens,omitempty"`
	// ThinkingSamples 是长上下文思考探针的重复次数。
	ThinkingSamples int `json:"thinkingSamples,omitempty"`
	// SignatureCharsPerThoughtToken 是 thoughtSignature 长度 / thoughtsTokenCount
	// 的告警阈值；nil 使用默认值，<=0 表示关闭该启发式。
	SignatureCharsPerThoughtToken *float64 `json:"signatureCharsPerThoughtToken,omitempty"`
	// MaxOutputTokens 是完整性探针的 generationConfig.maxOutputTokens；
	// 0 表示不发送该字段，由模型使用默认上限，避免输出被截断造成误判。
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
	// TokenScalingProbe 控制是否对提示词追加可控长度的填充内容，校验上游
	// promptTokenCount 的增量是否与本地估算一致；nil 默认开启。
	TokenScalingProbe *bool `json:"tokenScalingProbe,omitempty"`
	// TokenScalingPadTokens 是缩放探针追加的填充 Token 目标数。
	TokenScalingPadTokens int `json:"tokenScalingPadTokens,omitempty"`
	// FixedReplyPatterns 是固定回复/拦截话术的正则列表；nil 使用内置的
	// 通用问候话术规则，空数组表示关闭该项检测。同时兼容旧配置中以换行
	// 分隔的字符串形式。
	FixedReplyPatterns StringList `json:"fixedReplyPatterns,omitempty"`

	fixedReplyRes []*regexp.Regexp
}

// StringList 兼容 JSON 数组与按行分隔的字符串两种形式。
type StringList []string

func (s *StringList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "null" {
		*s = nil
		return nil
	}
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*s = arr
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	lines := make([]string, 0)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	*s = lines
	return nil
}

// StreamConfig 控制流式响应检测的提示词、输出上限、超时与时间判定阈值。
type StreamConfig struct {
	Prompt        string `json:"prompt,omitempty"`
	MaxTokens     int    `json:"maxTokens,omitempty"`
	TimeoutMs     int    `json:"timeoutMs,omitempty"`
	MinTotalMs    int    `json:"minTotalMs,omitempty"`
	BurstWindowMs int    `json:"burstWindowMs,omitempty"`
	// Count 是单个模型在当前轮次内的流式请求次数，用于识别偶发伪流式。
	Count int `json:"count,omitempty"`
}

// BuiltinToolConfig 控制内置代码执行测试的提示词、期望结果与请求参数。
type BuiltinToolConfig struct {
	Prompt    string `json:"prompt,omitempty"`
	Expected  string `json:"expected,omitempty"`
	MaxTokens int    `json:"maxTokens,omitempty"`
	// ThinkingLevel 为 nil 表示未提供（使用默认 low）；指向空字符串表示
	// 用户显式选择“不指定思考参数”。
	ThinkingLevel *string `json:"thinkingLevel,omitempty"`
	TimeoutMs     int     `json:"timeoutMs,omitempty"`
}

// AdvisorConfig 控制 Claude Advisor Tool 测试的可调参数。默认值对应
// advisor-tool-2026-03-01 beta；beta 名称、版本、工具定义和提示词都可在
// 测试页修改，便于上游协议迭代时无需改代码。
type AdvisorConfig struct {
	ToolType         string `json:"toolType,omitempty"`
	ToolName         string `json:"toolName,omitempty"`
	AdvisorModel     string `json:"advisorModel,omitempty"`
	MaxUses          int    `json:"maxUses,omitempty"`
	AdvisorMaxTokens int    `json:"advisorMaxTokens,omitempty"`
	MaxTokens        int    `json:"maxTokens,omitempty"`
	Prompt           string `json:"prompt,omitempty"`
	BetaHeader       string `json:"betaHeader,omitempty"`
	AnthropicVersion string `json:"anthropicVersion,omitempty"`
}

// IntelligenceConfig 控制智力测试。Modes 多选 svg / math：
//   - svg：让模型生成 SVG 骑行动画，Prompts 是场景主语列表（例如
//     “一名宇航员”“一只橘猫”），每个场景生成一次；Prompt 保留为单场景
//     旧配置的兼容字段；
//   - math：从内置数学题库选择 MathTasks（任务 ID），逐题校验最终整数答案。
type IntelligenceConfig struct {
	Prompt      string   `json:"prompt,omitempty"`
	Prompts     []string `json:"prompts,omitempty"`
	Modes       []string `json:"modes,omitempty"`
	MathTasks   []string `json:"mathTasks,omitempty"`
	MaxTokens   int      `json:"maxTokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	// ThinkingLevel 统一思考等级："" 不指定（模型默认）| low | medium | high | max。
	// 各协议在 intelligence_thinking.go 中映射为对应的 thinking / reasoning 参数。
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

type RequestConfig struct {
	MaxTokens   int
	Temperature *float64
}

// HostedConfig is the non-secret part of the hosted proof configuration. The
// MCP URL/headers and proof-page details live in the encrypted settings store
// and are merged in at run time, so secrets never appear in run config JSON.
type HostedConfig struct {
	Enabled   bool            `json:"enabled"`
	Profile   string          `json:"profile,omitempty"`
	Providers map[string]bool `json:"providers,omitempty"`
	TimeoutMs int             `json:"timeoutMs"`
}

// HostedSettings is persisted encrypted under the authenticity.hosted setting.
type HostedSettings struct {
	Profile        string          `json:"profile"`
	DefaultEnabled bool            `json:"defaultEnabled"`
	Providers      map[string]bool `json:"providers,omitempty"`
	MCP            MCPConfig       `json:"mcp"`
	Proof          ProofConfig     `json:"proof"`
	Legacy         LegacyConfig    `json:"legacy"`
}

type MCPConfig struct {
	ServerLabel       string            `json:"serverLabel"`
	ServerDescription string            `json:"serverDescription"`
	ServerURL         string            `json:"serverUrl"`
	Headers           map[string]string `json:"headers"`
	RequireApproval   string            `json:"requireApproval"`
	ToolName          string            `json:"toolName"`
}

type ProofConfig struct {
	BaseURL            string `json:"baseUrl"`
	Domain             string `json:"domain"`
	PathTemplate       string `json:"pathTemplate"`
	ExpectedNonceField string `json:"expectedNonceField"`
}

type LegacyConfig struct {
	Domain           string         `json:"domain"`
	EnvVar           string         `json:"envVar"`
	ExpectedEnvValue string         `json:"expectedEnvValue"`
	Collection       string         `json:"collection"`
	ExpectedRecord   map[string]any `json:"expectedRecord"`
	Keyword          string         `json:"keyword"`
}

type Thresholds struct {
	MaxResponseBytes int64 `json:"maxResponseBytes"`
}

// Report is stored in RunSummary.Data and rendered by the frontend.
type Report struct {
	Models  []ModelReport `json:"models"`
	Summary VerdictCounts `json:"summary"`
	Notes   []string      `json:"notes"`
}

type VerdictCounts struct {
	Models       int `json:"models"`
	Authentic    int `json:"authentic"`
	Likely       int `json:"likely"`
	Suspicious   int `json:"suspicious"`
	Counterfeit  int `json:"counterfeit"`
	Inconclusive int `json:"inconclusive"`
	Error        int `json:"error"`
	Passed       int `json:"passed"`
	Failed       int `json:"failed"`
	NA           int `json:"na"`
}

type ModelReport struct {
	TargetID      string            `json:"targetId"`
	TargetName    string            `json:"targetName"`
	Model         string            `json:"model"`
	Protocol      string            `json:"protocol"`
	Endpoint      string            `json:"endpoint"`
	ResponseModel string            `json:"responseModel,omitempty"`
	Source        SourceReport      `json:"source"`
	Verdict       string            `json:"verdict"`
	VerdictLabel  string            `json:"verdictLabel"`
	Confidence    string            `json:"confidence"`
	Repetition    int               `json:"repetition,omitempty"`
	Repetitions   int               `json:"repetitions"`
	RepVerdicts   []RepVerdict      `json:"repVerdicts,omitempty"`
	Passed        int               `json:"passed"`
	Failed        int               `json:"failed"`
	NA            int               `json:"na"`
	Total         int               `json:"total"`
	DurationMs    int64             `json:"durationMs"`
	Dimensions    []DimensionReport `json:"dimensions"`
	Checks        []CheckReport     `json:"checks"`
	Challenge     ChallengeReport   `json:"challenge,omitempty"`
	Error         string            `json:"error,omitempty"`
}

type RepVerdict struct {
	Repetition int    `json:"repetition"`
	Verdict    string `json:"verdict"`
	Confidence string `json:"confidence"`
	Passed     int    `json:"passed"`
	Failed     int    `json:"failed"`
	NA         int    `json:"na"`
	DurationMs int64  `json:"durationMs"`
	Error      string `json:"error,omitempty"`
}

type SourceReport struct {
	Name       string   `json:"name"`
	Confidence string   `json:"confidence"` // high | medium | low | unknown
	Evidence   []string `json:"evidence,omitempty"`
	// Gateway 记录响应中检测到的中转网关特征（如 X-Oneapi-Request-Id）。
	// 它与上游来源是两个维度：中转站可以原样转发官方响应，因此网关特征
	// 不再覆盖来源判断，而是单独展示并用于 P2-3 检查。
	Gateway string `json:"gateway,omitempty"`
}

type DimensionReport struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Passed int    `json:"passed"`
	Failed int    `json:"failed"`
	NA     int    `json:"na"`
}

type CheckReport struct {
	ID         string `json:"id"`
	Group      string `json:"group"`
	GroupName  string `json:"groupName"`
	Name       string `json:"name"`
	Status     string `json:"status"` // pass | fail | na | warn
	Weight     string `json:"weight"`
	Evidence   string `json:"evidence,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	CaseID     string `json:"caseId,omitempty"`
	Repetition int    `json:"repetition,omitempty"`
	// 步骤化展示字段：用于前端把同一流程的检查项组织成步骤链，
	// 并说明每一步的目的、结果、失败/未执行原因以及被哪一步阻塞。
	Step       string `json:"step,omitempty"`
	StepName   string `json:"stepName,omitempty"`
	StepIntent string `json:"stepIntent,omitempty"`
	Reason     string `json:"reason,omitempty"`
	BlockedBy  string `json:"blockedBy,omitempty"`
}

type ChallengeReport struct {
	Nonce  string `json:"nonce"`
	Secret string `json:"secret"`
}

func groupName(g string) string {
	switch g {
	case GroupFingerprint:
		return "接口指纹"
	case GroupSource:
		return "响应来源"
	case GroupIdentity:
		return "模型身份"
	case GroupConsistency:
		return "数据一致性"
	case GroupSignature:
		return "思维签名真实性"
	case GroupIntelligence:
		return "智力测试"
	case GroupAdvisor:
		return "Claude Advisor Tool"
	case GroupHosted:
		return "工具调用情况"
	case GroupStream:
		return "流式响应"
	case GroupIntegrity:
		return "输入/响应完整性"
	case GroupCustom:
		return "自定义探针"
	default:
		return "其他"
	}
}

func verdictLabel(v string) string {
	switch v {
	case VerdictAuthentic:
		return "通过"
	case VerdictLikely:
		return "较可信"
	case VerdictSuspicious:
		return "可疑"
	case VerdictCounterfeit:
		return "仿冒"
	case VerdictInconclusive:
		return "证据不足"
	case VerdictError:
		return "执行错误"
	default:
		return v
	}
}
