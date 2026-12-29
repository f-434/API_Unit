import { useEffect, useState } from 'react'
import {
  Button, Col, Collapse, Input, InputNumber, Row, Select, Space, Switch, Tag, Tooltip, Typography,
} from 'antd'
import { DownOutlined, UpOutlined } from '@ant-design/icons'
import type { Attack, Kind, Prompt } from '../types'

type FieldType =
  | 'number' | 'text' | 'textarea' | 'select' | 'switch' | 'tags' | 'lines'
  | 'prompts' | 'attacks' | 'phases'

export interface FieldDef {
  path: string
  label: string
  type: FieldType
  options?: { value: any; label: string }[]
  min?: number
  max?: number
  step?: number
  placeholder?: string
  defaultValue?: any
  advanced?: boolean
  span?: number
  /** 从上下文动态取选项，例如 tokenizers。 */
  optionsKey?: string
  /** 条件显示：参数为当前有效配置读取函数（含默认值）。 */
  when?: (get: (path: string) => any, ctx: ModuleConfigContext) => boolean
  /** tags 模式下的分隔符（例如逗号）。 */
  tokenSeparators?: string[]
}

export interface ModuleConfigContext {
  prompts: Prompt[]
  attacks: Attack[]
  tokenizerStrategies: { id: string; label: string }[]
  targets?: { id: string; name: string }[]
  /** 模型真实性智力测试的数学题目选项（来自后端配置）。 */
  mathTasks?: { id: string; name: string }[]
  /** 按模块 kind 提供依赖设置页的动态默认值，例如“默认启用工具调用”。 */
  moduleDefaults?: Record<string, Record<string, any>>
}

export interface FieldSection {
  title: string
  paths: string[]
  when?: (get: (path: string) => any, ctx: ModuleConfigContext) => boolean
}

const THINKING_OPTIONS = [
  { value: 'auto', label: '自动' },
  { value: 'adaptive', label: 'adaptive' },
  { value: 'budget', label: 'budget' },
  { value: 'off', label: '关闭' },
]

const EFFORT_OPTIONS = ['', 'low', 'medium', 'high', 'xhigh', 'max'].map(v => ({ value: v, label: v || '不设置' }))

const RETRY_FIELDS: FieldDef[] = [
  { path: 'retry.maxRetries', label: '最大重试', type: 'number', min: 0, max: 5, defaultValue: 1, span: 4 },
  { path: 'retry.backoffMs', label: '退避基数 ms', type: 'number', min: 0, max: 60000, defaultValue: 800, span: 4 },
  { path: 'retry.maxBackoffMs', label: '最大退避 ms', type: 'number', min: 0, max: 120000, defaultValue: 5000, span: 4 },
  { path: 'retry.retryOn429', label: '重试 429', type: 'switch', defaultValue: true, span: 4 },
  { path: 'retry.retryOn5xx', label: '重试 5xx', type: 'switch', defaultValue: true, span: 4 },
  { path: 'retry.retryOnNetwork', label: '重试网络错误', type: 'switch', defaultValue: true, span: 4 },
]

const RETRY_PATHS = RETRY_FIELDS.map(f => f.path)

const PHASE_OPTIONS = [
  { value: 'generation_transparent', label: '文生图 transparent' },
  { value: 'generation_opaque', label: '文生图 opaque' },
  { value: 'generation_auto', label: '文生图 auto' },
  { value: 'edit_images_edits', label: '改图 /images/edits' },
  { value: 'edit_alias_edits', label: '改图 /edits' },
  { value: 'chat_generation', label: '聊天生图' },
  { value: 'gemini_generation', label: 'Gemini 文生图' },
  { value: 'gemini_edit', label: 'Gemini 改图' },
]

const MODULE_FIELDS: Record<string, FieldDef[]> = {
  stress: [
    { path: 'promptIds', label: '提示词轮换', type: 'prompts', span: 24 },
    { path: 'request.systemPrompt', label: 'System Prompt', type: 'textarea', span: 12 },
    { path: 'request.prompt', label: 'User Prompt', type: 'textarea', defaultValue: '请用三句话介绍你自己。', span: 12 },
    { path: 'request.maxTokens', label: 'maxTokens', type: 'number', min: 1, max: 32000, defaultValue: 256, span: 4 },
    { path: 'request.temperature', label: 'temperature', type: 'number', min: 0, max: 2, step: 0.1, defaultValue: 0.7, span: 4 },
    { path: 'request.topP', label: 'top_p（可空）', type: 'number', min: 0, max: 1, step: 0.05, span: 4 },
    { path: 'request.stream', label: '流式', type: 'switch', defaultValue: true, span: 4 },
    { path: 'load.mode', label: '负载模式', type: 'select', defaultValue: 'fixed', span: 4, options: [
      { value: 'fixed', label: '固定请求数' },
      { value: 'duration', label: '持续时长' },
      { value: 'ramp', label: '并发爬坡' },
    ] },
    { path: 'load.totalRequests', label: '每模型请求数', type: 'number', min: 1, max: 200000, defaultValue: 20, span: 4,
      when: get => (get('load.mode') || 'fixed') === 'fixed' },
    { path: 'load.concurrency', label: '并发', type: 'number', min: 1, max: 500, defaultValue: 5, span: 4,
      when: get => (get('load.mode') || 'fixed') !== 'ramp' },
    { path: 'load.durationSec', label: '持续秒数', type: 'number', min: 5, max: 3600, step: 5, defaultValue: 60, span: 4,
      when: get => get('load.mode') === 'duration' },
    { path: 'load.rampStart', label: '起始并发', type: 'number', min: 1, max: 500, defaultValue: 1, span: 4,
      when: get => get('load.mode') === 'ramp' },
    { path: 'load.rampEnd', label: '结束并发', type: 'number', min: 1, max: 500, defaultValue: 10, span: 4,
      when: get => get('load.mode') === 'ramp' },
    { path: 'load.rampStep', label: '步长', type: 'number', min: 1, max: 500, defaultValue: 2, span: 4,
      when: get => get('load.mode') === 'ramp' },
    { path: 'load.rampStepSec', label: '每阶段秒数', type: 'number', min: 3, max: 600, defaultValue: 10, span: 4,
      when: get => get('load.mode') === 'ramp' },
    { path: 'load.rpsLimit', label: 'RPS 上限', type: 'number', min: 0, step: 1, defaultValue: 0, span: 4 },
    { path: 'parallelModels', label: '多模型并行', type: 'switch', defaultValue: false, span: 4 },
    { path: 'captureBodies', label: '保存请求/响应正文', type: 'switch', defaultValue: false, span: 4 },
    { path: 'tokenizerStrategy', label: '缺失 usage 估算', type: 'select', optionsKey: 'tokenizers', defaultValue: 'auto', span: 4 },
    { path: 'timeoutMs', label: '单请求超时（ms）', type: 'number', min: 1000, max: 600000, step: 1000, defaultValue: 120000, span: 6 },
    ...RETRY_FIELDS,
  ],
  cache_hit: [
    { path: 'apiStyle', label: '接口（OpenAI）', type: 'select', defaultValue: 'chat', span: 4, options: [
      { value: 'chat', label: 'Chat Completions' },
      { value: 'responses', label: 'Responses' },
    ] },
    { path: 'count', label: '每模型请求数', type: 'number', min: 1, max: 200, defaultValue: 5, span: 4 },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 64, defaultValue: 5, span: 4 },
    { path: 'warmup', label: '预热', type: 'switch', defaultValue: true, span: 4 },
    { path: 'warmupWaitMs', label: '预热后等待 ms', type: 'number', min: 0, max: 60000, defaultValue: 1000, span: 4 },
    { path: 'cacheKey', label: 'prompt_cache_key（仅 OpenAI）', type: 'text', placeholder: '留空不发送', span: 8 },
    { path: 'autoPrompt', label: '自动长前缀', type: 'switch', defaultValue: true, span: 4 },
    { path: 'prefixRepeat', label: '前缀重复次数', type: 'number', min: 1, max: 500, defaultValue: 80, span: 4,
      when: get => get('autoPrompt') !== false },
    { path: 'systemPrompt', label: 'System Prompt', type: 'textarea', placeholder: '所有实测请求共用这段前缀', span: 12,
      when: get => get('autoPrompt') === false },
    { path: 'userPrompt', label: 'User Prompt', type: 'textarea', defaultValue: 'Reply with only: OK', span: 12 },
    { path: 'varyInput', label: '变长输入对照', type: 'switch', defaultValue: true, span: 4 },
    { path: 'anomaly.enabled', label: '异常检测', type: 'switch', defaultValue: true, span: 4 },
    { path: 'anomaly.minSamples', label: '异常最小样本数', type: 'number', min: 2, max: 200, defaultValue: 10, advanced: true, span: 4 },
    { path: 'anomaly.ratioPrecision', label: '比例分桶精度（小数位）', type: 'number', min: 1, max: 8, defaultValue: 3, advanced: true, span: 4 },
    { path: 'anomaly.concentrationThresholdPct', label: '集中度阈值 %', type: 'number', min: 1, max: 100, defaultValue: 50, advanced: true, span: 4 },
    { path: 'anomaly.minDistinctInputs', label: '最小不同输入长度数', type: 'number', min: 1, max: 20, defaultValue: 2, advanced: true, span: 4 },
    { path: 'anomaly.maxSimpleDenominator', label: '约分分母上限', type: 'number', min: 1, max: 1000, defaultValue: 20, advanced: true, span: 4 },
    { path: 'anomaly.zeroThinkingMinPromptTokens', label: '零思考最小 prompt Token', type: 'number', min: 0, max: 1000000, step: 1000, defaultValue: 30000, advanced: true, span: 4 },
    { path: 'maxOutputTokens', label: '输出上限', type: 'number', min: 1, max: 4096, defaultValue: 256, advanced: true, span: 4 },
    { path: 'timeoutMs', label: '单请求超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 120000, advanced: true, span: 4 },
    { path: 'capture', label: '保存正文', type: 'switch', defaultValue: false, advanced: true, span: 4 },
    { path: 'regionHeaderRegex', label: 'Region 头名正则', type: 'text', advanced: true, span: 12 },
    { path: 'regionValueRegex', label: 'Region 值正则', type: 'textarea', advanced: true, span: 12 },
    ...RETRY_FIELDS,
  ],
  token_audit: [
    { path: 'promptIds', label: '审计提示词', type: 'prompts', span: 24 },
    { path: 'repetitions', label: '重复次数', type: 'number', min: 1, max: 20, defaultValue: 3, span: 4 },
    { path: 'maxOutputTokens', label: '输出上限', type: 'number', min: 1, max: 4096, defaultValue: 512, span: 4 },
    { path: 'temperature', label: 'temperature', type: 'number', min: 0, max: 2, step: 0.1, defaultValue: 0, span: 4 },
    { path: 'stream', label: '流式', type: 'switch', defaultValue: false, span: 4 },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 32, defaultValue: 4, span: 4 },
    { path: 'anomalyThresholdPct', label: '异常阈值 %', type: 'number', min: 1, max: 100, defaultValue: 10, span: 4 },
    { path: 'baseline', label: '基线', type: 'select', defaultValue: 'min', span: 4, options: [
      { value: 'min', label: '最小中位数' },
      { value: 'median', label: '中位数' },
    ] },
    { path: 'checkLocal', label: '对比本地分词器', type: 'switch', defaultValue: true, span: 4 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 120000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  authenticity: [
    { path: 'targetOptions.protocol', label: '认证协议', type: 'select', defaultValue: 'auto', span: 4, options: [
      { value: 'auto', label: '自动' },
      { value: 'openai', label: 'openai' },
      { value: 'claude', label: 'claude' },
      { value: 'gemini', label: 'gemini' },
    ] },
    { path: 'targetOptions.apiStyle', label: 'OpenAI 来源探针接口', type: 'select', defaultValue: 'chat', span: 6, options: [
      { value: 'chat', label: 'OpenAI Chat' },
      { value: 'responses', label: 'OpenAI Responses' },
      { value: 'auto', label: '自动（仅 OpenAI）' },
    ] },
    { path: 'targetOptions.authMode', label: '认证方式', type: 'select', defaultValue: 'api-key', span: 4, options: [
      { value: 'api-key', label: 'API Key' },
      { value: 'bearer', label: 'Bearer' },
    ] },
    { path: 'checks.fingerprint', label: '接口指纹', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.source', label: '响应来源', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.identity', label: '模型身份特征', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.consistency', label: '数据一致性', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.integrity', label: '输入/响应完整性（Gemini）', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.signature', label: '思维签名真实性', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.advisor', label: 'Claude Advisor Tool', type: 'switch', defaultValue: false, span: 4 },
    { path: 'hosted.enabled', label: '工具调用（MCP / 证明页）', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.builtinTool', label: '内置工具调用（代码执行）', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.stream', label: '流式响应真实性', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.intelligence', label: '智力测试', type: 'switch', defaultValue: false, span: 4 },
    { path: 'concurrency', label: '模型并发', type: 'number', min: 1, max: 16, defaultValue: 3, span: 4 },
    { path: 'repetitions', label: '测试次数', type: 'number', min: 1, max: 5, defaultValue: 1, span: 4 },
    { path: 'timeoutMs', label: '单模型超时（ms）', type: 'number', min: 1000, max: 900000, step: 1000, defaultValue: 180000, span: 6 },
    { path: 'hosted.timeoutMs', label: '工具调用超时（ms）', type: 'number', min: 30000, max: 900000, step: 1000, defaultValue: 300000, span: 6 },
    { path: 'builtinTool.prompt', label: '内置工具调用提示词', type: 'textarea', defaultValue: 'Use the built-in code execution tool to calculate the sum of squares of integers from 1 through 987. Output only the integer.', span: 24 },
    { path: 'builtinTool.expected', label: '期望结果', type: 'text', defaultValue: '320988850', span: 8 },
    { path: 'builtinTool.maxTokens', label: '输出上限（tokens）', type: 'number', min: 256, max: 8192, step: 256, defaultValue: 2048, span: 5 },
    { path: 'builtinTool.thinkingLevel', label: '思考等级', type: 'select', defaultValue: 'low', span: 5, options: [
      { value: '', label: '默认（不指定）' },
      { value: 'low', label: 'low' },
      { value: 'medium', label: 'medium' },
      { value: 'high', label: 'high' },
      { value: 'max', label: 'max' },
    ] },
    { path: 'builtinTool.timeoutMs', label: '内置工具调用超时（ms）', type: 'number', min: 1000, max: 900000, step: 1000, defaultValue: 300000, span: 6 },
    { path: 'stream.prompt', label: '流式检测提示词', type: 'textarea', defaultValue: '请用英文逐行写出从 1 到 200 的每个数字的英文写法（例如 one, two, three ...），每行一个，不要省略，不要解释。', span: 24 },
    { path: 'stream.maxTokens', label: '流式输出上限（tokens）', type: 'number', min: 256, max: 16384, step: 256, defaultValue: 4096, span: 6 },
    { path: 'stream.timeoutMs', label: '流式检测超时（ms）', type: 'number', min: 1000, max: 900000, step: 1000, defaultValue: 180000, span: 6 },
    { path: 'stream.minTotalMs', label: '最短判定时长（ms）', type: 'number', min: 100, max: 600000, step: 100, defaultValue: 1500, span: 6 },
    { path: 'stream.burstWindowMs', label: '到达批次窗口（ms）', type: 'number', min: 10, max: 60000, step: 10, defaultValue: 150, span: 6 },
    { path: 'stream.count', label: '流式检测次数', type: 'number', min: 1, max: 10, defaultValue: 3, span: 6 },
    { path: 'integrity.promptIds', label: '完整性 Token 对账提示词', type: 'prompts', span: 24,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.anomalyThresholdPct', label: '完整性偏差 / 告警阈值 %', type: 'number', min: 1, max: 100, defaultValue: 10, advanced: true, span: 4,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.fileSamples', label: '非法 fileData 采样次数', type: 'number', min: 1, max: 20, defaultValue: 3, advanced: true, span: 4,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.longContextTokens', label: '长上下文目标 tokens', type: 'number', min: 1000, max: 200000, step: 1000, defaultValue: 30000, advanced: true, span: 5,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.thinkingSamples', label: '思考采样次数', type: 'number', min: 1, max: 10, defaultValue: 1, advanced: true, span: 4,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.signatureCharsPerThoughtToken', label: '签名/思考 Token 告警阈值', type: 'number', min: 0, max: 1000, defaultValue: 20, advanced: true, span: 5,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.maxOutputTokens', label: '完整性输出上限（0=不限制）', type: 'number', min: 0, step: 256, defaultValue: 0, advanced: true, span: 5,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.tokenScalingProbe', label: '提示词长度缩放校验', type: 'switch', defaultValue: true, advanced: true, span: 5,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.tokenScalingPadTokens', label: '缩放填充 tokens', type: 'number', min: 20, max: 200000, step: 50, defaultValue: 200, advanced: true, span: 5,
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.fixedReplyPatterns', label: '固定回复正则（每行一条）', type: 'lines', advanced: true, span: 24,
      defaultValue: [
        '(?i)^\\s*(hello|hi|hey)\\b.{0,60}\\b(help|assist)\\b',
        '(?i)^\\s*(你好|您好).{0,30}(帮助|协助|帮您)',
      ],
      when: get => get('checks.integrity') !== false },
    { path: 'integrity.fileUri', label: '非法 fileData URI 模板', type: 'text', placeholder: '留空随机生成', advanced: true, span: 12,
      when: get => get('checks.integrity') !== false },
    { path: 'intelligence.modes', label: '测试方式', type: 'phases', defaultValue: ['svg', 'math'], span: 12, options: [
      { value: 'svg', label: 'SVG 动画' },
      { value: 'math', label: '数学逻辑' },
    ] },
    { path: 'intelligence.prompts', label: 'SVG 生成场景', type: 'tags', defaultValue: ['一名宇航员'], span: 12,
      tokenSeparators: [',', '，'],
      when: get => Array.isArray(get('intelligence.modes')) && (get('intelligence.modes') as string[]).includes('svg') },
    { path: 'intelligence.mathTasks', label: '数学题目', type: 'phases', defaultValue: ['count_3_5_9'], span: 12,
      optionsKey: 'authMathTasks',
      when: get => Array.isArray(get('intelligence.modes')) && (get('intelligence.modes') as string[]).includes('math') },
    { path: 'intelligence.maxTokens', label: '智力输出上限（tokens）', type: 'number', min: 1024, max: 32768, step: 1024, defaultValue: 16384, span: 6 },
    { path: 'intelligence.thinkingLevel', label: '思考等级', type: 'select', defaultValue: '', span: 6, options: [
      { value: '', label: '默认（不指定）' },
      { value: 'low', label: 'low' },
      { value: 'medium', label: 'medium' },
      { value: 'high', label: 'high' },
      { value: 'max', label: 'max' },
    ] },
    { path: 'advisor.advisorModel', label: '顾问模型', type: 'text', defaultValue: 'claude-opus-5-5', span: 6 },
    { path: 'advisor.maxUses', label: 'Advisor max_uses', type: 'number', min: 1, max: 20, defaultValue: 3, span: 4 },
    { path: 'advisor.maxTokens', label: '主模型 max_tokens', type: 'number', min: 1024, max: 32768, step: 1024, defaultValue: 4096, span: 4 },
    { path: 'advisor.toolType', label: '工具 type', type: 'text', defaultValue: 'advisor_20260301', span: 6 },
    { path: 'advisor.toolName', label: '工具 name', type: 'text', defaultValue: 'advisor', span: 6 },
    { path: 'advisor.betaHeader', label: 'anthropic-beta', type: 'text', defaultValue: 'advisor-tool-2026-03-01', span: 6 },
    { path: 'advisor.anthropicVersion', label: 'anthropic-version', type: 'text', defaultValue: '2026-10-21', span: 6 },
    { path: 'advisor.prompt', label: '提示词', type: 'textarea', defaultValue: '请先咨询 advisor：Go Worker Pool 优雅关闭的关键要点是什么？然后用不超过 3 条要点回答。', span: 24 },
    ...RETRY_FIELDS,
  ],
  image_detection: [
    { path: 'targetOptions.protocol', label: '接口协议', type: 'select', defaultValue: 'auto', span: 4, options: [
      { value: 'auto', label: '自动' },
      { value: 'openai', label: 'openai' },
      { value: 'gemini', label: 'gemini' },
    ] },
    { path: 'targetOptions.modelKind', label: '模型接口类型', type: 'select', defaultValue: 'auto', span: 4, options: [
      { value: 'auto', label: '自动推断' },
      { value: 'images', label: '图片接口' },
      { value: 'chat', label: '聊天接口' },
      { value: 'gemini', label: 'Gemini 接口' },
    ] },
    { path: 'targetOptions.size', label: '生成尺寸', type: 'select', defaultValue: 'auto', span: 4,
      options: ['auto', '1024x1024', '2048x2048', '4096x4096'].map(v => ({ value: v, label: v })) },
    { path: 'phases', label: '测试项', type: 'phases', defaultValue: PHASE_OPTIONS.map(p => p.value), span: 24, options: PHASE_OPTIONS },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 16, defaultValue: 2, span: 4 },
    { path: 'outputFormat', label: '输出格式', type: 'select', defaultValue: 'png', span: 4, options: ['png', 'jpeg', 'webp'].map(v => ({ value: v, label: v })) },
    { path: 'signature.local', label: '本地 C2PA', type: 'switch', defaultValue: true, span: 4 },
    { path: 'signature.online', label: '在线双签名', type: 'switch', defaultValue: false, span: 4 },
    { path: 'generationPrompt', label: '文生图提示词', type: 'textarea', defaultValue: 'A cute cat sitting on a sofa', span: 12 },
    { path: 'editPrompt', label: '改图提示词', type: 'textarea', defaultValue: 'Change the sofa color to blue, keep the cat and composition unchanged', span: 12 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 600000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  claude_signature: [
    { path: 'targetOptions.authMode', label: '认证方式', type: 'select', defaultValue: 'auto', span: 4, options: [
      { value: 'auto', label: '自动' },
      { value: 'api-key', label: 'x-api-key' },
      { value: 'bearer', label: 'Bearer' },
    ] },
    { path: 'count', label: '每模型请求次数', type: 'number', min: 1, max: 100, defaultValue: 5, span: 4 },
    { path: 'concurrency', label: '模型并发', type: 'number', min: 1, max: 16, defaultValue: 2, span: 4 },
    { path: 'delayMs', label: '请求间隔 ms', type: 'number', min: 0, max: 60000, defaultValue: 1000, span: 4 },
    { path: 'maxTokens', label: 'max_tokens', type: 'number', min: 256, max: 128000, step: 1024, defaultValue: 16000, span: 4 },
    { path: 'thinking', label: 'thinking 模式', type: 'select', defaultValue: 'auto', span: 4, options: THINKING_OPTIONS },
    { path: 'effort', label: 'output_config.effort', type: 'select', defaultValue: '', span: 4, options: EFFORT_OPTIONS },
    { path: 'prompts', label: '基础提示词（每行一条）', type: 'lines', span: 24 },
    { path: 'budgetTokens', label: 'budget_tokens', type: 'number', min: 1024, max: 128000, step: 1024, defaultValue: 4096, advanced: true, span: 6 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 180000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
}

// 各模块的分组与展示顺序，尽量与手动新建页的分区一致；未列出的字段会兜底追加到最后。
const MODULE_SECTIONS: Record<string, FieldSection[]> = {
  stress: [
    { title: '请求参数', paths: [
      'promptIds', 'request.systemPrompt', 'request.prompt', 'request.maxTokens',
      'request.temperature', 'request.topP', 'request.stream', 'tokenizerStrategy',
    ] },
    { title: '负载参数', paths: [
      'load.mode', 'load.totalRequests', 'load.concurrency', 'load.durationSec',
      'load.rampStart', 'load.rampEnd', 'load.rampStep', 'load.rampStepSec', 'load.rpsLimit',
      'parallelModels', 'captureBodies',
    ] },
    { title: '超时与重试', paths: ['timeoutMs', ...RETRY_PATHS] },
  ],
  cache_hit: [
    { title: '缓存场景', paths: ['apiStyle', 'count', 'concurrency', 'warmup', 'warmupWaitMs', 'cacheKey'] },
    { title: '共享前缀与提示词', paths: ['autoPrompt', 'prefixRepeat', 'systemPrompt', 'userPrompt', 'varyInput'] },
    { title: '异常检测', paths: [
      'anomaly.enabled', 'anomaly.minSamples', 'anomaly.ratioPrecision',
      'anomaly.concentrationThresholdPct', 'anomaly.minDistinctInputs',
      'anomaly.maxSimpleDenominator', 'anomaly.zeroThinkingMinPromptTokens',
    ], when: get => get('anomaly.enabled') !== false },
    { title: '超时与重试', paths: [
      'maxOutputTokens', 'timeoutMs', 'capture', 'regionHeaderRegex', 'regionValueRegex', ...RETRY_PATHS,
    ] },
  ],
  token_audit: [
    { title: '审计参数', paths: [
      'promptIds', 'repetitions', 'maxOutputTokens', 'temperature', 'stream',
      'concurrency', 'anomalyThresholdPct', 'baseline', 'checkLocal',
    ] },
    { title: '超时与重试', paths: ['timeoutMs', ...RETRY_PATHS] },
  ],
  authenticity: [
    { title: '目标参数', paths: ['targetOptions.protocol', 'targetOptions.apiStyle', 'targetOptions.authMode'] },
    { title: '检测项', paths: [
      'checks.fingerprint', 'checks.source', 'checks.identity', 'checks.consistency',
      'checks.integrity', 'checks.signature', 'checks.advisor', 'hosted.enabled',
      'checks.builtinTool', 'checks.stream', 'checks.intelligence',
    ] },
    { title: '输入/响应完整性参数', paths: [
      'integrity.promptIds', 'integrity.anomalyThresholdPct', 'integrity.fileSamples',
      'integrity.longContextTokens', 'integrity.thinkingSamples',
      'integrity.signatureCharsPerThoughtToken', 'integrity.maxOutputTokens',
      'integrity.tokenScalingProbe', 'integrity.tokenScalingPadTokens',
      'integrity.fixedReplyPatterns', 'integrity.fileUri',
    ], when: get => get('checks.integrity') !== false },
    { title: '工具调用（MCP / 证明页）', paths: ['hosted.timeoutMs'],
      when: get => !!get('hosted.enabled') },
    { title: '内置工具调用（代码执行）', paths: [
      'builtinTool.prompt', 'builtinTool.expected', 'builtinTool.maxTokens',
      'builtinTool.thinkingLevel', 'builtinTool.timeoutMs',
    ], when: get => !!get('checks.builtinTool') },
    { title: 'Claude Advisor Tool 参数', paths: [
      'advisor.advisorModel', 'advisor.maxUses', 'advisor.maxTokens',
      'advisor.toolType', 'advisor.toolName', 'advisor.betaHeader', 'advisor.anthropicVersion', 'advisor.prompt',
    ], when: get => !!get('checks.advisor') },
    { title: '流式响应检测参数', paths: [
      'stream.prompt', 'stream.maxTokens', 'stream.timeoutMs',
      'stream.minTotalMs', 'stream.burstWindowMs', 'stream.count',
    ], when: get => !!get('checks.stream') },
    { title: '智力测试参数', paths: [
      'intelligence.modes', 'intelligence.prompts', 'intelligence.mathTasks',
      'intelligence.maxTokens', 'intelligence.thinkingLevel',
    ], when: get => !!get('checks.intelligence') },
    { title: '执行参数', paths: ['concurrency', 'repetitions', 'timeoutMs'] },
    { title: '重试设置', paths: [...RETRY_PATHS] },
  ],
  image_detection: [
    { title: '目标参数', paths: ['targetOptions.protocol', 'targetOptions.modelKind', 'targetOptions.size'] },
    { title: '测试项与参数', paths: ['phases', 'concurrency', 'outputFormat', 'generationPrompt', 'editPrompt'] },
    { title: '来源签名', paths: ['signature.local', 'signature.online'] },
    { title: '超时与重试', paths: ['timeoutMs', ...RETRY_PATHS] },
  ],
  claude_signature: [
    { title: '目标参数', paths: ['targetOptions.authMode'] },
    { title: '采样参数', paths: [
      'count', 'concurrency', 'delayMs', 'maxTokens', 'thinking', 'effort', 'budgetTokens', 'prompts',
    ] },
    { title: '超时与重试', paths: ['timeoutMs', ...RETRY_PATHS] },
  ],
}

// 特殊字段：tokenizer 选项从 meta 动态注入。
function resolveOptions(field: FieldDef, ctx: ModuleConfigContext): { value: any; label: string }[] | undefined {
  if (field.options) return field.options
  if (field.type === 'prompts') return ctx.prompts.map(p => ({ value: p.id, label: p.name }))
  if (field.type === 'attacks') return ctx.attacks.map(a => ({ value: a.id, label: a.name }))
  if (field.optionsKey === 'tokenizers') return ctx.tokenizerStrategies.map(s => ({ value: s.id, label: s.label }))
  if (field.optionsKey === 'targets') return (ctx.targets || []).map(t => ({ value: t.id, label: t.name }))
  if (field.optionsKey === 'authMathTasks') return (ctx.mathTasks || []).map(t => ({ value: t.id, label: t.name }))
  return undefined
}

function getPath(obj: any, path: string): any {
  let cur = obj
  for (const key of path.split('.')) {
    if (cur === null || cur === undefined || typeof cur !== 'object') return undefined
    cur = cur[key]
  }
  return cur
}

function setPath(obj: any, path: string, value: any): any {
  const keys = path.split('.')
  const clone = (v: any) => (v && typeof v === 'object' && !Array.isArray(v) ? { ...v } : {})
  const root = clone(obj)
  let cur = root
  for (let i = 0; i < keys.length - 1; i++) {
    cur[keys[i]] = clone(cur[keys[i]])
    cur = cur[keys[i]]
  }
  const last = keys[keys.length - 1]
  if (value === undefined || value === null) delete cur[last]
  else cur[last] = value
  return root
}

function prunePath(obj: any, keys: string[], idx: number): any {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return obj
  const key = keys[idx]
  if (!(key in obj)) return obj
  const copy = { ...obj }
  if (idx === keys.length - 1) {
    delete copy[key]
    return copy
  }
  const child = prunePath(obj[key], keys, idx + 1)
  const empty = !child || typeof child !== 'object' || Array.isArray(child)
    ? !child
    : Object.keys(child).length === 0
  if (empty) delete copy[key]
  else copy[key] = child
  return copy
}

/**
 * 提交前处理模块配置：
 * - 移除被条件隐藏的字段，避免用户看不到却触发后端校验失败；
 * - 用界面当前显示的默认值补全未改动的字段，保证卡片里看到的参数就是实际提交的参数。
 */
export function pruneHiddenFields(kind: string, value: Record<string, any> | undefined, ctx: ModuleConfigContext): Record<string, any> | undefined {
  const fields = MODULE_FIELDS[kind]
  if (!fields) return value
  const input = value || {}
  const get = moduleGetter(kind, input, fields, ctx.moduleDefaults?.[kind])
  const removed = new Set<string>()
  for (const f of fields) {
    if (f.when && !f.when(get, ctx)) removed.add(f.path)
  }
  for (const sec of MODULE_SECTIONS[kind] || []) {
    if (sec.when && !sec.when(get, ctx)) {
      for (const path of sec.paths) removed.add(path)
    }
  }
  let out: any = input
  for (const path of removed) {
    out = prunePath(out, path.split('.'), 0)
  }
  for (const f of fields) {
    if (removed.has(f.path)) continue
    const current = getPath(out, f.path)
    const effective = current !== undefined ? current : get(f.path)
    if (effective !== undefined) out = setPath(out, f.path, effective)
  }
  // autoPrompt 只是前端辅助开关：开启时清空 systemPrompt 让后端自动生成长前缀。
  if (kind === 'cache_hit' && out && typeof out === 'object') {
    const auto = out.autoPrompt !== false
    out = { ...out }
    delete out.autoPrompt
    if (auto) delete out.systemPrompt
  }
  return out
}

/** 模块参数的提交前校验；返回错误信息或在通过时返回 undefined。 */
export function validateModuleConfig(kind: string, value?: Record<string, any>): string | undefined {
  if (!value) return undefined
  if (kind === 'cache_hit' && value.autoPrompt === false && !String(value.systemPrompt || '').trim()) {
    return '请填写 System Prompt，或开启自动长前缀'
  }
  return undefined
}

// 多行文本使用本地输入态，避免父级把数组 trim 后立即回写导致空格和换行被吞掉。
function LinesField({ value, onChange }: { value?: string[] | string; onChange: (v: string[] | undefined) => void }) {
  const join = (v?: string[] | string) => (Array.isArray(v) ? v.join('\n') : typeof v === 'string' ? v : '')
  const [text, setText] = useState(() => join(value))
  const [focused, setFocused] = useState(false)
  useEffect(() => {
    if (!focused) setText(join(value))
  }, [JSON.stringify(value || []), focused])
  return (
    <Input.TextArea
      autoSize={{ minRows: 2, maxRows: 4 }}
      value={text}
      onFocus={() => setFocused(true)}
      onBlur={() => setFocused(false)}
      onChange={e => {
        const raw = e.target.value
        setText(raw)
        const lines = raw.split(/\r?\n/).map(s => s.trim()).filter(Boolean)
        onChange(lines.length ? lines : undefined)
      }}
      placeholder="每行一条"
    />
  )
}

function makeGetter(value: Record<string, any>, fields: FieldDef[], defaults?: Record<string, any>) {
  const fieldDefaults = new Map(fields.map(f => [f.path, f.defaultValue]))
  return (path: string) => {
    const raw = getPath(value, path)
    if (raw !== undefined) return raw
    const dynamic = defaults?.[path]
    if (dynamic !== undefined) return dynamic
    return fieldDefaults.get(path)
  }
}

// 兼容旧缓存命中配置：旧配置没有 autoPrompt 字段，若已经填写了自定义
// systemPrompt，则视为关闭自动长前缀，避免编辑保存时被默认值覆盖删除。
function moduleGetter(kind: string, value: Record<string, any>, fields: FieldDef[], defaults?: Record<string, any>) {
  const get = makeGetter(value, fields, defaults)
  if (kind === 'cache_hit' && value.autoPrompt === undefined && String(value.systemPrompt || '').trim() !== '') {
    return (path: string) => (path === 'autoPrompt' ? false : get(path))
  }
  return get
}

function renderField(field: FieldDef, get: (path: string) => any, ctx: ModuleConfigContext, onChange: (v: any) => void) {
  const current = get(field.path)
  const options = resolveOptions(field, ctx)
  switch (field.type) {
    case 'number':
      return (
        <InputNumber
          min={field.min} max={field.max} step={field.step}
          value={current === undefined ? null : current}
          onChange={v => onChange(v === null || v === undefined ? undefined : Number(v))}
          placeholder={field.placeholder}
          style={{ width: '100%' }}
        />
      )
    case 'textarea':
      return (
        <Input.TextArea
          autoSize={{ minRows: 2, maxRows: 4 }}
          value={current ?? ''}
          onChange={e => onChange(e.target.value)}
          placeholder={field.placeholder}
        />
      )
    case 'select':
      return (
        <Select
          value={current}
          onChange={onChange}
          options={options}
          allowClear={!field.defaultValue}
          style={{ width: '100%' }}
        />
      )
    case 'switch':
      return <Switch checked={!!current} onChange={onChange} />
    case 'tags':
    case 'phases':
      return (
        <Select
          mode={field.type === 'phases' ? 'multiple' : 'tags'}
          allowClear
          value={Array.isArray(current) ? current : []}
          onChange={v => onChange(Array.isArray(v) && v.length ? v : undefined)}
          options={options}
          placeholder={field.placeholder}
          tokenSeparators={field.tokenSeparators}
          maxTagCount="responsive"
          style={{ width: '100%' }}
        />
      )
    case 'prompts':
    case 'attacks':
      return (
        <Select
          mode="multiple"
          allowClear
          value={Array.isArray(current) ? current : []}
          onChange={v => onChange(Array.isArray(v) && v.length ? v : undefined)}
          options={options}
          placeholder={field.type === 'prompts' ? '默认使用提示词库第一项' : '默认使用前 5 个攻击用例'}
          maxTagCount="responsive"
          style={{ width: '100%' }}
        />
      )
    case 'lines':
      return <LinesField value={current} onChange={onChange} />
    default:
      return (
        <Input
          value={current ?? ''}
          onChange={e => onChange(e.target.value)}
          placeholder={field.placeholder}
        />
      )
  }
}

function FieldGrid({ fields, get, value, ctx, onChange }: {
  fields: FieldDef[]
  get: (path: string) => any
  value: any
  ctx: ModuleConfigContext
  onChange: (v: any) => void
}) {
  return (
    <Row gutter={[12, 8]} align="bottom">
      {fields.map(f => (
        <Col key={f.path} xs={24} lg={f.span || 6}>
          <div className="field-label">{f.label}</div>
          {renderField(f, get, ctx, v => onChange(setPath(value || {}, f.path, v)))}
        </Col>
      ))}
    </Row>
  )
}

interface AuthCheckDef {
  key: string
  path: string
  label: string
  fields?: string[]
}

const AUTH_CHECK_DEFS: AuthCheckDef[] = [
  { key: 'fingerprint', path: 'checks.fingerprint', label: '接口指纹' },
  { key: 'source', path: 'checks.source', label: '响应来源' },
  { key: 'identity', path: 'checks.identity', label: '模型身份特征' },
  { key: 'consistency', path: 'checks.consistency', label: '数据一致性' },
  {
    key: 'integrity',
    path: 'checks.integrity',
    label: '输入/响应完整性（Gemini）',
    fields: [
      'integrity.promptIds', 'integrity.anomalyThresholdPct',
      'integrity.fileSamples', 'integrity.longContextTokens',
      'integrity.thinkingSamples', 'integrity.signatureCharsPerThoughtToken',
      'integrity.maxOutputTokens', 'integrity.tokenScalingProbe',
      'integrity.tokenScalingPadTokens', 'integrity.fixedReplyPatterns',
      'integrity.fileUri',
    ],
  },
  { key: 'signature', path: 'checks.signature', label: '思维签名真实性（Gemini / Claude / GPT）' },
  {
    key: 'advisor',
    path: 'checks.advisor',
    label: 'Claude Advisor Tool（仅 Claude）',
    fields: [
      'advisor.advisorModel', 'advisor.maxUses', 'advisor.maxTokens', 'advisor.toolType',
      'advisor.toolName', 'advisor.betaHeader', 'advisor.anthropicVersion', 'advisor.prompt',
    ],
  },
  {
    key: 'hosted',
    path: 'hosted.enabled',
    label: '工具调用（MCP / 证明页）',
    fields: ['hosted.timeoutMs'],
  },
  {
    key: 'builtinTool',
    path: 'checks.builtinTool',
    label: '内置工具调用（代码执行）',
    fields: [
      'builtinTool.prompt', 'builtinTool.expected', 'builtinTool.maxTokens',
      'builtinTool.thinkingLevel', 'builtinTool.timeoutMs',
    ],
  },
  {
    key: 'stream',
    path: 'checks.stream',
    label: '流式响应真实性（识别伪流式）',
    fields: [
      'stream.prompt', 'stream.maxTokens', 'stream.timeoutMs',
      'stream.minTotalMs', 'stream.burstWindowMs', 'stream.count',
    ],
  },
  {
    key: 'intelligence',
    path: 'checks.intelligence',
    label: '智力测试（SVG / 数学）',
    fields: [
      'intelligence.modes', 'intelligence.prompts', 'intelligence.mathTasks',
      'intelligence.maxTokens', 'intelligence.thinkingLevel',
    ],
  },
]

/** 模型真实性的检测项列表：一行一个测试项，子配置默认折叠。 */
function AuthCheckRows({
  fieldMap, visible, get, value, ctx, onChange,
}: {
  fieldMap: Map<string, FieldDef>
  visible: (f: FieldDef) => boolean
  get: (path: string) => any
  value: Record<string, any>
  ctx: ModuleConfigContext
  onChange: (next: Record<string, any>) => void
}) {
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const toggleExpand = (key: string) => setExpanded(prev => ({ ...prev, [key]: !prev[key] }))
  const toggleCheck = (def: AuthCheckDef, checked: boolean) => {
    onChange(setPath(value, def.path, checked))
    if (!checked) {
      setExpanded(prev => (prev[def.key] ? { ...prev, [def.key]: false } : prev))
    }
  }
  const allChecked = AUTH_CHECK_DEFS.every(def => !!get(def.path))
  const toggleAll = () => {
    const next = !allChecked
    let updated = value
    for (const def of AUTH_CHECK_DEFS) updated = setPath(updated, def.path, next)
    onChange(updated)
    if (!next) setExpanded({})
  }
  return (
    <div>
      <div
        className="field-label"
        style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, marginBottom: 6, fontWeight: 600 }}
      >
        <span>检测项</span>
        <Tooltip title={allChecked ? '已全选，点击全部取消' : '选中全部检测项'}>
          <Button size="small" style={{ fontWeight: 400, paddingInline: 8 }} onClick={toggleAll}>
            {allChecked ? '反选' : '全选'}
          </Button>
        </Tooltip>
      </div>
      <div className="check-module-list">
        {AUTH_CHECK_DEFS.map(def => {
          const checked = !!get(def.path)
          const childFields = (def.fields || [])
            .map(path => fieldMap.get(path))
            .filter((f): f is FieldDef => !!f && visible(f))
          const configurable = checked && childFields.length > 0
          const open = configurable && !!expanded[def.key]
          const switchId = `card-auth-check-${def.key}`
          return (
            <div key={def.key} className={`check-module${checked ? ' is-on' : ''}`}>
              <div className="check-module-head">
                <label className="check-module-title" htmlFor={switchId}>{def.label}</label>
                {configurable && (
                  <Button
                    type="text"
                    size="small"
                    style={{ paddingInline: 4 }}
                    icon={open ? <UpOutlined /> : <DownOutlined />}
                    aria-label={open ? `收起${def.label}配置` : `展开${def.label}配置`}
                    aria-expanded={open}
                    title={open ? '收起配置' : '展开配置'}
                    onClick={() => toggleExpand(def.key)}
                  />
                )}
                <Switch
                  id={switchId}
                  checked={checked}
                  onChange={v => toggleCheck(def, v)}
                  aria-label={def.label}
                />
              </div>
              {open && (
                <div className="check-module-config" role="region" aria-label={`${def.label}配置`}>
                  <FieldGrid fields={childFields} get={get} value={value} ctx={ctx} onChange={onChange} />
                </div>
              )}
            </div>
          )
        })}
      </div>
    </div>
  )
}

/** 统计已经显式修改过的配置项数量，用于折叠状态下的摘要展示。 */
export function countModuleCustomized(kind: string, value?: Record<string, any>): number {
  if (!value) return 0
  const fields = MODULE_FIELDS[kind]
  if (!fields) return Object.keys(value).length
  let count = 0
  for (const f of fields) {
    if (getPath(value, f.path) !== undefined) count++
  }
  return count
}

function JsonConfigEditor({ value, onChange, onError }: {
  value: any
  onChange: (v: any) => void
  onError?: (msg: string) => void
}) {
  const [text, setText] = useState(() => JSON.stringify(value || {}, null, 2))
  const [error, setError] = useState('')
  return (
    <div>
      <Input.TextArea
        className="code-input"
        autoSize={{ minRows: 4, maxRows: 12 }}
        value={text}
        onChange={e => {
          const next = e.target.value
          setText(next)
          try {
            const parsed = JSON.parse(next || '{}')
            if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('必须是 JSON 对象')
            setError('')
            onError?.('')
            onChange(parsed)
          } catch (err: any) {
            const msg = err?.message || 'JSON 无效'
            setError(msg)
            onError?.(msg)
          }
        }}
      />
      {error && <Typography.Text type="danger" style={{ fontSize: 12 }}>{error}</Typography.Text>}
    </div>
  )
}

/**
 * 单模块配置表单。内置模块复用与测试页一致的参数集合；
 * embedded 形态用于首页卡片：去掉外层卡片与标题，并把超时、重试等高级字段折叠。
 * 未注册的新模块自动回退到 JSON 配置编辑器。
 */
export function ScheduleModuleConfig({
  kind, title, value, ctx, onChange, onError, embedded = false,
}: {
  kind: string
  title: string
  value: Record<string, any> | undefined
  ctx: ModuleConfigContext
  onChange: (next: Record<string, any>) => void
  onError?: (msg: string) => void
  embedded?: boolean
}) {
  const fields = MODULE_FIELDS[kind]
  if (!fields) {
    const editor = <JsonConfigEditor value={value} onChange={v => onChange(v)} onError={onError} />
    if (embedded) return <>{editor}</>
    return (
      <div className="case-card" style={{ marginBottom: 8 }}>
        <Space style={{ marginBottom: 6 }}>
          <b>{title}</b>
          <Tag>{kind}</Tag>
        </Space>
        {editor}
      </div>
    )
  }
  const defaults = ctx.moduleDefaults?.[kind]
  const val = value || {}
  const get = moduleGetter(kind, val, fields, defaults)
  const fieldMap = new Map(fields.map(f => [f.path, f]))
  const sections = MODULE_SECTIONS[kind] || []
  const claimed = new Set<string>()
  for (const sec of sections) {
    for (const path of sec.paths) claimed.add(path)
  }
  const visible = (f: FieldDef) => !f.when || f.when(get, ctx)
  const advancedSection = (name?: string) => !!name && /超时|重试/.test(name)

  // 模型真实性沿用单独测试页的布局：检测项一行一个开关，子配置默认折叠、点击展开。
  if (embedded && kind === 'authenticity') {
    const pick = (paths: string[]) => paths
      .map(path => fieldMap.get(path))
      .filter((f): f is FieldDef => !!f && visible(f))
    const targetFields = pick(['targetOptions.protocol', 'targetOptions.apiStyle', 'targetOptions.authMode'])
    const execFields = pick(['concurrency', 'repetitions', 'timeoutMs'])
    const retryFields = pick(RETRY_PATHS)
    return (
      <div className="module-config-embedded">
        {targetFields.length > 0 && (
          <div>
            <div className="field-label" style={{ marginBottom: 6, fontWeight: 600 }}>目标参数</div>
            <FieldGrid fields={targetFields} get={get} value={val} ctx={ctx} onChange={onChange} />
          </div>
        )}
        <div style={{ marginTop: 12 }}>
          <AuthCheckRows
            fieldMap={fieldMap}
            visible={visible}
            get={get}
            value={val}
            ctx={ctx}
            onChange={onChange}
          />
        </div>
        {execFields.length > 0 && (
          <div style={{ marginTop: 12 }}>
            <div className="field-label" style={{ marginBottom: 6, fontWeight: 600 }}>执行参数</div>
            <FieldGrid fields={execFields} get={get} value={val} ctx={ctx} onChange={onChange} />
          </div>
        )}
        {retryFields.length > 0 && (
          <Collapse
            ghost
            size="small"
            className="module-advanced-collapse"
            items={[{
              key: 'advanced',
              label: `高级设置（${retryFields.length} 项）`,
              children: <FieldGrid fields={retryFields} get={get} value={val} ctx={ctx} onChange={onChange} />,
            }]}
          />
        )}
      </div>
    )
  }

  const primaryBlocks: { title?: string; fields: FieldDef[] }[] = []
  const advancedBlocks: { title?: string; fields: FieldDef[] }[] = []
  const pushBlock = (blockTitle: string | undefined, list: FieldDef[]) => {
    if (!list.length) return
    if (!embedded) {
      primaryBlocks.push({ title: blockTitle, fields: list })
      return
    }
    if (advancedSection(blockTitle)) {
      advancedBlocks.push({ title: blockTitle, fields: list })
      return
    }
    const normal = list.filter(f => !f.advanced)
    const advanced = list.filter(f => f.advanced)
    if (normal.length) primaryBlocks.push({ title: blockTitle, fields: normal })
    if (advanced.length) advancedBlocks.push({ title: blockTitle, fields: advanced })
  }
  for (const sec of sections) {
    if (sec.when && !sec.when(get, ctx)) continue
    const secFields = sec.paths
      .map(path => fieldMap.get(path))
      .filter((f): f is FieldDef => !!f && visible(f))
    pushBlock(sec.title, secFields)
  }
  const leftover = fields.filter(f => !claimed.has(f.path) && visible(f))
  pushBlock(undefined, leftover)

  const renderBlocks = (blocks: { title?: string; fields: FieldDef[] }[]) => blocks.map((block, idx) => (
    <div key={block.title || `extra-${idx}`} style={{ marginTop: idx > 0 ? 12 : 0 }}>
      {block.title && (
        <div className="field-label" style={{ marginBottom: 6, fontWeight: 600 }}>{block.title}</div>
      )}
      <FieldGrid fields={block.fields} get={get} value={val} ctx={ctx} onChange={onChange} />
    </div>
  ))
  const advancedCount = advancedBlocks.reduce((n, b) => n + b.fields.length, 0)
  const body = (
    <>
      {renderBlocks(primaryBlocks)}
      {embedded && advancedCount > 0 && (
        <Collapse
          ghost
          size="small"
          className="module-advanced-collapse"
          items={[{
            key: 'advanced',
            label: `高级设置（${advancedCount} 项）`,
            children: renderBlocks(advancedBlocks),
          }]}
        />
      )}
    </>
  )
  if (embedded) return <div className="module-config-embedded">{body}</div>
  return (
    <div className="case-card" style={{ marginBottom: 8 }}>
      <div style={{ fontWeight: 600, fontSize: 13, marginBottom: 8 }}>{title}</div>
      {body}
    </div>
  )
}

export type { Kind }
