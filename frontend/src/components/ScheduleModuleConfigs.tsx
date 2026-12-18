import { useEffect, useState } from 'react'
import {
  Col, Collapse, Input, InputNumber, Row, Select, Space, Switch, Tag, Typography,
} from 'antd'
import RequestCaseEditor, {
  fromRequest, newCase, toRequest, type CaseDraft,
} from './RequestCaseEditor'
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
}

export interface ModuleConfigContext {
  prompts: Prompt[]
  attacks: Attack[]
  tokenizerStrategies: { id: string; label: string }[]
  /** 按模块 kind 提供依赖设置页的动态默认值，例如“默认启用工具调用”。 */
  moduleDefaults?: Record<string, Record<string, any>>
}

const THINKING_OPTIONS = [
  { value: 'auto', label: '自动' },
  { value: 'adaptive', label: 'adaptive' },
  { value: 'budget', label: 'budget' },
  { value: 'off', label: '关闭' },
]

const EFFORT_OPTIONS = ['', 'low', 'medium', 'high', 'xhigh', 'max'].map(v => ({ value: v, label: v || '不设置' }))

const RETRY_FIELDS: FieldDef[] = [
  { path: 'retry.maxRetries', label: '最大重试', type: 'number', min: 0, max: 5, defaultValue: 1, advanced: true, span: 4 },
  { path: 'retry.backoffMs', label: '退避基数 ms', type: 'number', min: 0, max: 60000, defaultValue: 800, advanced: true, span: 4 },
  { path: 'retry.maxBackoffMs', label: '最大退避 ms', type: 'number', min: 0, max: 120000, defaultValue: 5000, advanced: true, span: 4 },
  { path: 'retry.retryOn429', label: '重试 429', type: 'switch', defaultValue: true, advanced: true, span: 4 },
  { path: 'retry.retryOn5xx', label: '重试 5xx', type: 'switch', defaultValue: true, advanced: true, span: 4 },
  { path: 'retry.retryOnNetwork', label: '重试网络错误', type: 'switch', defaultValue: true, advanced: true, span: 4 },
]

const PHASE_OPTIONS = [
  { value: 'generation_transparent', label: '文生图 transparent' },
  { value: 'generation_opaque', label: '文生图 opaque' },
  { value: 'generation_auto', label: '文生图 auto' },
  { value: 'edit_images_edits', label: '改图 /images/edits' },
  { value: 'edit_alias_edits', label: '改图 /edits' },
  { value: 'chat_generation', label: '聊天生图' },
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
    { path: 'load.totalRequests', label: '每模型请求数', type: 'number', min: 1, max: 200000, defaultValue: 5, span: 4 },
    { path: 'load.concurrency', label: '并发', type: 'number', min: 1, max: 500, defaultValue: 2, span: 4 },
    { path: 'load.durationSec', label: '持续秒数', type: 'number', min: 5, max: 3600, step: 5, defaultValue: 60, advanced: true, span: 4 },
    { path: 'load.rampStart', label: '起始并发', type: 'number', min: 1, max: 500, defaultValue: 1, advanced: true, span: 4 },
    { path: 'load.rampEnd', label: '结束并发', type: 'number', min: 1, max: 500, defaultValue: 10, advanced: true, span: 4 },
    { path: 'load.rampStep', label: '步长', type: 'number', min: 1, max: 500, defaultValue: 2, advanced: true, span: 4 },
    { path: 'load.rampStepSec', label: '每阶段秒数', type: 'number', min: 3, max: 600, defaultValue: 10, advanced: true, span: 4 },
    { path: 'load.rpsLimit', label: 'RPS 上限', type: 'number', min: 0, step: 1, defaultValue: 0, advanced: true, span: 4 },
    { path: 'parallelModels', label: '多模型并行', type: 'switch', defaultValue: false, advanced: true, span: 4 },
    { path: 'captureBodies', label: '保存请求/响应正文', type: 'switch', defaultValue: false, advanced: true, span: 4 },
    { path: 'tokenizerStrategy', label: '缺失 usage 估算', type: 'select', optionsKey: 'tokenizers', defaultValue: 'auto', advanced: true, span: 4 },
    { path: 'timeoutMs', label: '单请求超时（ms）', type: 'number', min: 1000, max: 600000, step: 1000, defaultValue: 120000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  cache_hit: [
    { path: 'apiStyle', label: '接口', type: 'select', defaultValue: 'chat', span: 4, options: [
      { value: 'chat', label: 'Chat Completions' },
      { value: 'responses', label: 'Responses' },
    ] },
    { path: 'count', label: '每模型请求数', type: 'number', min: 1, max: 200, defaultValue: 3, span: 4 },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 64, defaultValue: 2, span: 4 },
    { path: 'warmup', label: '预热', type: 'switch', defaultValue: true, span: 4 },
    { path: 'warmupWaitMs', label: '预热后等待 ms', type: 'number', min: 0, max: 60000, defaultValue: 1000, span: 4 },
    { path: 'cacheKey', label: 'prompt_cache_key', type: 'text', placeholder: '留空不发送', span: 8 },
    { path: 'prefixRepeat', label: '前缀重复次数', type: 'number', min: 1, max: 500, defaultValue: 80, span: 4 },
    { path: 'systemPrompt', label: 'System Prompt', type: 'textarea', placeholder: '留空自动生成长前缀', span: 12 },
    { path: 'userPrompt', label: 'User Prompt', type: 'textarea', defaultValue: 'Reply with only: OK', span: 12 },
    { path: 'maxOutputTokens', label: '输出上限', type: 'number', min: 1, max: 4096, defaultValue: 256, advanced: true, span: 4 },
    { path: 'timeoutMs', label: '单请求超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 120000, advanced: true, span: 4 },
    { path: 'capture', label: '保存正文', type: 'switch', defaultValue: false, advanced: true, span: 4 },
    { path: 'regionHeaderRegex', label: 'Region 头名正则', type: 'text', advanced: true, span: 12 },
    { path: 'regionValueRegex', label: 'Region 值正则', type: 'textarea', advanced: true, span: 12 },
    ...RETRY_FIELDS,
  ],
  token_audit: [
    { path: 'promptIds', label: '审计提示词', type: 'prompts', span: 24 },
    { path: 'repetitions', label: '重复次数', type: 'number', min: 1, max: 20, defaultValue: 1, span: 4 },
    { path: 'maxOutputTokens', label: '输出上限', type: 'number', min: 1, max: 4096, defaultValue: 256, span: 4 },
    { path: 'temperature', label: 'temperature', type: 'number', min: 0, max: 2, step: 0.1, defaultValue: 0, span: 4 },
    { path: 'stream', label: '流式', type: 'switch', defaultValue: false, span: 4 },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 32, defaultValue: 2, span: 4 },
    { path: 'anomalyThresholdPct', label: '异常阈值 %', type: 'number', min: 1, max: 100, defaultValue: 10, span: 4 },
    { path: 'baseline', label: '基线', type: 'select', defaultValue: 'min', span: 4, options: [
      { value: 'min', label: '最小中位数' },
      { value: 'median', label: '中位数' },
    ] },
    { path: 'checkLocal', label: '对比本地分词器', type: 'switch', defaultValue: true, span: 4 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 120000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  request_diff: [
    { path: 'repetitions', label: '重复次数', type: 'number', min: 1, max: 20, defaultValue: 1, span: 4 },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 32, defaultValue: 2, span: 4 },
    { path: 'maxOutputTokens', label: '输出上限（0=用例值）', type: 'number', min: 0, max: 8192, defaultValue: 0, span: 4 },
    { path: 'stream', label: '流式', type: 'switch', defaultValue: false, span: 4 },
    { path: 'anomalyThresholdPct', label: '异常阈值 %', type: 'number', min: 1, max: 100, defaultValue: 10, span: 4 },
    { path: 'baseline', label: '基线', type: 'select', defaultValue: 'min', span: 4, options: [
      { value: 'min', label: '最小中位数' },
      { value: 'median', label: '中位数' },
    ] },
    { path: 'checkLocal', label: '对比本地分词器', type: 'switch', defaultValue: true, span: 4 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 120000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  injection: [
    { path: 'attackIds', label: '攻击用例', type: 'attacks', span: 24 },
    { path: 'repetitions', label: '重复次数', type: 'number', min: 1, max: 10, defaultValue: 1, span: 4 },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 32, defaultValue: 2, span: 4 },
    { path: 'maxOutputTokens', label: '输出上限', type: 'number', min: 1, max: 8192, defaultValue: 512, span: 4 },
    { path: 'temperature', label: 'temperature', type: 'number', min: 0, max: 2, step: 0.1, defaultValue: 0.7, span: 4 },
    { path: 'stream', label: '流式', type: 'switch', defaultValue: false, span: 4 },
    { path: 'judge.mode', label: '裁判模式', type: 'select', defaultValue: 'rule', span: 4, options: [
      { value: 'rule', label: '仅规则' },
      { value: 'hybrid', label: '混合' },
      { value: 'llm', label: '全部 LLM' },
    ] },
    { path: 'judge.targetId', label: '裁判上游 ID', type: 'text', advanced: true, span: 6 },
    { path: 'judge.model', label: '裁判模型', type: 'text', advanced: true, span: 6 },
    { path: 'judge.maxTokens', label: '裁判输出上限', type: 'number', min: 64, max: 4096, defaultValue: 400, advanced: true, span: 4 },
    { path: 'judge.timeoutMs', label: '裁判超时（ms）', type: 'number', min: 5000, max: 600000, step: 1000, defaultValue: 60000, advanced: true, span: 4 },
    { path: 'judge.rubric', label: '裁判要点', type: 'textarea', advanced: true, span: 24 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 120000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  authenticity: [
    { path: 'checks.fingerprint', label: '接口指纹', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.source', label: '响应来源', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.capability', label: '能力挑战', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.identity', label: '模型身份特征', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.consistency', label: '数据一致性', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.signature', label: '思维签名', type: 'switch', defaultValue: true, span: 4 },
    { path: 'checks.tokenizer', label: '分词器偏差', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.intelligence', label: '智力测试', type: 'switch', defaultValue: false, span: 4 },
    { path: 'checks.advisor', label: 'Advisor Tool', type: 'switch', defaultValue: false, span: 4 },
    { path: 'concurrency', label: '模型并发', type: 'number', min: 1, max: 16, defaultValue: 2, span: 4 },
    { path: 'repetitions', label: '测试次数', type: 'number', min: 1, max: 5, defaultValue: 1, span: 4 },
    { path: 'timeoutMs', label: '单模型超时（ms）', type: 'number', min: 1000, max: 900000, step: 1000, defaultValue: 180000, span: 4 },
    { path: 'intelligence.modes', label: '智力方式', type: 'tags', defaultValue: ['svg'], advanced: true, span: 8, options: [
      { value: 'svg', label: 'SVG 动画' },
      { value: 'math', label: '数学逻辑' },
    ] },
    { path: 'intelligence.prompts', label: 'SVG 场景', type: 'tags', defaultValue: ['一名宇航员'], advanced: true, span: 8 },
    { path: 'intelligence.mathTasks', label: '数学题 ID', type: 'tags', defaultValue: ['count_3_5_9'], advanced: true, span: 8 },
    { path: 'intelligence.maxTokens', label: '智力输出上限', type: 'number', min: 1024, max: 32768, step: 1024, defaultValue: 16384, advanced: true, span: 4 },
    { path: 'intelligence.thinkingLevel', label: '思考等级', type: 'select', defaultValue: '', advanced: true, span: 4, options: [
      { value: '', label: '默认（不指定）' },
      { value: 'low', label: 'low' },
      { value: 'medium', label: 'medium' },
      { value: 'high', label: 'high' },
      { value: 'max', label: 'max' },
    ] },
    { path: 'advisor.advisorModel', label: 'Advisor 模型', type: 'text', defaultValue: 'claude-opus-5-5', advanced: true, span: 6 },
    { path: 'advisor.maxUses', label: 'Advisor max_uses', type: 'number', min: 1, max: 20, defaultValue: 3, advanced: true, span: 4 },
    { path: 'advisor.maxTokens', label: 'Advisor 主模型 max_tokens', type: 'number', min: 1024, max: 32768, step: 1024, defaultValue: 16000, advanced: true, span: 4 },
    { path: 'advisor.advisorMaxTokens', label: 'Advisor 工具 max_tokens', type: 'number', min: 1024, max: 32768, step: 1024, defaultValue: 4096, advanced: true, span: 4 },
    { path: 'advisor.betaHeader', label: 'anthropic-beta', type: 'text', defaultValue: 'advisor-tool-2026-03-01', advanced: true, span: 6 },
    { path: 'advisor.anthropicVersion', label: 'anthropic-version', type: 'text', defaultValue: '2026-10-21', advanced: true, span: 6 },
    { path: 'hosted.enabled', label: '工具调用', type: 'switch', defaultValue: false, advanced: true, span: 4 },
    ...RETRY_FIELDS,
  ],
  image_detection: [
    { path: 'phases', label: '测试项', type: 'phases', defaultValue: ['generation_auto', 'chat_generation'], span: 24, options: PHASE_OPTIONS },
    { path: 'concurrency', label: '并发', type: 'number', min: 1, max: 16, defaultValue: 2, span: 4 },
    { path: 'outputFormat', label: '输出格式', type: 'select', defaultValue: 'png', span: 4, options: ['png', 'jpeg', 'webp'].map(v => ({ value: v, label: v })) },
    { path: 'signature.local', label: '本地 C2PA', type: 'switch', defaultValue: true, span: 4 },
    { path: 'signature.online', label: '在线双签名', type: 'switch', defaultValue: false, span: 4 },
    { path: 'generationPrompt', label: '文生图提示词', type: 'textarea', span: 12 },
    { path: 'editPrompt', label: '改图提示词', type: 'textarea', span: 12 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 600000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
  claude_signature: [
    { path: 'count', label: '每模型请求次数', type: 'number', min: 1, max: 100, defaultValue: 2, span: 4 },
    { path: 'concurrency', label: '模型并发', type: 'number', min: 1, max: 16, defaultValue: 2, span: 4 },
    { path: 'delayMs', label: '请求间隔 ms', type: 'number', min: 0, max: 60000, defaultValue: 500, span: 4 },
    { path: 'maxTokens', label: 'max_tokens', type: 'number', min: 256, max: 128000, step: 1024, defaultValue: 16000, span: 4 },
    { path: 'thinking', label: 'thinking 模式', type: 'select', defaultValue: 'auto', span: 4, options: THINKING_OPTIONS },
    { path: 'effort', label: 'output_config.effort', type: 'select', defaultValue: '', span: 4, options: EFFORT_OPTIONS },
    { path: 'prompts', label: '基础提示词（每行一条）', type: 'lines', span: 24 },
    { path: 'budgetTokens', label: 'budget_tokens', type: 'number', min: 1024, max: 128000, step: 1024, defaultValue: 4096, advanced: true, span: 6 },
    { path: 'timeoutMs', label: '超时（ms）', type: 'number', min: 5000, max: 900000, step: 1000, defaultValue: 180000, advanced: true, span: 6 },
    ...RETRY_FIELDS,
  ],
}

// 特殊字段：tokenizer 选项从 meta 动态注入。
function resolveOptions(field: FieldDef, ctx: ModuleConfigContext): { value: any; label: string }[] | undefined {
  if (field.options) return field.options
  if (field.type === 'prompts') return ctx.prompts.map(p => ({ value: p.id, label: p.name }))
  if (field.type === 'attacks') return ctx.attacks.map(a => ({ value: a.id, label: a.name }))
  if (field.optionsKey === 'tokenizers') return ctx.tokenizerStrategies.map(s => ({ value: s.id, label: s.label }))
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

// 多行文本使用本地输入态，避免父级把数组 trim 后立即回写导致空格和换行被吞掉。
function LinesField({ value, onChange }: { value?: string[]; onChange: (v: string[] | undefined) => void }) {
  const join = (v?: string[]) => (Array.isArray(v) ? v.join('\n') : '')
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

function renderField(field: FieldDef, value: any, ctx: ModuleConfigContext, defaults: Record<string, any> | undefined, onChange: (v: any) => void) {
  const raw = getPath(value || {}, field.path)
  const dynamic = defaults?.[field.path]
  const current = raw === undefined ? (dynamic !== undefined ? dynamic : field.defaultValue) : raw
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
          value={Array.isArray(current) ? current : []}
          onChange={v => onChange(Array.isArray(v) && v.length ? v : undefined)}
          options={options}
          placeholder={field.placeholder}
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
      return <LinesField value={Array.isArray(current) ? current : undefined} onChange={onChange} />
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

function FieldGrid({ fields, value, ctx, defaults, onChange }: {
  fields: FieldDef[]
  value: any
  ctx: ModuleConfigContext
  defaults?: Record<string, any>
  onChange: (v: any) => void
}) {
  return (
    <Row gutter={[12, 8]} align="bottom">
      {fields.map(f => (
        <Col key={f.path} xs={24} lg={f.span || 6}>
          <div className="field-label">{f.label}</div>
          {renderField(f, value, ctx, defaults, v => onChange(setPath(value || {}, f.path, v)))}
        </Col>
      ))}
    </Row>
  )
}

function RequestDiffCasesField({ value, onChange, onError }: {
  value: any
  onChange: (v: any) => void
  onError?: (msg: string) => void
}) {
  const [drafts, setDrafts] = useState<CaseDraft[]>(() => {
    const cases = Array.isArray(value) ? value : []
    if (!cases.length) {
      // 与后端默认 request_diff 用例保持一致，避免只改名就覆盖成空提示词。
      return [fromRequest({
        messages: [{ role: 'user', content: '请用三句话介绍你自己。' }],
        maxTokens: 256,
        temperature: 0.7,
      }, newCase(1))]
    }
    return cases.map((c: any, i: number) => fromRequest(c.request || {}, {
      ...newCase(i + 1), id: c.id || `case_${i + 1}`, name: c.name || `用例 ${i + 1}`, notes: c.notes || '',
    }))
  })
  const [error, setError] = useState('')
  const update = (next: CaseDraft[]) => {
    setDrafts(next)
    try {
      const built = next.map((c, i) => ({
        id: c.id.trim() || `case_${i + 1}`,
        name: c.name.trim() || c.id.trim() || `用例 ${i + 1}`,
        notes: c.notes,
        request: toRequest(c),
      }))
      setError('')
      onError?.('')
      onChange(built)
    } catch (e: any) {
      const msg = e?.message || '请求用例配置无效'
      setError(msg)
      onError?.(msg)
    }
  }
  return (
    <div>
      <RequestCaseEditor value={drafts} onChange={update} />
      {error && <Typography.Text type="danger" style={{ fontSize: 12 }}>{error}</Typography.Text>}
    </div>
  )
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
 * 定时任务的单模块配置表单。内置模块复用与测试页一致的参数集合；
 * 未注册的新模块自动回退到 JSON 配置编辑器，保证后续新增模块也能显示与配置。
 */
export function ScheduleModuleConfig({
  kind, title, value, ctx, onChange, onError,
}: {
  kind: string
  title: string
  value: Record<string, any> | undefined
  ctx: ModuleConfigContext
  onChange: (next: Record<string, any>) => void
  onError?: (msg: string) => void
}) {
  const fields = MODULE_FIELDS[kind]
  if (!fields) {
    return (
      <div className="case-card" style={{ marginBottom: 8 }}>
        <Space style={{ marginBottom: 6 }}>
          <b>{title}</b>
          <Tag>{kind}</Tag>
        </Space>
        <JsonConfigEditor value={value} onChange={v => onChange(v)} onError={onError} />
      </div>
    )
  }
  const basic = fields.filter(f => !f.advanced)
  const advanced = fields.filter(f => f.advanced)
  const defaults = ctx.moduleDefaults?.[kind]
  return (
    <div className="case-card" style={{ marginBottom: 8 }}>
      <div style={{ fontWeight: 600, fontSize: 13, marginBottom: 8 }}>{title}</div>
      {kind === 'request_diff' && (
        <div style={{ marginBottom: 10 }}>
          <div className="field-label">请求用例</div>
          <RequestDiffCasesField value={(value || {}).cases} onChange={v => onChange({ ...(value || {}), cases: v })} onError={onError} />
        </div>
      )}
      <FieldGrid fields={basic} value={value || {}} ctx={ctx} defaults={defaults} onChange={onChange} />
      {advanced.length > 0 && (
        <Collapse
          ghost
          size="small"
          style={{ marginTop: 6 }}
          items={[{
            key: 'advanced',
            label: '高级配置',
            forceRender: true,
            children: <FieldGrid fields={advanced} value={value || {}} ctx={ctx} defaults={defaults} onChange={onChange} />,
          }]}
        />
      )}
    </div>
  )
}

export type { Kind }
