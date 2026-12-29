import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Checkbox, Col, Form, Input, InputNumber, Row, Select, Space,
  Switch, Tag, Tooltip, message,
} from 'antd'
import {
  DeleteOutlined, DownOutlined, PlusOutlined, PlayCircleOutlined, SafetyCertificateOutlined, UpOutlined,
} from '@ant-design/icons'
import { api } from '../api'
import { PageHeader, SummaryLine } from '../components/common'
import { ModelMultiSelect, TargetSelect, autoTargetLabel, useTargets } from '../components/TargetModel'
import { isAuthenticityHostedReady } from '../authenticity'
import { buildRetryConfig } from '../retry'
import type { AuthenticityHostedConfig } from '../types'

interface Row {
  targetId: string
  models: string[]
  label: string
  protocol: string
  apiStyle: string
  authMode: string
  apiVersion: string
}

const emptyRow = (): Row => ({ targetId: '', models: [], label: '', protocol: 'auto', apiStyle: 'chat', authMode: 'api-key', apiVersion: '' })

const openAIAPIStyleOptions = [
  { value: 'chat', label: 'OpenAI Chat' },
  { value: 'responses', label: 'OpenAI Responses' },
  { value: 'auto', label: '自动（仅 OpenAI）' },
]

function inferModelProtocol(model: string): 'openai' | 'claude' | 'gemini' {
  const name = model.trim().toLowerCase()
  if (name.includes('claude')) return 'claude'
  if (name.includes('gemini') || name.includes('learnlm')) return 'gemini'
  return 'openai'
}

// 返回 null 表示该行可能走 OpenAI，需要展示 apiStyle 选择；
// 返回字符串表示该行只会走 Claude / Gemini 原生接口，展示对应提示。
function rowNativeProtocolHint(row: Row, targetProtocol?: string): string | null {
  const rowProto = (row.protocol || 'auto').toLowerCase()
  if (rowProto === 'openai') return null
  if (rowProto === 'claude' || rowProto === 'gemini') {
    return rowProto === 'claude' ? 'Claude 原生接口' : 'Gemini 原生接口'
  }
  const targetProto = (targetProtocol || 'auto').toLowerCase()
  if (targetProto === 'openai') return null
  if (targetProto === 'claude' || targetProto === 'gemini') {
    return targetProto === 'claude' ? 'Claude 原生接口' : 'Gemini 原生接口'
  }
  if (!row.models.length) return null
  const inferred = new Set(row.models.map(inferModelProtocol))
  if (inferred.has('openai')) return null
  if (inferred.size === 1) {
    return [...inferred][0] === 'claude' ? 'Claude 原生接口' : 'Gemini 原生接口'
  }
  return 'Claude / Gemini 原生接口'
}

interface CheckState {
  fingerprint: boolean
  source: boolean
  identity: boolean
  consistency: boolean
  integrity: boolean
  signature: boolean
  intelligence: boolean
  advisor: boolean
  /** 工具调用由后端 hosted.enabled 控制，这里统一成一个模块开关。 */
  hosted: boolean
  builtinTool: boolean
  stream: boolean
}

const defaultChecks: CheckState = {
  fingerprint: true,
  source: true,
  identity: true,
  consistency: true,
  integrity: true,
  signature: true,
  intelligence: false,
  advisor: false,
  hosted: false,
  builtinTool: false,
  stream: false,
}

const checkKeys: (keyof CheckState)[] = [
  'fingerprint', 'source', 'identity', 'consistency', 'integrity', 'signature',
  'advisor', 'hosted', 'builtinTool', 'stream', 'intelligence',
]

const defaultAdvisorPrompt = '请先咨询 advisor：Go Worker Pool 优雅关闭的关键要点是什么？然后用不超过 3 条要点回答。'
const defaultBuiltinToolPrompt = 'Use the built-in code execution tool to calculate the sum of squares of integers from 1 through 987. Output only the integer.'
const defaultBuiltinToolExpected = '320988850'
const defaultStreamPrompt = '请用英文逐行写出从 1 到 200 的每个数字的英文写法（例如 one, two, three ...），每行一个，不要省略，不要解释。'

/** 单个检测模块卡片：标题行即主开关，开启后在卡片内部展开该模块的配置区。 */
function CheckModule({ id, label, checked, onChange, extra, children, defaultExpanded = false }: {
  id: string
  label: string
  checked: boolean
  onChange: (checked: boolean) => void
  /** 标题行右侧、开关之前的模块级状态或操作。 */
  extra?: ReactNode
  children?: ReactNode
  defaultExpanded?: boolean
}) {
  const [expanded, setExpanded] = useState(defaultExpanded && checked)
  useEffect(() => {
    if (!checked) setExpanded(false)
  }, [checked])
  const configurable = checked && !!children
  return (
    <div className={`check-module${checked ? ' is-on' : ''}`}>
      <div className="check-module-head">
        <label className="check-module-title" htmlFor={`check-${id}`}>{label}</label>
        {extra && <div className="check-module-extra">{extra}</div>}
        {configurable && (
          <Button
            type="text"
            size="small"
            style={{ paddingInline: 4 }}
            icon={expanded ? <UpOutlined /> : <DownOutlined />}
            aria-label={expanded ? `收起${label}配置` : `展开${label}配置`}
            aria-expanded={expanded}
            title={expanded ? '收起配置' : '展开配置'}
            onClick={() => setExpanded(v => !v)}
          />
        )}
        <Switch id={`check-${id}`} checked={checked} onChange={onChange} aria-label={label} />
      </div>
      {configurable && expanded && (
        <div className="check-module-config" role="region" aria-label={`${label}配置`}>
          {children}
        </div>
      )}
    </div>
  )
}

/** 智力测试的快捷场景；也可以直接输入自定义主语。 */
const intelPresets = [
  { value: '一名宇航员', label: '宇航员骑自行车' },
  { value: '一只橘猫', label: '橘猫骑自行车' },
  { value: '一只霸王龙', label: '霸王龙骑自行车' },
  { value: '一名外卖骑手', label: '外卖骑手骑自行车' },
  { value: '一个复古机器人', label: '复古机器人骑自行车' },
  { value: '一只企鹅', label: '企鹅骑自行车' },
]

export default function AuthenticityNew() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [form] = Form.useForm()
  const { data: targets = [] } = useTargets()
  const [rows, setRows] = useState<Row[]>([emptyRow()])
  const [checks, setChecks] = useState<CheckState>(defaultChecks)
  const [submitting, setSubmitting] = useState(false)
  const concurrency = Form.useWatch('concurrency', form)
  const repetitions = Form.useWatch('repetitions', form) || 1
  const intelPrompts = Form.useWatch('intelPrompts', form) || []
  const intelModes = Form.useWatch('intelModes', form) || []
  const intelMathTasks = Form.useWatch('intelMathTasks', form) || []

  const { data: configData } = useQuery({ queryKey: ['authenticityConfig'], queryFn: api.authenticityConfig })
  const { data: promptsData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const prompts = promptsData?.items || []
  const hostedSettings = configData?.settings as AuthenticityHostedConfig | undefined
  const mathTaskOptions = configData?.mathTasks || []
  const hostedReady = isAuthenticityHostedReady(hostedSettings)
  // 设置默认值只在配置首次加载时应用；窗口重新聚焦触发配置刷新时不能
  // 覆盖用户在当前页面手工勾选的结果。
  const hostedDefaultsApplied = useRef(false)
  const advisorDefaultsApplied = useRef(false)
  const builtinDefaultsApplied = useRef(false)
  const streamDefaultsApplied = useRef(false)
  const integrityDefaultsApplied = useRef(false)

  useEffect(() => {
    if (!hostedSettings || hostedDefaultsApplied.current) return
    hostedDefaultsApplied.current = true
    setChecks(prev => ({ ...prev, hosted: !!hostedSettings.defaultEnabled }))
  }, [hostedSettings, hostedReady])

  useEffect(() => {
    const a = configData?.advisorDefaults
    if (!a || advisorDefaultsApplied.current) return
    advisorDefaultsApplied.current = true
    const patch: Record<string, any> = {}
    const setIf = (field: string, value: any) => {
      if (value !== undefined && value !== null && !form.isFieldTouched(field)) patch[field] = value
    }
    setIf('advAdvisorModel', a.advisorModel)
    setIf('advMaxUses', a.maxUses)
    setIf('advMaxTokens', a.maxTokens)
    setIf('advToolType', a.toolType)
    setIf('advToolName', a.toolName)
    setIf('advBeta', a.betaHeader)
    setIf('advAnthropicVersion', a.anthropicVersion)
    setIf('advPrompt', a.prompt)
    if (Object.keys(patch).length) form.setFieldsValue(patch)
  }, [configData, form])

  useEffect(() => {
    const b = configData?.builtinToolDefaults
    if (!b || builtinDefaultsApplied.current) return
    builtinDefaultsApplied.current = true
    const patch: Record<string, any> = {}
    const setIf = (field: string, value: any) => {
      if (value !== undefined && value !== null && !form.isFieldTouched(field)) patch[field] = value
    }
    setIf('btPrompt', b.prompt)
    setIf('btExpected', b.expected)
    setIf('btMaxTokens', b.maxTokens)
    setIf('btThinkingLevel', b.thinkingLevel)
    if (b.timeoutMs) setIf('btTimeoutSec', Math.max(1, Math.round(b.timeoutMs / 1000)))
    if (Object.keys(patch).length) form.setFieldsValue(patch)
  }, [configData, form])

  useEffect(() => {
    const s = configData?.streamDefaults
    if (!s || streamDefaultsApplied.current) return
    streamDefaultsApplied.current = true
    const patch: Record<string, any> = {}
    const setIf = (field: string, value: any) => {
      if (value !== undefined && value !== null && !form.isFieldTouched(field)) patch[field] = value
    }
    setIf('streamPrompt', s.prompt)
    setIf('streamMaxTokens', s.maxTokens)
    if (s.timeoutMs) setIf('streamTimeoutSec', Math.max(1, Math.round(s.timeoutMs / 1000)))
    setIf('streamMinTotalMs', s.minTotalMs)
    setIf('streamBurstWindowMs', s.burstWindowMs)
    setIf('streamCount', s.count)
    if (Object.keys(patch).length) form.setFieldsValue(patch)
  }, [configData, form])

  useEffect(() => {
    const d = configData?.integrityDefaults
    if (!d || integrityDefaultsApplied.current) return
    integrityDefaultsApplied.current = true
    const patch: Record<string, any> = {}
    const setIf = (field: string, value: any) => {
      if (value !== undefined && value !== null && !form.isFieldTouched(field)) patch[field] = value
    }
    setIf('intPromptIds', d.promptIds)
    setIf('intAnomalyThresholdPct', d.anomalyThresholdPct)
    setIf('intFileUri', d.fileUri)
    setIf('intFileSamples', d.fileSamples)
    setIf('intLongContextTokens', d.longContextTokens)
    setIf('intThinkingSamples', d.thinkingSamples)
    setIf('intSignatureLimit', d.signatureCharsPerThoughtToken)
    setIf('intMaxOutputTokens', d.maxOutputTokens)
    setIf('intTokenScalingProbe', d.tokenScalingProbe)
    setIf('intTokenScalingPadTokens', d.tokenScalingPadTokens)
    if (Array.isArray(d.fixedReplyPatterns)) setIf('intFixedReplyPatterns', d.fixedReplyPatterns.join('\n'))
    if (Object.keys(patch).length) form.setFieldsValue(patch)
  }, [configData, form])

  const validRows = useMemo(
    () => rows.filter(r => r.targetId && r.models.length > 0),
    [rows],
  )
  const modelCount = validRows.reduce((n, r) => n + r.models.length, 0)

  // 启动前把本次实际会执行的检测项列出来，避免“工具调用”这种独立开关
  // 被误以为没有生效。
  const selectedCheckLabels = useMemo(() => {
    const out: string[] = []
    if (checks.fingerprint) out.push('指纹')
    if (checks.source) out.push('来源')
    if (checks.identity) out.push('身份')
    if (checks.consistency) out.push('一致性')
    if (checks.integrity) out.push('完整性')
    if (checks.signature) out.push('签名')
    if (checks.intelligence) {
      const svgCount = intelModes.includes('svg') ? intelPrompts.length : 0
      const mathCount = intelModes.includes('math') ? intelMathTasks.length : 0
      const total = svgCount + mathCount
      out.push(total > 1 ? `智力×${total}` : '智力')
    }
    if (checks.hosted) out.push('工具调用')
    if (checks.builtinTool) out.push('内置工具')
    if (checks.stream) out.push('流式')
    if (checks.advisor) out.push('Advisor')
    return out
  }, [checks, intelModes, intelPrompts, intelMathTasks])
  const hasAnyCheck = selectedCheckLabels.length > 0

  const setRow = (i: number, patch: Partial<Row>) => {
    setRows(prev => prev.map((r, idx) => idx === i ? { ...r, ...patch } : r))
  }

  const setCheck = (key: keyof CheckState, checked: boolean) => {
    setChecks(prev => ({ ...prev, [key]: checked }))
  }

  const allChecksSelected = useMemo(() => checkKeys.every(key => checks[key]), [checks])
  const toggleAllChecks = () => {
    const next = !allChecksSelected
    setChecks(prev => {
      const updated = { ...prev }
      for (const key of checkKeys) updated[key] = next
      return updated
    })
  }

  const submit = async () => {
    if (!validRows.length) return message.error('请至少配置一个上游和模型')
    if (!hasAnyCheck) return message.error('请至少启用一个检测项')
    if (checks.intelligence && !intelModes.length) return message.error('请至少选择一种智力测试方式')
    if (checks.intelligence && intelModes.includes('svg') && intelPrompts.length > 8) return message.error('智力测试最多选择 8 个场景')
    if (checks.intelligence && intelModes.includes('math') && !intelMathTasks.length) return message.error('数学逻辑测试至少选择一道题')
    setSubmitting(true)
    try {
      // 配置区按开关条件渲染，关闭后字段会从表单卸载；用 getFieldsValue(true)
      // 读取完整 store，保留用户之前填过的值。
      const v = form.getFieldsValue(true)
      if (checks.hosted && !hostedReady) {
        message.error('已启用工具调用检测，但设置中还没有配置 MCP 或证明页，请先到“设置”完成配置')
        setSubmitting(false)
        return
      }
      if (checks.builtinTool) {
        if (!String(v.btPrompt || '').trim()) {
          message.error('请输入内置工具调用提示词')
          setSubmitting(false)
          return
        }
        if (!String(v.btExpected || '').trim()) {
          message.error('请输入内置工具调用期望结果')
          setSubmitting(false)
          return
        }
      }
      if (checks.stream && !String(v.streamPrompt || '').trim()) {
        message.error('请输入流式响应检测提示词')
        setSubmitting(false)
        return
      }
      const config = {
        targets: validRows.map(r => ({
          targetId: r.targetId,
          models: r.models,
          protocol: r.protocol || 'auto',
          apiStyle: r.apiStyle || 'chat',
          label: r.label || undefined,
          authMode: r.authMode || 'api-key',
          apiVersion: r.apiVersion || undefined,
        })),
        concurrency: v.concurrency,
        repetitions: Number(v.repetitions || 1),
        timeoutMs: Number(v.timeoutSec || 180) * 1000,
        checks: {
          fingerprint: checks.fingerprint,
          source: checks.source,
          identity: checks.identity,
          consistency: checks.consistency,
          integrity: checks.integrity,
          signature: checks.signature,
          intelligence: checks.intelligence,
          advisor: checks.advisor,
          builtinTool: checks.builtinTool,
          stream: checks.stream,
        },
        intelligence: {
          modes: v.intelModes || [],
          prompts: v.intelPrompts || undefined,
          mathTasks: v.intelMathTasks || undefined,
          maxTokens: Number(v.intelMaxTokens || 16384),
          thinkingLevel: v.intelThinkingLevel || undefined,
        },
        integrity: checks.integrity ? {
          promptIds: v.intPromptIds || undefined,
          anomalyThresholdPct: Number(v.intAnomalyThresholdPct || 10),
          fileUri: String(v.intFileUri || '').trim() || undefined,
          fileSamples: Number(v.intFileSamples || 3),
          longContextTokens: Number(v.intLongContextTokens || 30000),
          thinkingSamples: Number(v.intThinkingSamples || 1),
          signatureCharsPerThoughtToken: v.intSignatureLimit === undefined || v.intSignatureLimit === null
            ? undefined : Number(v.intSignatureLimit),
          maxOutputTokens: Number(v.intMaxOutputTokens || 0),
          tokenScalingProbe: v.intTokenScalingProbe !== false,
          tokenScalingPadTokens: Number(v.intTokenScalingPadTokens || 200),
          fixedReplyPatterns: String(v.intFixedReplyPatterns || '')
            .split(/\r?\n/).map(s => s.trim()).filter(Boolean),
        } : undefined,
        advisor: checks.advisor ? {
          toolType: v.advToolType || undefined,
          toolName: v.advToolName || undefined,
          advisorModel: v.advAdvisorModel || undefined,
          maxUses: Number(v.advMaxUses || 3),
          maxTokens: Number(v.advMaxTokens || 4096),
          prompt: v.advPrompt || undefined,
          betaHeader: v.advBeta || undefined,
          anthropicVersion: v.advAnthropicVersion || undefined,
        } : undefined,
        hosted: {
          enabled: checks.hosted,
          profile: hostedSettings?.profile || 'generic',
          providers: hostedSettings?.providers || { openai: true, claude: true, gemini: true },
          timeoutMs: Number(v.hostedTimeoutSec || 300) * 1000,
        },
        builtinTool: checks.builtinTool ? {
          prompt: String(v.btPrompt || '').trim() || undefined,
          expected: String(v.btExpected || '').trim() || undefined,
          maxTokens: Number(v.btMaxTokens || 2048),
          thinkingLevel: typeof v.btThinkingLevel === 'string' ? v.btThinkingLevel : undefined,
          timeoutMs: Number(v.btTimeoutSec || 300) * 1000,
        } : undefined,
        stream: checks.stream ? {
          prompt: String(v.streamPrompt || '').trim() || undefined,
          maxTokens: Number(v.streamMaxTokens || 4096),
          timeoutMs: Number(v.streamTimeoutSec || 180) * 1000,
          minTotalMs: Number(v.streamMinTotalMs || 1500),
          burstWindowMs: Number(v.streamBurstWindowMs || 150),
          count: Number(v.streamCount || 3),
        } : undefined,
        retry: buildRetryConfig(v, { maxRetries: 1, backoffMs: 800 }),
      }
      const res = await api.createRun('authenticity', config)
      message.success('模型真实性测试已启动')
      qc.invalidateQueries({ queryKey: ['runs'] })
      navigate(`/runs/${res.id}`)
    } catch (e: any) {
      message.error(e?.message || '启动失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <>
      <PageHeader title={<Space><SafetyCertificateOutlined /> 新建模型真实性测试</Space>} />
      <Form
        form={form}
        layout="vertical"
        initialValues={{
          concurrency: 3, repetitions: 1, timeoutSec: 180,
          hostedTimeoutSec: 300,
          maxRetries: 1, backoffMs: 800, maxBackoffMs: 5000,
          intelModes: ['svg', 'math'],
          intelPrompts: [intelPresets[0].value], intelMaxTokens: 16384,
          intelMathTasks: ['count_3_5_9'], intelThinkingLevel: '',
          advAdvisorModel: 'claude-opus-5-5',
          advMaxUses: 3,
          advMaxTokens: 4096,
          advToolType: 'advisor_20260301',
          advToolName: 'advisor',
          advBeta: 'advisor-tool-2026-03-01',
          advAnthropicVersion: '2026-10-21',
          advPrompt: defaultAdvisorPrompt,
          btPrompt: defaultBuiltinToolPrompt,
          btExpected: defaultBuiltinToolExpected,
          btMaxTokens: 2048,
          btThinkingLevel: 'low',
          btTimeoutSec: 300,
          streamPrompt: defaultStreamPrompt,
          streamMaxTokens: 4096,
          streamTimeoutSec: 180,
          streamMinTotalMs: 1500,
          streamBurstWindowMs: 150,
          streamCount: 3,
          intPromptIds: ['p_builtin_model_identity'],
          intAnomalyThresholdPct: 10,
          intFileUri: '',
          intFileSamples: 3,
          intLongContextTokens: 30000,
          intThinkingSamples: 1,
          intSignatureLimit: 20,
          intMaxOutputTokens: 0,
          intTokenScalingProbe: true,
          intTokenScalingPadTokens: 200,
          intFixedReplyPatterns: [
            '(?i)^\\s*(hello|hi|hey)\\b.{0,60}\\b(help|assist)\\b',
            '(?i)^\\s*(你好|您好).{0,30}(帮助|协助|帮您)',
          ].join('\n'),
        }}
      >
        <div className="panel">
          <div className="panel-title">1. 测试目标</div>
          {rows.map((row, i) => (
            <div className="case-card" key={i}>
              <Row gutter={[10, 10]} align="middle">
                <Col xs={24} lg={4}>
                  <TargetSelect
                    value={row.targetId}
                    targets={targets}
                    placeholder={`目标 ${i + 1}`}
                    onChange={v => {
                      const t = targets.find(x => x.id === v)
                      setRow(i, { targetId: v, models: [], label: autoTargetLabel(row, t, targets) })
                    }}
                  />
                </Col>
                <Col xs={24} lg={6}>
                  <ModelMultiSelect
                    targetId={row.targetId}
                    value={row.models}
                    onChange={v => setRow(i, { models: v || [] })}
                  />
                </Col>
                <Col xs={12} lg={2}>
                  <Tooltip title="认证协议：自动时按目标协议或模型名推断；Claude / Gemini 始终使用各自原生接口">
                    <Select
                      value={row.protocol}
                      onChange={v => setRow(i, { protocol: v })}
                      options={['auto', 'openai', 'claude', 'gemini'].map(p => ({ value: p, label: p === 'auto' ? '自动' : p }))}
                      aria-label="认证协议"
                      style={{ width: '100%' }}
                    />
                  </Tooltip>
                </Col>
                <Col xs={12} lg={3}>
                  {(() => {
                    const targetProto = targets.find(t => t.id === row.targetId)?.protocol
                    const nativeHint = rowNativeProtocolHint(row, targetProto)
                    if (nativeHint) {
                      return (
                        <Tooltip title="Claude / Gemini 始终走各自原生接口，不受 OpenAI 来源探针接口影响">
                          <div className="native-api-hint">{nativeHint}</div>
                        </Tooltip>
                      )
                    }
                    return (
                      <Tooltip title="OpenAI 来源探针接口（仅对 OpenAI 生效；不影响 Gemini / Claude 原生接口）">
                        <Select
                          value={row.apiStyle}
                          onChange={v => setRow(i, { apiStyle: v })}
                          options={openAIAPIStyleOptions}
                          aria-label="OpenAI 来源探针接口"
                          style={{ width: '100%' }}
                        />
                      </Tooltip>
                    )
                  })()}
                </Col>
                <Col xs={12} lg={3}>
                  <Select
                    value={row.authMode}
                    onChange={v => setRow(i, { authMode: v })}
                    options={[{ value: 'api-key', label: 'API Key' }, { value: 'bearer', label: 'Bearer' }]}
                    style={{ width: '100%' }}
                  />
                </Col>
                <Col xs={12} lg={3}>
                  <Input value={row.label} onChange={e => setRow(i, { label: e.target.value })} placeholder="标签（可选）" />
                </Col>
                <Col flex="auto" style={{ textAlign: 'right' }}>
                  <Button danger type="text" icon={<DeleteOutlined />} disabled={rows.length === 1} onClick={() => setRows(prev => prev.filter((_, idx) => idx !== i))} />
                </Col>
              </Row>
              {row.targetId && row.models.length === 0 && (
                <div className="muted" style={{ marginTop: 8, fontSize: 12 }}>请选择模型</div>
              )}
            </div>
          ))}
          <Button type="dashed" block icon={<PlusOutlined />} onClick={() => setRows(prev => [...prev, emptyRow()])}>
            添加上游
          </Button>
        </div>

        <div className="panel">
          <div className="panel-title">
            <span>2. 检测项</span>
            <Tooltip title={allChecksSelected ? '已全选，点击全部取消' : '选中全部检测项'}>
              <Button size="small" style={{ marginLeft: 'auto' }} onClick={toggleAllChecks}>
                {allChecksSelected ? '反选' : '全选'}
              </Button>
            </Tooltip>
          </div>
          <div className="check-module-list">
            <CheckModule id="fingerprint" label="接口指纹" checked={checks.fingerprint} onChange={v => setCheck('fingerprint', v)} />
            <CheckModule id="source" label="响应来源" checked={checks.source} onChange={v => setCheck('source', v)} />
            <CheckModule id="identity" label="模型身份特征" checked={checks.identity} onChange={v => setCheck('identity', v)} />
            <CheckModule id="consistency" label="数据一致性" checked={checks.consistency} onChange={v => setCheck('consistency', v)} />
            <CheckModule id="integrity" label="输入/响应完整性（Gemini）" checked={checks.integrity} onChange={v => setCheck('integrity', v)} defaultExpanded>
              <Row gutter={[12, 12]} align="top">
                <Col xs={24}>
                  <Form.Item name="intPromptIds" label="Token 对账提示词（引用提示词库）" style={{ marginBottom: 0 }}>
                    <Select
                      mode="multiple"
                      allowClear
                      options={prompts.map(p => ({ value: p.id, label: `${p.name}${p.tokenOverrides && Object.keys(p.tokenOverrides).length ? '（已校准）' : ''}` }))}
                      placeholder="默认使用内置“模型身份与知识截止”提示词"
                      maxTagCount="responsive"
                      showSearch
                      optionFilterProp="label"
                    />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={12} lg={4}>
                  <Form.Item name="intAnomalyThresholdPct" label="偏差 / 告警阈值 %" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={100} step={1} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="intFileSamples" label="非法 fileData 次数" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={20} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={5}>
                  <Form.Item name="intLongContextTokens" label="长上下文目标 tokens" style={{ marginBottom: 0 }}>
                    <InputNumber min={1000} max={200000} step={1000} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="intThinkingSamples" label="思考采样次数" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={10} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="intSignatureLimit" label="签名/思考 Token 告警" style={{ marginBottom: 0 }}>
                    <InputNumber min={0} max={1000} step={1} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="intMaxOutputTokens" label="输出上限 tokens（0=不限制）" style={{ marginBottom: 0 }}>
                    <InputNumber min={0} step={256} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={12} lg={4}>
                  <Form.Item name="intTokenScalingProbe" label="提示词长度缩放校验" valuePropName="checked" style={{ marginBottom: 0 }}>
                    <Switch />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={5}>
                  <Form.Item name="intTokenScalingPadTokens" label="缩放填充 tokens" style={{ marginBottom: 0 }}>
                    <InputNumber min={20} max={200000} step={50} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={24} lg={16}>
                  <Form.Item name="intFileUri" label="非法 fileData URI 模板（留空每次随机生成，支持 {nonce}）" style={{ marginBottom: 0 }}>
                    <Input className="code-input" placeholder="留空自动生成 gs://apiunit-nonexistent-<nonce>/nonexistent.jpg" />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={24}>
                  <Form.Item name="intFixedReplyPatterns" label="固定回复正则（每行一条，留空关闭）" style={{ marginBottom: 0 }}>
                    <Input.TextArea className="code-input" autoSize={{ minRows: 2, maxRows: 4 }} placeholder="每行一条正则，用于识别被网关替换的固定话术" />
                  </Form.Item>
                </Col>
              </Row>
              <div className="muted" style={{ marginTop: 8, fontSize: 12 }}>
                检测非法 gs:// fileData 是否被拒绝、提示词库 Token 对账（手工校准基准 + 本地分词器交叉校验 + 长度缩放增量校验）、动态 nonce 与固定回复规则、2xx 空包、长上下文思考与 thoughtSignature 比例告警。
              </div>
            </CheckModule>
            <CheckModule id="signature" label="思维签名真实性（Gemini / Claude / GPT）" checked={checks.signature} onChange={v => setCheck('signature', v)} />
            <CheckModule id="advisor" label="Claude Advisor Tool（仅 Claude）" checked={checks.advisor} onChange={v => setCheck('advisor', v)}>
              <Row gutter={[12, 12]} align="top">
                <Col xs={24} lg={8}>
                  <Form.Item name="advAdvisorModel" label="顾问模型" style={{ marginBottom: 0 }}>
                    <Input placeholder="claude-opus-5-5" />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="advMaxUses" label="max_uses" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={20} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={6}>
                  <Form.Item name="advMaxTokens" label="主模型 max_tokens" style={{ marginBottom: 0 }}>
                    <InputNumber min={1024} max={32768} step={1024} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={12} lg={5}>
                  <Form.Item name="advToolType" label="工具 type" style={{ marginBottom: 0 }}>
                    <Input />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="advToolName" label="工具 name" style={{ marginBottom: 0 }}>
                    <Input />
                  </Form.Item>
                </Col>
                <Col xs={24} lg={8}>
                  <Form.Item name="advBeta" label="anthropic-beta" style={{ marginBottom: 0 }}>
                    <Input />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={7}>
                  <Form.Item name="advAnthropicVersion" label="anthropic-version" style={{ marginBottom: 0 }}>
                    <Input />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={24}>
                  <Form.Item name="advPrompt" label="提示词" style={{ marginBottom: 0 }}>
                    <Input.TextArea autoSize={{ minRows: 2, maxRows: 5 }} />
                  </Form.Item>
                </Col>
              </Row>
            </CheckModule>
            <CheckModule
              id="hosted"
              label="工具调用（MCP / 证明页）"
              checked={checks.hosted}
              onChange={v => setCheck('hosted', v)}
              extra={(
                <>
                  <Tag color={hostedReady ? 'green' : 'default'} style={{ marginInlineEnd: 0 }}>
                    {hostedReady ? '已配置' : '未配置'}
                  </Tag>
                  <Button size="small" onClick={() => navigate('/settings')}>去设置</Button>
                </>
              )}
            >
              <Row gutter={[12, 12]} align="top">
                <Col xs={12} lg={6}>
                  <Form.Item name="hostedTimeoutSec" label="超时（秒）" style={{ marginBottom: 0 }}>
                    <InputNumber min={30} max={900} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
              {!hostedReady && (
                <Alert
                  style={{ marginTop: 10 }}
                  type="error"
                  showIcon
                  message="未配置 MCP 或证明页，无法启动"
                />
              )}
            </CheckModule>
            <CheckModule id="builtinTool" label="内置工具调用（代码执行）" checked={checks.builtinTool} onChange={v => setCheck('builtinTool', v)}>
              <Row gutter={[12, 12]} align="top">
                <Col xs={24}>
                  <Form.Item name="btPrompt" label="提示词" style={{ marginBottom: 0 }}>
                    <Input.TextArea autoSize={{ minRows: 2, maxRows: 4 }} />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={24} lg={8}>
                  <Form.Item name="btExpected" label="期望结果" style={{ marginBottom: 0 }}>
                    <Input placeholder="320988850" />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="btMaxTokens" label="输出上限（tokens）" style={{ marginBottom: 0 }}>
                    <InputNumber min={256} max={8192} step={256} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="btThinkingLevel" label="思考等级" style={{ marginBottom: 0 }}>
                    <Select
                      options={[
                        { value: '', label: '默认（不指定）' },
                        { value: 'low', label: 'low' },
                        { value: 'medium', label: 'medium' },
                        { value: 'high', label: 'high' },
                        { value: 'max', label: 'max' },
                      ]}
                    />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="btTimeoutSec" label="超时（秒）" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={900} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
            </CheckModule>
            <CheckModule id="stream" label="流式响应真实性（识别伪流式）" checked={checks.stream} onChange={v => setCheck('stream', v)}>
              <Row gutter={[12, 12]} align="top">
                <Col xs={24}>
                  <Form.Item name="streamPrompt" label="提示词" style={{ marginBottom: 0 }}>
                    <Input.TextArea autoSize={{ minRows: 2, maxRows: 4 }} />
                  </Form.Item>
                </Col>
              </Row>
              <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                <Col xs={12} lg={4}>
                  <Form.Item name="streamMaxTokens" label="输出上限（tokens）" style={{ marginBottom: 0 }}>
                    <InputNumber min={256} max={16384} step={256} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="streamTimeoutSec" label="超时（秒）" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={900} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="streamMinTotalMs" label="最短判定时长（ms）" style={{ marginBottom: 0 }}>
                    <InputNumber min={100} max={600000} step={100} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="streamBurstWindowMs" label="到达批次窗口（ms）" style={{ marginBottom: 0 }}>
                    <InputNumber min={10} max={60000} step={10} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={4}>
                  <Form.Item name="streamCount" label="次数" style={{ marginBottom: 0 }}>
                    <InputNumber min={1} max={10} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              </Row>
              <div className="muted" style={{ marginTop: 8, fontSize: 12 }}>
                按指定次数串行发起真实流式请求，检查 SSE 官方字段、回答分块数量与各事件到达时间分布；强证据伪流式会判失败并使模型结论变为可疑，多次结果可在报告中并排对比。
              </div>
            </CheckModule>
            <CheckModule id="intelligence" label="智力测试（SVG / 数学）" checked={checks.intelligence} onChange={v => setCheck('intelligence', v)}>
              <Row gutter={[12, 12]} align="top">
                <Col xs={24} lg={12}>
                  <Form.Item name="intelModes" label="测试方式" style={{ marginBottom: 0 }}>
                    <Checkbox.Group
                      options={[
                        { value: 'svg', label: 'SVG 动画' },
                        { value: 'math', label: '数学逻辑' },
                      ]}
                    />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={6}>
                  <Form.Item name="intelMaxTokens" label="输出上限（tokens）" style={{ marginBottom: 0 }}>
                    <InputNumber min={1024} max={32768} step={1024} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
                <Col xs={12} lg={6}>
                  <Form.Item name="intelThinkingLevel" label="思考等级" style={{ marginBottom: 0 }}>
                    <Select
                      options={[
                        { value: '', label: '默认（不指定）' },
                        { value: 'low', label: 'low' },
                        { value: 'medium', label: 'medium' },
                        { value: 'high', label: 'high' },
                        { value: 'max', label: 'max' },
                      ]}
                    />
                  </Form.Item>
                </Col>
              </Row>
              {intelModes.includes('svg') && (
                <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                  <Col xs={24} lg={15}>
                    <Form.Item name="intelPrompts" label="SVG 生成场景" style={{ marginBottom: 0 }}>
                      <Select
                        mode="tags"
                        allowClear
                        options={intelPresets}
                        placeholder="选择或输入场景"
                        tokenSeparators={[',', '，']}
                        maxTagCount="responsive"
                        showSearch
                      />
                    </Form.Item>
                  </Col>
                </Row>
              )}
              {intelModes.includes('math') && (
                <Row gutter={[12, 12]} align="top" style={{ marginTop: 12 }}>
                  <Col xs={24} lg={18}>
                    <Form.Item name="intelMathTasks" label="数学题目" style={{ marginBottom: 0 }}>
                      <Select
                        mode="multiple"
                        allowClear
                        options={mathTaskOptions.map(t => ({ value: t.id, label: t.name }))}
                        placeholder="选择题目"
                        maxTagCount="responsive"
                        optionRender={option => {
                          const task = mathTaskOptions.find(t => t.id === option.value)
                          if (!task) return option.label
                          return (
                            <div style={{ maxWidth: 680 }}>
                              <div>{task.name}</div>
                              <div className="muted" style={{ fontSize: 12, whiteSpace: 'normal', lineHeight: 1.45 }}>
                                {task.prompt}
                              </div>
                            </div>
                          )
                        }}
                      />
                    </Form.Item>
                  </Col>
                </Row>
              )}
            </CheckModule>
          </div>
        </div>

        <div className="panel">
          <div className="panel-title">3. 执行参数</div>
          <Row gutter={[16, 10]}>
            <Col xs={12} lg={4}><Form.Item name="concurrency" label="模型并发"><InputNumber min={1} max={16} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="repetitions" label="测试次数"><InputNumber min={1} max={5} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="timeoutSec" label="单请求超时（秒）"><InputNumber min={10} max={900} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="maxRetries" label="最大重试"><InputNumber min={0} max={5} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="backoffMs" label="退避基数 ms"><InputNumber min={0} max={60000} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="maxBackoffMs" label="最大退避 ms"><InputNumber min={0} max={120000} style={{ width: '100%' }} /></Form.Item></Col>
          </Row>
        </div>

        <div className="panel" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
          <SummaryLine items={[
            { label: '模型', value: modelCount },
            { label: '测试', value: `${modelCount * Number(repetitions)} 次` },
            { label: '并发', value: concurrency || 3 },
            { label: '检测项', value: selectedCheckLabels.join(' / ') || '未选择' },
          ]} />
          <Tooltip title={!modelCount ? '请先选择上游和模型' : !hasAnyCheck ? '请至少启用一个检测项' : ''}>
            <Button type="primary" size="large" icon={<PlayCircleOutlined />} loading={submitting} disabled={!modelCount || !hasAnyCheck} onClick={submit}>
              启动真实性检测
            </Button>
          </Tooltip>
        </div>
      </Form>
    </>
  )
}

