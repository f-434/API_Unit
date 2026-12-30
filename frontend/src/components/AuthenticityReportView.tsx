import ScrollTable from './ScrollTable'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Descriptions, Input, Modal, Popconfirm, Progress, Space, Spin, Tabs, Tag, Tooltip, message,
} from 'antd'
import { CodeOutlined, EyeOutlined, FileAddOutlined, ReloadOutlined } from '@ant-design/icons'
import { api } from '../api'
import type {
  AuthenticityCheck, AuthenticityLiveModel, AuthenticityModelReport, AuthenticityReport, Live,
} from '../types'
import { EmptyPanel, EvidenceText, IntelDownloadButtons, IntelMathResult, JsonBlock, Kpi, NotesCollapse } from './common'
import { ItemDrawer } from './RunItems'
import { fmtBytes, fmtMs, fmtTime } from '../format'

const verdictColor: Record<string, string> = {
  authentic: 'green',
  likely: 'cyan',
  suspicious: 'orange',
  counterfeit: 'red',
  inconclusive: 'default',
  error: 'red',
}

const verdictLabel: Record<string, string> = {
  authentic: '通过',
  likely: '较可信',
  suspicious: '可疑',
  counterfeit: '仿冒',
  inconclusive: '证据不足',
  error: '执行错误',
}

function formatStreamSeconds(ms: number): string {
  const s = ms / 1000
  return s < 1 ? `${s.toFixed(3)}s` : `${s.toFixed(2)}s`
}

// 兼容旧报告中以 ms 保存的流式证据，展示时统一转换为秒。
function convertStreamEvidenceText(text: string): string {
  // 兼容旧报告中的“突发”文案和 ms 单位，展示时统一转换。
  let out = (text || '').replace(/突发/g, '到达批次')
  if (!/\d\s*ms\b/.test(out)) return out
  return out.replace(/(\d+(?:\.\d+)?)\s*ms\b/g, (_, num: string) => formatStreamSeconds(Number(num)))
}

function checkEvidenceText(check: AuthenticityCheck): string {
  const text = check.evidence || ''
  if (check.group !== 'stream') return text
  return convertStreamEvidenceText(text)
}

const statusColor: Record<string, string> = { pass: 'green', fail: 'red', na: 'default', warn: 'gold' }
const statusLabel: Record<string, string> = { pass: '通过', fail: '失败', na: 'N/A', warn: '警告' }
const weightLabel: Record<string, string> = {
  hard: '硬证据', capability: '能力', metadata: '元数据', soft: '软证据',
}

const groupOrder = ['接口指纹', '响应来源', '工具调用情况', '模型身份', '数据一致性', '思维签名真实性', '输入/响应完整性', '流式响应', '智力测试', 'Claude Advisor Tool', '自定义探针']

interface ExecRow {
  key: string
  targetId: string
  targetName: string
  model: string
  protocol: string
  source: AuthenticityModelReport['source']
  repetition: number
  totalReps: number
  verdict: string
  confidence: string
  passed: number
  failed: number
  na: number
  durationMs: number
  checks: AuthenticityCheck[]
  error?: string
  modelReport: AuthenticityModelReport
}

function passRate(row: ExecRow): number {
  const denom = row.passed + row.failed
  if (denom <= 0) return 0
  return Math.round((row.passed / denom) * 100)
}

function buildExecRows(report: AuthenticityReport): ExecRow[] {
  const out: ExecRow[] = []
  for (const m of report.models || []) {
    const reps = m.repetitions || 1
    if (m.repVerdicts && m.repVerdicts.length > 0) {
      for (const rv of m.repVerdicts) {
        out.push({
          key: `${m.targetId}:${m.model}:${rv.repetition}`,
          targetId: m.targetId, targetName: m.targetName, model: m.model, protocol: m.protocol,
          source: m.source, repetition: rv.repetition, totalReps: reps,
          verdict: rv.verdict, confidence: rv.confidence,
          passed: rv.passed, failed: rv.failed, na: rv.na, durationMs: rv.durationMs,
          checks: (m.checks || []).filter(c => (c.repetition || 1) === rv.repetition),
          error: rv.error || m.error,
          modelReport: m,
        })
      }
      continue
    }
    if (reps > 1) {
      const grouped = new Map<number, AuthenticityCheck[]>()
      for (const c of m.checks || []) {
        const rep = c.repetition || 1
        const arr = grouped.get(rep) || []
        arr.push(c)
        grouped.set(rep, arr)
      }
      for (const [rep, checks] of grouped) {
        const passed = checks.filter(c => c.status === 'pass' || c.status === 'warn').length
        const failed = checks.filter(c => c.status === 'fail').length
        const na = checks.filter(c => c.status === 'na').length
        out.push({
          key: `${m.targetId}:${m.model}:${rep}`,
          targetId: m.targetId, targetName: m.targetName, model: m.model, protocol: m.protocol,
          source: m.source, repetition: rep, totalReps: reps,
          verdict: m.verdict, confidence: m.confidence,
          passed, failed, na, durationMs: Math.round(m.durationMs / reps),
          checks, error: m.error, modelReport: m,
        })
      }
      continue
    }
    out.push({
      key: `${m.targetId}:${m.model}:1`,
      targetId: m.targetId, targetName: m.targetName, model: m.model, protocol: m.protocol,
      source: m.source, repetition: 1, totalReps: 1,
      verdict: m.verdict, confidence: m.confidence,
      passed: m.passed, failed: m.failed, na: m.na, durationMs: m.durationMs,
      checks: m.checks || [], error: m.error, modelReport: m,
    })
  }
  return out
}

function normalizeGroup(name?: string) {
  const g = (name || '').trim()
  if (g === '外部证明（MCP / 证明页）' || g === '外部证明') return '工具调用情况'
  return g || '其他'
}

function groupChecks(checks: AuthenticityCheck[]) {
  const map = new Map<string, AuthenticityCheck[]>()
  for (const c of checks) {
    const g = normalizeGroup(c.groupName)
    const arr = map.get(g) || []
    arr.push(c)
    map.set(g, arr)
  }
  const ordered: { name: string; checks: AuthenticityCheck[] }[] = []
  for (const g of groupOrder) {
    if (map.has(g)) {
      ordered.push({ name: g, checks: map.get(g)! })
      map.delete(g)
    }
  }
  for (const [name, list] of map) ordered.push({ name, checks: list })
  return ordered
}

const signatureStepDefs = [
  {
    key: 'probe',
    fallbackName: '步骤 1：第 1 轮工具调用',
    fallbackIntent: '向模型发起带 check_flight 工具声明的请求，尽量强制其产生工具调用并进入签名流程',
  },
  {
    key: 'extract',
    fallbackName: '步骤 2：提取并校验签名',
    fallbackIntent: '从工具调用或推理块中提取签名，检查签名是否存在、载体是否正确、格式是否合理',
  },
  {
    key: 'replay',
    fallbackName: '步骤 3：真实签名回放',
    fallbackIntent: '原样回放真实签名与工具结果，确认真实上游接受签名并实际使用工具结果',
  },
  {
    key: 'tamper',
    fallbackName: '步骤 4：伪造签名回放',
    fallbackIntent: '保持签名长度与字符集但篡改内容后回放，确认真实上游会拒绝伪造签名',
  },
]

const sigStepStatusLabel: Record<string, string> = {
  pass: '通过', warn: '警告', fail: '失败', blocked: '未执行', na: 'N/A',
}
const sigStepStatusColor: Record<string, string> = {
  pass: 'green', warn: 'gold', fail: 'red', blocked: 'orange', na: 'default',
}

// 兼容旧报告：旧数据没有 step 字段时按 SG 编号推断所属步骤。
function signatureStepKey(check: AuthenticityCheck): string {
  if (check.step) return check.step
  if (check.id === 'SG1' || check.id === 'SG2') return 'probe'
  if (check.id === 'SG3' || check.id === 'SG3b') return 'extract'
  if (check.id === 'SG4' || check.id === 'SG5') return 'replay'
  if (check.id === 'SG6' || check.id === 'SG7') return 'tamper'
  return 'other'
}

function isSignatureGroup(name: string, checks: AuthenticityCheck[]) {
  return name === '思维签名真实性' || checks.some(c => !!c.step)
}

interface SignatureStep {
  key: string
  name: string
  intent: string
  checks: AuthenticityCheck[]
}

function buildSignatureSteps(checks: AuthenticityCheck[]): SignatureStep[] {
  const steps: SignatureStep[] = []
  for (const def of signatureStepDefs) {
    const list = checks.filter(c => signatureStepKey(c) === def.key)
    if (!list.length) continue
    const withMeta = list.find(c => c.stepName)
    steps.push({
      key: def.key,
      name: withMeta?.stepName || def.fallbackName,
      intent: withMeta?.stepIntent || def.fallbackIntent,
      checks: list,
    })
  }
  const others = checks.filter(c => signatureStepKey(c) === 'other')
  if (others.length) {
    steps.push({ key: 'other', name: '其他检查', intent: '', checks: others })
  }
  return steps
}

function signatureStepStatus(checks: AuthenticityCheck[]): string {
  if (!checks.length) return 'na'
  if (checks.some(c => c.status === 'fail')) return 'fail'
  if (checks.some(c => c.blockedBy)) return 'blocked'
  if (checks.some(c => c.status === 'warn')) return 'warn'
  if (checks.some(c => c.status === 'pass')) return 'pass'
  return 'na'
}

function signatureGroupStatus(checks: AuthenticityCheck[]): { label: string; color: string; hint?: string } {
  const steps = buildSignatureSteps(checks)
  const tamperStep = steps.find(s => s.key === 'tamper')
  const tamperStatus = tamperStep ? signatureStepStatus(tamperStep.checks) : 'na'
  if (tamperStatus === 'fail') {
    const failed = tamperStep?.checks.find(c => c.status === 'fail')
    return { label: '校验失败', color: 'red', hint: failed?.reason || failed?.evidence }
  }
  const hasReal = checks.some(c => c.status === 'pass' || c.status === 'fail' || c.status === 'warn')
  if (!hasReal) {
    return { label: 'N/A', color: 'default', hint: '上游不支持或未执行签名校验' }
  }
  const blocked = checks.find(c => c.blockedBy)
  if (blocked) {
    return { label: '未完成', color: 'orange', hint: blocked.reason || blocked.evidence }
  }
  const failed = checks.find(c => c.status === 'fail')
  if (failed) {
    // 篡改签名已被上游拒绝说明签名校验本身有效；仅回放未采用工具结果时标为警告。
    if (tamperStatus === 'pass') {
      return { label: '警告', color: 'gold', hint: failed.reason || failed.evidence }
    }
    return { label: '未通过', color: 'red', hint: failed.reason || failed.evidence }
  }
  const warn = checks.find(c => c.status === 'warn')
  if (warn) {
    return { label: '警告', color: 'gold', hint: warn.reason || warn.evidence }
  }
  if (checks.some(c => c.status === 'pass')) {
    return { label: '通过', color: 'green' }
  }
  return { label: 'N/A', color: 'default' }
}

function CheckRow({
  check, runId, targetId, model, onOpen, onTemplate,
}: {
  check: AuthenticityCheck
  runId: string
  targetId?: string
  model: string
  onOpen?: (c: AuthenticityCheck) => void
  onTemplate?: (c: AuthenticityCheck) => void
}) {
  const canTemplate = check.id.startsWith('P5-') || (check.caseId || '').startsWith('fp.')
  const [expanded, setExpanded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [detail, setDetail] = useState<{ items?: any[]; error?: string } | null>(null)
  const [activeItemId, setActiveItemId] = useState<number | undefined>(undefined)
  const [detailDrawerId, setDetailDrawerId] = useState<number | undefined>(undefined)
  const [detailDrawerOpen, setDetailDrawerOpen] = useState(false)
  const [previewOpen, setPreviewOpen] = useState(false)
  const [previewItems, setPreviewItems] = useState<any[]>([])
  const [previewLoading, setPreviewLoading] = useState(false)
  const [streamOpen, setStreamOpen] = useState(false)
  const [streamItems, setStreamItems] = useState<any[]>([])
  const [streamLoading, setStreamLoading] = useState(false)
  const [streamItemId, setStreamItemId] = useState<number | undefined>(undefined)
  const [streamDrawerOpen, setStreamDrawerOpen] = useState(false)

  // 找回产生该检查证据的全部关联请求（含多次探针、重试与回退），列表接口
  // 不返回请求/响应体，因此先定位 id，再并发读取每条完整详情。
  const fetchItems = async () => {
    const hits = await findCheckItems(runId, targetId, model, check)
    if (!hits.length) return []
    const details = await Promise.all(hits.map(async hit => {
      try {
        const d = await api.item(runId, hit.id)
        return d.item
      } catch {
        return null
      }
    }))
    return details.filter(Boolean)
  }

  const load = async () => {
    setLoading(true)
    try {
      const items = await fetchItems()
      setDetail(items.length ? { items } : { error: '未找到对应请求正文（可能已被保留策略清理）' })
      setActiveItemId(items[0]?.id)
    } catch (e: any) {
      setDetail({ error: e?.message || '读取请求正文失败' })
    } finally {
      setLoading(false)
    }
  }

  // 智力测试每个场景各存一条 item；预览时按场景顺序取回全部结果并排展示。
  const fetchIntelItems = async () => {
    const res = await api.items(runId, { targetId, model, category: 'intelligence', limit: 100 })
    const list = (res.items || []).filter((it: any) =>
      (!targetId || it.targetId === targetId) &&
      (!check.repetition || it.repetition === check.repetition))
    const details = await Promise.all(list.map(async (it: any) => (await api.item(runId, it.id)).item))
    details.sort((a: any, b: any) => {
      const ai = Number(a.meta?.intelIndex || 0)
      const bi = Number(b.meta?.intelIndex || 0)
      if (ai !== bi) return ai - bi
      return (a.startedAt || 0) - (b.startedAt || 0)
    })
    return details
  }

  const openStreamPreview = async () => {
    setStreamLoading(true)
    try {
      const res = await api.items(runId, { targetId, model, category: 'stream', limit: 200 })
      const list = (res.items || []).filter((it: any) =>
        (!targetId || it.targetId === targetId) &&
        (!model || it.model === model) &&
        (!check.repetition || it.repetition === check.repetition))
      list.sort((a: any, b: any) => {
        const ai = Number(a.meta?.streamIndex || 0)
        const bi = Number(b.meta?.streamIndex || 0)
        if (ai !== bi) return ai - bi
        return (a.startedAt || 0) - (b.startedAt || 0)
      })
      if (!list.length) {
        message.warning('没有可展示的流式检测结果')
        return
      }
      setStreamItems(list)
      setStreamOpen(true)
    } catch (e: any) {
      message.error(e?.message || '读取流式检测结果失败')
    } finally {
      setStreamLoading(false)
    }
  }

  // 结果直接渲染在沙箱 iframe 里；sandbox 为空字符串表示禁用脚本、表单、
  // 顶层跳转，只用于展示 SVG/CSS 动画。
  const openPreview = async () => {
    setPreviewLoading(true)
    try {
      const items = await fetchIntelItems()
      if (!items.length) {
        message.warning('没有可预览的智力测试结果')
        return
      }
      setPreviewItems(items)
      setPreviewOpen(true)
    } catch (e: any) {
      message.error(e?.message || '读取预览失败')
    } finally {
      setPreviewLoading(false)
    }
  }

  const toggle = () => {
    const next = !expanded
    setExpanded(next)
    if (next && !detail && !loading) load()
  }

  const blocked = !!check.blockedBy
  const detailItems = detail?.items || []
  const activeItem = detailItems.find(it => it.id === activeItemId) || detailItems[0]
  const pickerModels = Array.from(new Set(detailItems.map(it => it.model).filter(Boolean))) as string[]
  const renderPickerButton = (it: any, idx: number) => (
    <Button
      key={it.id || idx}
      size="small"
      type={it.id === activeItem?.id ? 'primary' : 'default'}
      onClick={() => setActiveItemId(it.id)}
      title={`${it.model || ''} · ${it.caseName || it.caseId || '请求'} · HTTP ${it.status || '-'}${it.latencyMs ? ` · ${Math.round(it.latencyMs)} ms` : ''}`}
    >
      #{idx + 1} {it.caseName || it.caseId || '请求'} · HTTP {it.status || '-'}
      {it.meta?.attemptIndex ? ` · 第 ${it.meta.attemptIndex}/${it.meta.attemptTotal} 次` : ''}
    </Button>
  )
  return (
    <div className={`auth-check-item is-${check.status}`}>
      <div className={`auth-check-row is-${check.status}${blocked ? ' is-blocked' : ''}`}>
        <Tag color={blocked ? 'orange' : (statusColor[check.status] || 'default')} style={{ marginTop: 1 }}>
          {blocked ? '未执行' : (statusLabel[check.status] || check.status)}
        </Tag>
        <div className="auth-check-main">
          <div className="auth-check-name">{check.name}</div>
          <div className="auth-check-meta">
            <span>ID {check.id}</span>
            <span>证据 {weightLabel[check.weight] || check.weight}</span>
            {!!check.repetition && <span>第 {check.repetition} 次</span>}
            {!!check.durationMs && <span>{check.group === 'stream' ? `${(check.durationMs / 1000).toFixed(2)} s` : `${check.durationMs} ms`}</span>}
            {blocked && <span className="sig-blocked-meta">被 {check.blockedBy} 阻塞，未执行</span>}
          </div>
          {check.reason && <EvidenceText text={check.reason} className="auth-check-reason" plain />}
          {check.evidence && check.evidence !== check.reason && (
            <EvidenceText text={checkEvidenceText(check)} className="auth-check-evidence" tone={check.status} />
          )}
        </div>
        <div className="auth-check-actions">
          {(check.id === 'IT1' || check.id === 'IT2') && (
            <Button size="small" type="link" icon={<EyeOutlined />} loading={previewLoading} onClick={openPreview}>
              查看结果
            </Button>
          )}
          {check.group === 'stream' && (
            <Button size="small" type="link" icon={<EyeOutlined />} loading={streamLoading} onClick={openStreamPreview}>
              流式明细
            </Button>
          )}
          {(check.caseId || check.id) && check.group !== 'stream' && (
            <Button size="small" type="link" icon={<CodeOutlined />} onClick={toggle}>
              {expanded ? '收起' : '请求/响应'}
            </Button>
          )}
          {canTemplate && onTemplate && (
            <Tooltip title="用这条请求/响应生成模板草稿；审核并发布后才会生效">
              <Button size="small" type="link" icon={<FileAddOutlined />} onClick={() => onTemplate(check)}>用例</Button>
            </Tooltip>
          )}
        </div>
      </div>
      {expanded && (
        <div className="auth-check-expanded">
          {loading ? (
            <div style={{ padding: 8 }}><Spin size="small" /> <span className="muted">读取请求/响应…</span></div>
          ) : detail?.error ? (
            <Alert type="warning" showIcon message={detail.error} />
          ) : activeItem ? (
            <>
              {detailItems.length > 1 && (
                pickerModels.length > 1 ? (
                  <div>
                    {pickerModels.map(modelName => (
                      <div className="auth-item-group" key={modelName}>
                        <div className="auth-item-group-title">{modelName}</div>
                        <div className="auth-item-picker">
                          {detailItems.map((it, idx) => it.model === modelName ? renderPickerButton(it, idx) : null)}
                        </div>
                      </div>
                    ))}
                  </div>
                ) : (
                  <div className="auth-item-picker">
                    {detailItems.map((it, idx) => renderPickerButton(it, idx))}
                  </div>
                )
              )}
              <Descriptions size="small" column={3} style={{ marginBottom: 8 }}>
                <Descriptions.Item label="步骤">{check.stepName || '-'}</Descriptions.Item>
                <Descriptions.Item label="检查项">{check.id} · {check.name}</Descriptions.Item>
                <Descriptions.Item label="检查结果">
                  <Tag color={blocked ? 'orange' : (statusColor[check.status] || 'default')}>
                    {blocked ? `未执行（被 ${check.blockedBy} 阻塞）` : (statusLabel[check.status] || check.status)}
                  </Tag>
                </Descriptions.Item>
                <Descriptions.Item label="用例">{activeItem.caseName || check.caseId}</Descriptions.Item>
                <Descriptions.Item label="HTTP / 状态">{activeItem.status || '-'}</Descriptions.Item>
                <Descriptions.Item label="请求 ID"><span className="small-mono">{activeItem.requestId || '-'}</span></Descriptions.Item>
                {activeItem.meta?.attempt && (
                  <Descriptions.Item label="尝试">
                    第 {activeItem.meta.attemptIndex}/{activeItem.meta.attemptTotal} 次请求（非最终采用的检查结果）
                  </Descriptions.Item>
                )}
                {check.reason && (
                  <Descriptions.Item label="说明" span={3}>
                    <EvidenceText text={check.reason} plain />
                  </Descriptions.Item>
                )}
              </Descriptions>
              <Tabs
                size="small"
                items={[
                  {
                    key: 'req', label: '请求体',
                    children: activeItem.requestJson
                      ? <JsonBlock value={activeItem.requestJson} maxHeight={240} />
                      : <Alert type="info" showIcon message="该次请求没有保存请求体" />,
                  },
                  {
                    key: 'resp', label: '响应体',
                    children: activeItem.responseJson
                      ? <JsonBlock value={activeItem.responseJson} maxHeight={300} />
                      : <Alert type="info" showIcon message="该次请求没有保存响应体" />,
                  },
                  {
                    key: 'headers', label: '响应头',
                    children: Object.keys(activeItem.meta?.responseHeaders || {}).length
                      ? <JsonBlock value={activeItem.meta.responseHeaders} maxHeight={240} />
                      : <Alert type="info" showIcon message="该次请求没有保存响应头（旧数据或请求失败）" />,
                  },
                  ...(activeItem.meta?.intelHtml ? [{
                    key: 'intel', label: '本场景预览',
                    children: (
                      <>
                        <iframe
                          title="SVG 动画预览"
                          sandbox=""
                          srcDoc={String(activeItem.meta.intelHtml)}
                          style={{ width: '100%', height: 420, border: '1px solid #e5e6eb', borderRadius: 8, background: '#fff' }}
                        />
                        <div style={{ marginTop: 8 }}>
                          <IntelDownloadButtons
                            html={String(activeItem.meta.intelHtml)}
                            name={`智力测试-${activeItem.model}-${activeItem.meta?.intelSubject || '场景'}-${activeItem.meta?.intelIndex || 1}`}
                            runId={runId}
                            itemId={activeItem.id}
                          />
                        </div>
                      </>
                    ),
                  }] : []),
                  ...(activeItem.meta?.intelMode === 'math' ? [{
                    key: 'math', label: '数学判定',
                    children: (
                      <IntelMathResult
                        meta={activeItem.meta}
                        output={activeItem.outputText || activeItem.outputPreview || activeItem.meta?.intelError || ''}
                      />
                    ),
                  }] : []),
                ]}
              />
              {activeItem.id && (
                <Button
                  size="small"
                  type="link"
                  icon={<EyeOutlined />}
                  onClick={() => {
                    setDetailDrawerId(activeItem.id)
                    setDetailDrawerOpen(true)
                  }}
                >
                  打开完整详情
                </Button>
              )}
            </>
          ) : (
            <p className="muted" style={{ margin: 0 }}>暂无关联的请求/响应</p>
          )}
        </div>
      )}
      <Modal
        open={previewOpen}
        onCancel={() => setPreviewOpen(false)}
        footer={null}
        width={1220}
        title={`智力测试结果（${previewItems.length} 项）`}
        styles={{ body: { maxHeight: '72vh', overflowY: 'auto' } }}
        destroyOnClose
      >
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(320px, 1fr))', gap: 12 }}>
          {previewItems.map((item, i) => <IntelPreviewCard key={item.id || i} item={item} index={i} runId={runId} />)}
        </div>
      </Modal>
      <Modal
        open={streamOpen}
        onCancel={() => setStreamOpen(false)}
        footer={null}
        width={1220}
        title={`流式响应检测结果（${streamItems.length} 项）`}
        styles={{ body: { maxHeight: '72vh', overflowY: 'auto' } }}
        destroyOnClose
      >
        <StreamPreviewSummary items={streamItems} />
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 12 }}>
          {streamItems.map((item, i) => (
            <StreamPreviewCard
              key={item.id || i}
              item={item}
              index={i}
              onDetail={() => {
                setStreamItemId(item.id)
                setStreamDrawerOpen(true)
              }}
            />
          ))}
        </div>
      </Modal>
      <ItemDrawer
        runId={runId}
        itemId={detailDrawerId}
        open={detailDrawerOpen}
        onClose={() => setDetailDrawerOpen(false)}
      />
      <ItemDrawer
        runId={runId}
        itemId={streamItemId}
        open={streamDrawerOpen}
        onClose={() => setStreamDrawerOpen(false)}
      />
    </div>
  )
}

function CheckGroupBlock({
  group, runId, targetId, model, onOpen, onTemplate,
}: {
  group: { name: string; checks: AuthenticityCheck[] }
  runId: string
  targetId?: string
  model: string
  onOpen?: (c: AuthenticityCheck) => void
  onTemplate?: (c: AuthenticityCheck) => void
}) {
  const signature = isSignatureGroup(group.name, group.checks)
  const sigStatus = signature ? signatureGroupStatus(group.checks) : null
  const steps = signature ? buildSignatureSteps(group.checks) : []
  return (
    <div className="auth-check-group">
      <div className="auth-check-group-title">
        <span>{group.name}</span>
        {sigStatus && <Tag color={sigStatus.color} style={{ marginInlineEnd: 0 }}>{sigStatus.label}</Tag>}
        <span className="count">{group.checks.length} 项</span>
      </div>
      {sigStatus?.hint && (
        <div className="sig-group-reason">
          <EvidenceText text={sigStatus.hint} plain />
        </div>
      )}
      {signature ? (
        <div className="sig-steps">
          {steps.map(step => {
            const st = signatureStepStatus(step.checks)
            const blockedCheck = st === 'blocked' ? step.checks.find(c => c.blockedBy) : undefined
            const blockedReason = blockedCheck?.reason || blockedCheck?.evidence || ''
            return (
              <div className={`sig-step is-${st}`} key={step.key}>
                <div className="sig-step-head">
                  <div className="sig-step-title">
                    <Tag color={sigStepStatusColor[st] || 'default'} style={{ marginInlineEnd: 0 }}>
                      {sigStepStatusLabel[st] || st}
                    </Tag>
                    <b>{step.name}</b>
                    <span className="sig-step-count">{step.checks.length} 项检查</span>
                  </div>
                  {step.intent && <div className="sig-step-intent">{step.intent}</div>}
                  {st === 'blocked' && blockedReason && (
                    <div className="sig-step-blocked">
                      未执行原因：<EvidenceText text={blockedReason} plain />
                    </div>
                  )}
                </div>
                <div className="sig-step-body">
                  {step.checks.map((c, i) => (
                    <CheckRow
                      key={c.id + c.name + (c.repetition || 0) + i}
                      check={c}
                      runId={runId}
                      targetId={targetId}
                      model={model}
                      onOpen={onOpen}
                      onTemplate={onTemplate}
                    />
                  ))}
                </div>
              </div>
            )
          })}
        </div>
      ) : (
        group.checks.map((c, i) => (
          <CheckRow
            key={c.id + c.name + (c.repetition || 0) + i}
            check={c}
            runId={runId}
            targetId={targetId}
            model={model}
            onOpen={onOpen}
            onTemplate={onTemplate}
          />
        ))
      )}
    </div>
  )
}

// 单个场景的对照卡片：SVG 动画或数学判定结果，下方是请求时间与提示词。
function IntelPreviewCard({ item, index, runId }: { item: any; index: number; runId: string }) {
  const meta = item.meta || {}
  const isMath = meta.intelMode === 'math'
  const html = meta.intelHtml ? String(meta.intelHtml) : ''
  const subject = meta.intelSubject || item.caseName || `场景 ${index + 1}`
  const prompt = meta.intelPrompt || subject
  const total = Number(meta.intelTotal || 0)
  const sceneIndex = Number(meta.intelIndex || index + 1)
  const statusTag = isMath
    ? <Tag color={meta.intelCorrect ? 'green' : 'red'}>{meta.intelCorrect ? '答对' : meta.intelError ? '请求失败' : '答错'}</Tag>
    : <Tag color={item.ok ? 'green' : 'red'}>{item.ok ? '生成成功' : '生成失败'}</Tag>
  return (
    <div style={{ border: '1px solid #e5e6eb', borderRadius: 10, padding: 10, background: '#fff', minWidth: 0 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, marginBottom: 6 }}>
        <b style={{ fontSize: 13, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {total ? `${sceneIndex}/${total} · ` : ''}{isMath ? '数学 · ' : 'SVG · '}{subject}
        </b>
        {statusTag}
      </div>
      {isMath ? (
        <IntelMathResult
          meta={meta}
          output={item.outputText || item.outputPreview || meta.intelError || ''}
        />
      ) : html ? (
        <iframe
          title={`SVG 动画预览 ${sceneIndex}`}
          sandbox=""
          srcDoc={html}
          style={{ width: '100%', height: 320, border: '1px solid #e5e6eb', borderRadius: 8, background: '#fff', display: 'block' }}
        />
      ) : (
        <Alert
          type={item.ok ? 'info' : 'error'}
          showIcon
          message={item.ok ? '没有可预览的 HTML/SVG' : '生成失败'}
          description={meta.intelError || item.errorMessage || ''}
        />
      )}
      <div className="muted" style={{ marginTop: 8, fontSize: 12, display: 'flex', flexWrap: 'wrap', gap: '4px 12px' }}>
        <span>请求时间 {fmtTime(meta.intelStartedAt || item.startedAt)}</span>
        <span>耗时 {fmtMs(item.latencyMs)}</span>
        {!!meta.intelBytes && <span>{fmtBytes(meta.intelBytes)}</span>}
      </div>
      <div
        className="small-mono"
        style={{
          marginTop: 6, padding: '6px 8px', borderRadius: 6, background: '#f7f8fa',
          color: '#4e5969', fontSize: 12, lineHeight: 1.5, maxHeight: 110, overflow: 'auto', whiteSpace: 'pre-wrap',
        }}
      >
        {prompt}
      </div>
      {html && (
        <div style={{ marginTop: 8 }}>
          <IntelDownloadButtons
            html={html}
            name={`智力测试-${item.model}-${subject}-场景${sceneIndex}`}
            runId={runId}
            itemId={item.id}
          />
        </div>
      )}
    </div>
  )
}

function streamItemStatus(item: any): string {
  return String(item?.verdict || item?.meta?.checkStatus || '')
}

function streamStatusLabel(status: string): string {
  switch (status) {
  case 'pass': return '正常'
  case 'warn': return '警告'
  case 'fail': return '失败'
  case 'na': return 'N/A'
  default: return status || '-'
  }
}

function sampleTimeline(times: number[], max = 160): number[] {
  if (times.length <= max) return times
  const out: number[] = []
  for (let i = 0; i < max; i++) {
    out.push(times[Math.round((i * (times.length - 1)) / (max - 1))])
  }
  return out
}

function StreamTimeline({ metrics, timeline }: { metrics: Record<string, any>; timeline: number[] }) {
  const rawTotalMs = Math.max(0, Number(metrics.totalMs || 0))
  const totalMs = Math.max(rawTotalMs, 1)
  let times = timeline.map(Number).filter(t => Number.isFinite(t) && t >= 0).sort((a, b) => a - b)
  if (!times.length) {
    const first = Number(metrics.ttftMs || 0)
    const last = Number(metrics.lastContentMs || first || 0)
    if (first > 0) times = first === last ? [first] : [first, last]
  }
  const sampled = sampleTimeline(times)
  const first = times.length ? times[0] : 0
  const last = times.length ? times[times.length - 1] : 0
  const leftPct = Math.max(0, Math.min(100, (first / totalMs) * 100))
  const spanPct = Math.max(0, Math.min(100 - leftPct, ((last - first) / totalMs) * 100))
  return (
    <div style={{ marginTop: 8 }}>
      <div style={{ position: 'relative', height: 30, borderRadius: 6, background: '#f2f4f7', overflow: 'hidden' }}>
        {times.length > 0 && (
          <div
            style={{
              position: 'absolute', left: `${leftPct}%`, width: `${Math.max(spanPct, 0.8)}%`,
              top: 0, bottom: 0, background: 'rgba(22,119,255,0.12)',
            }}
          />
        )}
        {sampled.map((t, i) => (
          <div
            key={i}
            title={formatStreamSeconds(t)}
            style={{
              position: 'absolute', left: `${Math.min(99.5, Math.max(0, (t / totalMs) * 100))}%`,
              top: 5, bottom: 5, width: 1.5, background: '#1677ff', opacity: 0.6,
            }}
          />
        ))}
      </div>
      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, marginTop: 4, fontSize: 11, color: '#86909c' }}>
        <span>0s</span>
        <span>TTFT {times.length ? formatStreamSeconds(first) : '-'}</span>
        <span>首末跨度 {times.length ? formatStreamSeconds(last - first) : '-'}</span>
        <span>总耗时 {formatStreamSeconds(rawTotalMs)}</span>
      </div>
    </div>
  )
}

function StreamPreviewSummary({ items }: { items: any[] }) {
  const counts: Record<string, number> = {}
  for (const it of items) {
    const s = streamItemStatus(it)
    counts[s] = (counts[s] || 0) + 1
  }
  return (
    <Space wrap style={{ marginBottom: 10 }}>
      <Tag>共 {items.length} 次</Tag>
      {!!counts.pass && <Tag color="green">正常 {counts.pass}</Tag>}
      {!!counts.warn && <Tag color="gold">警告 {counts.warn}</Tag>}
      {!!counts.fail && <Tag color="red">失败 {counts.fail}</Tag>}
      {!!counts.na && <Tag>N/A {counts.na}</Tag>}
      <span className="muted" style={{ fontSize: 12 }}>点击卡片「请求/响应」查看完整 SSE 原始内容</span>
    </Space>
  )
}

function StreamPreviewCard({ item, index, onDetail }: { item: any; index: number; onDetail: () => void }) {
  const meta = item.meta || {}
  const metrics = meta.streamMetrics || {}
  const status = streamItemStatus(item)
  const total = Number(meta.streamTotal || 0)
  const current = Number(meta.streamIndex || index + 1)
  const timeline = Array.isArray(meta.streamTimelineMs) ? meta.streamTimelineMs : []
  const checks = Array.isArray(item.checks) ? item.checks : []
  const problemChecks = checks.filter((c: any) => c.status === 'fail' || c.status === 'warn')
  const naChecks = checks.filter((c: any) => c.status === 'na')
  const noteSource = problemChecks.length ? problemChecks : naChecks
  const note = noteSource.length
    ? noteSource.map((c: any) => `${c.check?.value || c.check?.description || ''} ${c.evidence || ''}`).join('；')
    : (checks.find((c: any) => c.check?.value === 'SF4')?.evidence || '')
  const isProblem = problemChecks.length > 0
  const metricCell = (label: string, value: ReactNode) => (
    <div>
      <div className="muted" style={{ fontSize: 11 }}>{label}</div>
      <div style={{ fontSize: 13, fontWeight: 600 }}>{value}</div>
    </div>
  )
  const sec = (v: any) => Number.isFinite(Number(v)) ? formatStreamSeconds(Number(v)) : '-'
  return (
    <div style={{ border: '1px solid #e5e6eb', borderRadius: 10, padding: 10, background: '#fff', minWidth: 0 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, marginBottom: 4 }}>
        <b style={{ fontSize: 13, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {total ? `${current}/${total} · ` : ''}{item.model}
        </b>
        <Tag color={statusColor[status] || 'default'} style={{ marginInlineEnd: 0 }}>
          {streamStatusLabel(status)}
        </Tag>
      </div>
      <div className="muted" style={{ fontSize: 11 }}>
        HTTP {metrics.httpStatus ?? item.status ?? '-'} · finish={metrics.finishReason || item.finishReason || '-'}
        {metrics.upstreamModel ? ` · model=${metrics.upstreamModel}` : ''}
      </div>
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, minmax(0, 1fr))', gap: '8px 10px', marginTop: 8 }}>
        {metricCell('TTFT', sec(metrics.ttftMs))}
        {metricCell('总耗时', sec(metrics.totalMs))}
        {metricCell('首末跨度', sec(metrics.spanMs))}
        {metricCell('内容块', metrics.contentChunks ?? '-')}
        {metricCell('字符数', metrics.contentRunes ?? '-')}
        {metricCell('到达批次', metrics.bursts ?? '-')}
        {metricCell('最大间隔', sec(metrics.maxGapMs))}
        {metricCell('窗口', sec(metrics.burstWindowMs))}
        {metricCell('事件数', metrics.eventCount ?? '-')}
      </div>
      <StreamTimeline metrics={metrics} timeline={timeline} />
      {note && (
        <div style={{ marginTop: 8, maxHeight: 180, overflow: 'auto' }}>
          <EvidenceText text={convertStreamEvidenceText(note)} tone={isProblem ? 'fail' : undefined} />
        </div>
      )}
      {!!meta.streamPrompt && (
        <div
          className="small-mono"
          style={{
            marginTop: 6, padding: '6px 8px', borderRadius: 6, background: '#f7f8fa',
            color: '#4e5969', fontSize: 12, lineHeight: 1.5, maxHeight: 66, overflow: 'auto', whiteSpace: 'pre-wrap',
          }}
        >
          {String(meta.streamPrompt)}
        </div>
      )}
      <div style={{ marginTop: 6, display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
        <span className="muted" style={{ fontSize: 11 }}>请求时间 {fmtTime(item.startedAt)} · 耗时 {formatStreamSeconds(Number(item.latencyMs || 0))}</span>
        <Button size="small" type="link" icon={<CodeOutlined />} onClick={onDetail}>请求/响应</Button>
      </div>
    </div>
  )
}

function buildTemplateSpec(item: any): string {
  const spec: any = {}
  if (item?.status) spec.status = item.status
  try {
    const body = JSON.parse(item?.responseJson || '{}')
    const err = body?.error
    if (err && typeof err === 'object') {
      const paths: any[] = []
      for (const key of ['code', 'status', 'type', 'param']) {
        if (err[key] !== undefined && err[key] !== '') {
          paths.push({ path: `error.${key}`, equals: String(err[key]) })
        }
      }
      if (paths.length) spec.jsonPaths = paths
      if (typeof err.message === 'string' && err.message.length > 0 && err.message.length <= 300) {
        spec.contains = [err.message]
      }
    }
  } catch {
    // Status-only template is still useful.
  }
  return JSON.stringify(spec, null, 2)
}

async function findCheckItems(runId: string, targetId: string | undefined, model: string | undefined, check: AuthenticityCheck) {
  // 兼容旧报告中由多个 caseId 拼接的写法（如旧版聚合检查），逐个尝试。
  const candidates = Array.from(new Set(
    (check.caseId || '').split(/[；;]/).map(s => s.trim()).filter(Boolean),
  ))
  const seen = new Map<number, any>()
  const add = (items: any[]) => {
    for (const it of items || []) {
      if (targetId && it.targetId !== targetId) continue
      if (model && it.model !== model) continue
      if (check.repetition && (it.repetition || 1) !== check.repetition) continue
      if (it.id !== undefined && !seen.has(it.id)) seen.set(it.id, it)
    }
  }
  for (const caseId of candidates) {
    const res = await api.items(runId, { targetId, model, caseId, limit: 50 })
    add((res.items || []).filter((it: any) => it.caseId === caseId))
  }
  // 同一检查项可能由多次探针、重试或回退产生多条 item，全部关联出来而不是只取任意一条。
  if (check.id) {
    const res = await api.items(runId, {
      targetId, model, category: check.group, limit: 500,
    })
    const matched = (res.items || []).filter((it: any) => {
      if (candidates.includes(it.caseId)) return true
      if (it.meta?.checkId === check.id) return true
      if (Array.isArray(it.meta?.checkIds) && it.meta.checkIds.includes(check.id)) return true
      if (Array.isArray(it.checks) && it.checks.some((c: any) => c.check?.value === check.id)) return true
      return false
    })
    add(matched)
  }
  return [...seen.values()].sort((a, b) =>
    ((a.index ?? 0) - (b.index ?? 0)) || ((a.id ?? 0) - (b.id ?? 0)))
}

async function findCheckItem(runId: string, targetId: string | undefined, model: string | undefined, check: AuthenticityCheck) {
  const items = await findCheckItems(runId, targetId, model, check)
  return items[0] || null
}

export default function AuthenticityReportView({
  report, runId, live,
}: {
  report?: AuthenticityReport
  runId: string
  live?: Live
}) {
  const [detail, setDetail] = useState<{ itemId?: number; open: boolean }>({ open: false })
  const [expandedKeys, setExpandedKeys] = useState<string[]>([])
  const [tplModal, setTplModal] = useState<any>({ open: false })
  const [tplSaving, setTplSaving] = useState(false)
  const [selectedKeys, setSelectedKeys] = useState<string[]>([])
  const [retesting, setRetesting] = useState(false)
  const navigate = useNavigate()
  const qc = useQueryClient()

  const rows = useMemo(() => report ? buildExecRows(report) : [], [report])

  useEffect(() => {
    setExpandedKeys([])
  }, [report])

  // 切换测试时清空勾选，避免把上一个测试的模型带到重测请求里。
  useEffect(() => {
    setSelectedKeys([])
  }, [runId])

  // 多轮次的行会映射到同一个模型，重测请求按“上游 + 模型”去重。
  const selectedModels = useMemo(() => {
    const keys = new Set(selectedKeys)
    const seen = new Map<string, { targetId: string; model: string }>()
    for (const r of rows) {
      if (!keys.has(r.key)) continue
      const k = `${r.targetId}:${r.model}`
      if (!seen.has(k)) seen.set(k, { targetId: r.targetId, model: r.model })
    }
    return [...seen.values()]
  }, [rows, selectedKeys])

  const retest = async () => {
    if (!selectedModels.length) return
    setRetesting(true)
    try {
      const res = await api.retestRun(runId, selectedModels)
      message.success(`已按原配置启动重测：${res.models} 个模型`)
      qc.invalidateQueries({ queryKey: ['runs'] })
      navigate(`/runs/${res.id}`)
    } catch (e: any) {
      message.error(e?.message || '启动重测失败')
    } finally {
      setRetesting(false)
    }
  }

  const openCheck = async (model: AuthenticityModelReport, check: AuthenticityCheck) => {
    if (!check.caseId) {
      message.info('该检查没有关联的请求正文')
      return
    }
    try {
      const hit = await findCheckItem(runId, model.targetId, model.model, check)
      if (!hit) {
        message.info('未找到对应请求正文（可能已被保留策略清理）')
        return
      }
      setDetail({ itemId: hit.id, open: true })
    } catch (e: any) {
      message.error(e?.message || '读取请求正文失败')
    }
  }

  const openTemplateModal = async (model: AuthenticityModelReport, check: AuthenticityCheck) => {
    const probeId = check.id.startsWith('P5-') ? `usage.${model.protocol}` : (check.caseId || '')
    if (!probeId || (!probeId.startsWith('fp.') && !probeId.startsWith('usage.'))) {
      message.info('该探针暂不支持模板覆盖；目前支持指纹（fp.*）和 usage 规则（usage.*）')
      return
    }
    let item: any = null
    if (check.caseId) {
      try {
        const hit = await findCheckItem(runId, model.targetId, model.model, check)
        if (hit) {
          const d = await api.item(runId, hit.id)
          item = d.item
        }
      } catch {
        // Allow creating a spec-only draft.
      }
    }
    let spec = '{}'
    if (probeId.startsWith('usage.')) {
      spec = JSON.stringify({
        usage: {
          includeReasoningInTotal: model.protocol === 'gemini',
          allowReasoningGtCompletion: model.protocol === 'gemini',
        },
      }, null, 2)
    } else if (item) {
      spec = buildTemplateSpec(item)
    }
    setTplModal({
      open: true, probeId, provider: model.protocol,
      name: check.name, note: '', spec,
      sourceRunId: runId, sourceItemId: item?.id,
      sampleRequest: item?.requestJson, sampleResponse: item?.responseJson,
    })
  }

  const saveTemplate = async () => {
    try {
      JSON.parse(tplModal.spec || '{}')
    } catch (e: any) {
      message.error('Spec 不是合法 JSON: ' + (e?.message || ''))
      return
    }
    setTplSaving(true)
    try {
      await api.createAuthenticityTemplate({
        probeId: tplModal.probeId,
        provider: tplModal.provider,
        name: tplModal.name,
        note: tplModal.note,
        spec: tplModal.spec,
        sourceRunId: tplModal.sourceRunId,
        sourceItemId: tplModal.sourceItemId,
        createdBy: 'ui',
      })
      message.success(<span>已保存为草稿（不会立即生效）。<a onClick={() => navigate('/authenticity/templates')}>去审核发布</a></span>)
      setTplModal({ open: false })
    } catch (e: any) {
      message.error(e?.message || '保存失败')
    } finally {
      setTplSaving(false)
    }
  }

  if (!report) {
    const done = Number(live?.extra?.authenticityDone || 0)
    const total = Number(live?.extra?.authenticityTotal || 0)
    const models = (live?.extra?.authenticityLive || []) as AuthenticityLiveModel[]
    const running = models.filter(m => !m.done).length
    return (
      <div>
        <div className="kpi-grid" style={{ marginBottom: 14 }}>
          <Kpi label="已完成轮次 / 总轮次" value={`${done} / ${total || models.length}`} />
          <Kpi label="进行中" value={running} color={running ? '#0891b2' : undefined} />
          <Kpi label="耗时" value={live ? `${(live.elapsedMs / 1000).toFixed(0)}s` : '-'} />
          <Kpi label="当前模型" value={live?.currentModel || '-'} />
        </div>
        {models.length === 0 ? <EmptyPanel text="真实性检测运行中，等待第一批模型数据…" /> : (
          <ScrollTable
            rowKey={m => `${m.targetId}:${m.model}:${m.repetition}`}
            size="small"
            dataSource={models}
            pagination={false}
            expandable={{
              expandedRowRender: m => (
                <div style={{ padding: '4px 0 10px' }}>
                  {m.error && <Alert type="error" showIcon style={{ marginBottom: 10 }} message="当前错误" description={m.error} />}
                  {groupChecks(m.checks || []).map(g => (
                    <CheckGroupBlock key={g.name} group={g} runId={runId} targetId={m.targetId} model={m.model} />
                  ))}
                </div>
              ),
            }}
            columns={[
              { title: '上游', dataIndex: 'targetName', width: 120, ellipsis: true },
              { title: '模型', dataIndex: 'model', width: 160, ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
              {
                title: '轮次', width: 72,
                render: (_: any, m: AuthenticityLiveModel) => <Tag>第 {m.repetition || 1}/{m.totalRepetitions || 1} 次</Tag>,
              },
              {
                title: '当前环节', dataIndex: 'stage', width: 170,
                render: (v: string, m: AuthenticityLiveModel) => (
                  <Space size={4} wrap>
                    {!m.done && <Tag color="processing">进行中</Tag>}
                    <span>{v || '等待调度'}</span>
                  </Space>
                ),
              },
              {
                title: '通过 / 失败 / N/A', width: 140,
                render: (_: any, m: AuthenticityLiveModel) => {
                  const cs = m.checks || []
                  return <Space size={[2, 2]} wrap>
                    <Tag color="green">{cs.filter(c => c.status === 'pass').length}</Tag>
                    {cs.some(c => c.status === 'fail') && <Tag color="red">失败 {cs.filter(c => c.status === 'fail').length}</Tag>}
                    {cs.some(c => c.status === 'na') && <Tag>N/A {cs.filter(c => c.status === 'na').length}</Tag>}
                  </Space>
                },
              },
              {
                title: '状态', width: 90,
                render: (_: any, m: AuthenticityLiveModel) => m.done
                  ? <Tag color={verdictColor[m.verdict || ''] || 'default'}>{verdictLabel[m.verdict || ''] || m.verdict || '完成'}</Tag>
                  : <Tag color="processing">运行中</Tag>,
              },
              { title: '耗时', dataIndex: 'elapsedMs', width: 68, render: (v: number) => <span>{((v || 0) / 1000).toFixed(1)}s</span> },
              {
                title: '最近失败', width: 210, ellipsis: { showTitle: false },
                render: (_: any, m: AuthenticityLiveModel) => {
                  const failed = (m.checks || []).filter(c => c.status === 'fail')
                  const lastFailed = failed[failed.length - 1]
                  const text = lastFailed ? `${lastFailed.name}: ${checkEvidenceText(lastFailed)}` : ''
                  return (
                    <Tooltip title={text ? <div style={{ maxWidth: 720 }}><EvidenceText text={text} plain /></div> : '-'}>
                      <span className="small-mono" style={{ color: text ? '#dc2626' : undefined }}>{text || '-'}</span>
                    </Tooltip>
                  )
                },
              },
            ]}
          />
        )}
      </div>
    )
  }

  return (
    <div>
      <Space style={{ marginBottom: 10 }} wrap>
        <Button size="small" onClick={() => setExpandedKeys(rows.map(r => r.key))}>展开全部</Button>
        <Button size="small" onClick={() => setExpandedKeys([])}>收起全部</Button>
        {selectedModels.length > 0 && (
          <Popconfirm
            title={`按原配置重测选中的 ${selectedModels.length} 个模型？`}
            description="只保留勾选的模型；检测项、并发、超时和重复次数沿用原测试。"
            okText="开始重测"
            cancelText="取消"
            onConfirm={retest}
          >
            <Button size="small" type="primary" icon={<ReloadOutlined />} loading={retesting}>
              重测选中 ({selectedModels.length})
            </Button>
          </Popconfirm>
        )}
      </Space>

      <ScrollTable
        rowKey="key"
        size="small"
        dataSource={rows}
        pagination={false}
        rowSelection={{
          selectedRowKeys: selectedKeys,
          onChange: keys => setSelectedKeys(keys.map(String)),
        }}
        expandable={{
          expandedRowKeys: expandedKeys,
          onExpandedRowsChange: keys => setExpandedKeys((keys as any[]).map(String)),
          expandedRowRender: row => (
            <div style={{ padding: '6px 0 12px' }}>
              {row.error && <Alert type="error" showIcon style={{ marginBottom: 10 }} message="执行错误" description={row.error} />}
              <Descriptions size="small" column={3} style={{ marginBottom: 8 }}>
                <Descriptions.Item label="来源">
                  <Space size={4} wrap>
                    <span>{row.source?.name || '-'}</span>
                    <span className="muted">{row.source?.confidence || '-'}</span>
                    {row.source?.gateway && <Tag color="gold">经中转</Tag>}
                  </Space>
                  {!!row.source?.evidence?.length && (
                    <div style={{ marginTop: 2 }}>
                      <EvidenceText text={row.source.evidence.join('；')} className="small-mono muted" plain />
                    </div>
                  )}
                  {row.source?.gateway && (
                    <div className="small-mono muted" style={{ marginTop: 2 }}>网关特征：{row.source.gateway}</div>
                  )}
                </Descriptions.Item>
                <Descriptions.Item label="端点" span={2}><span className="small-mono">{row.modelReport.endpoint || '-'}</span></Descriptions.Item>
              </Descriptions>
              {groupChecks(row.checks).map(g => (
                <CheckGroupBlock
                  key={g.name}
                  group={g}
                  runId={runId}
                  targetId={row.targetId}
                  model={row.model}
                  onOpen={cc => openCheck(row.modelReport, cc)}
                  onTemplate={cc => openTemplateModal(row.modelReport, cc)}
                />
              ))}
              {row.checks.length === 0 && <EmptyPanel text="没有检查项" />}
            </div>
          ),
        }}
        columns={[
          { title: '上游', dataIndex: 'targetName', width: 120, ellipsis: true },
          { title: '模型', dataIndex: 'model', width: 160, ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
          {
            title: '轮次', width: 72,
            render: (_: any, r: ExecRow) => <Tag>第 {r.repetition}/{r.totalReps} 次</Tag>,
          },
          {
            title: '来源', width: 180,
            render: (_: any, r: ExecRow) => {
              const detail = [
                ...(r.source?.evidence || []),
                r.source?.gateway ? `网关特征：${r.source.gateway}` : '',
              ].filter(Boolean).join('；')
              return (
                <Tooltip title={detail || '未识别到可用的来源特征'}>
                  <Space size={4} wrap>
                    <Tag color={r.source?.confidence === 'high' ? 'green' : r.source?.confidence === 'medium' ? 'blue' : 'gold'}>
                      {r.source?.name || '未识别'}
                    </Tag>
                    <span className="muted" style={{ fontSize: 12 }}>{r.source?.confidence || 'unknown'}</span>
                    {r.source?.gateway && <Tag color="gold">经中转</Tag>}
                  </Space>
                </Tooltip>
              )
            },
          },
          {
            title: '结论', dataIndex: 'verdict', width: 76,
            render: (v: string) => <Tag color={verdictColor[v] || 'default'}>{verdictLabel[v] || v}</Tag>,
          },
          {
            title: '通过率', width: 110,
            render: (_: any, r: ExecRow) => (
              <Progress
                percent={passRate(r)}
                size="small"
                status={passRate(r) >= 100 ? 'success' : passRate(r) < 60 ? 'exception' : 'normal'}
              />
            ),
          },
          {
            title: '通过 / 失败 / N/A', width: 124,
            render: (_: any, r: ExecRow) => (
              <span><b style={{ color: '#16a34a' }}>{r.passed}</b> / <b style={{ color: r.failed ? '#dc2626' : undefined }}>{r.failed}</b> / {r.na}</span>
            ),
          },
          { title: '耗时', dataIndex: 'durationMs', width: 68, render: (v: number) => <span>{((v || 0) / 1000).toFixed(1)}s</span> },
          {
            title: '失败原因', width: 180, ellipsis: { showTitle: false },
            render: (_: any, r: ExecRow) => {
              const failed = (r.checks || []).filter(c => c.status === 'fail')
              const last = failed[failed.length - 1]
              const text = r.error || (last ? `${last.name}: ${checkEvidenceText(last)}` : '')
              return (
                <Tooltip title={text ? <div style={{ maxWidth: 720 }}><EvidenceText text={text} plain /></div> : '-'}>
                  <span className="small-mono" style={{ color: text ? '#dc2626' : undefined }}>{text || '-'}</span>
                </Tooltip>
              )
            },
          },
        ]}
      />

      <NotesCollapse notes={report.notes} />

      <Modal
        open={!!tplModal.open}
        onCancel={() => setTplModal({ open: false })}
        onOk={saveTemplate}
        okText="保存为草稿"
        cancelText="取消"
        confirmLoading={tplSaving}
        width={900}
        title="用这条请求/响应生成用例模板"
      >
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message="只创建草稿，不会立即生效"
          description="保存后需到「真实性用例」页审核并发布；发布会归档同一 probe/provider 的旧 active 版本。"
        />
        <Descriptions size="small" column={2} bordered style={{ marginBottom: 12 }}>
          <Descriptions.Item label="Probe ID"><span className="small-mono">{tplModal.probeId}</span></Descriptions.Item>
          <Descriptions.Item label="Provider">{tplModal.provider || 'all'}</Descriptions.Item>
          <Descriptions.Item label="名称" span={2}>
            <Input value={tplModal.name} onChange={e => setTplModal((m: any) => ({ ...m, name: e.target.value }))} />
          </Descriptions.Item>
          <Descriptions.Item label="说明" span={2}>
            <Input value={tplModal.note} onChange={e => setTplModal((m: any) => ({ ...m, note: e.target.value }))} placeholder="例如：官方 Gemini 经 New API 改写后的错误信封" />
          </Descriptions.Item>
        </Descriptions>
        <h3>期望 Spec</h3>
        <Input.TextArea
          className="code-input"
          autoSize={{ minRows: 6, maxRows: 16 }}
          value={tplModal.spec}
          onChange={e => setTplModal((m: any) => ({ ...m, spec: e.target.value }))}
        />
        <h3>样本请求</h3>
        {tplModal.sampleRequest ? <JsonBlock value={tplModal.sampleRequest} maxHeight={220} /> : <p className="muted">没有关联请求正文</p>}
        <h3>样本响应</h3>
        {tplModal.sampleResponse ? <JsonBlock value={tplModal.sampleResponse} maxHeight={260} /> : <p className="muted">没有关联响应正文</p>}
      </Modal>

      <ItemDrawer
        runId={runId}
        itemId={detail.itemId}
        open={detail.open}
        onClose={() => setDetail({ open: false })}
      />
    </div>
  )
}
