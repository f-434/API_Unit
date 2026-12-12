import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Button, Col, Form, InputNumber, Input, Row, Select, Space, Spin, Switch, Tag, Tooltip, message,
} from 'antd'
import { CheckOutlined, EditOutlined, PlayCircleOutlined, UndoOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader, SummaryLine } from '../components/common'
import { TargetRowsEditor, tokenizerForCaliber, useTargets, type TargetRow } from '../components/TargetModel'
import type { Prompt, Target } from '../types'
import { fmtInt } from '../format'

type TokenEstimate = { tokens: number; source: string; error?: string }

type AuditTarget = {
  targetId: string
  model: string
  protocol: string
  tokenizer: string
  label?: string
}

// 多模型行追加模型名，保证报告图表与异常列表中的目标可区分；
// 单模型行保持用户填写的标签，未填写时交给后端生成默认“目标 N”。
function expandLabel(label: string | undefined, modelCount: number, model: string): string | undefined {
  const base = (label || '').trim()
  if (modelCount <= 1) return base || undefined
  return base ? `${base} · ${model}` : undefined
}

export default function AuditNew() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [form] = Form.useForm()
  const [submitting, setSubmitting] = useState(false)
  const { data: prompts } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  // 协议与分词器由渠道配置自动映射，审计页不再手选。
  const { data: channels = [] } = useTargets()
  const channelMap = useMemo(() => {
    const map: Record<string, Target> = {}
    for (const c of channels) map[c.id] = c
    return map
  }, [channels])
  const targets = (Form.useWatch('targets', form) || []) as TargetRow[]
  const promptIds = (Form.useWatch('promptIds', form) || []) as string[]
  const reps = Form.useWatch('repetitions', form) || 3

  const [drafts, setDrafts] = useState<Record<string, string>>({})
  // 仅在本次选中期间实际编辑过的提示词才在启动时自动保存；取消勾选后
  // 保留草稿但清除标记，避免重新选中时把遗留编辑悄悄写回提示词库。
  const [touched, setTouched] = useState<Set<string>>(new Set())
  const [editingIds, setEditingIds] = useState<Set<string>>(new Set())
  const [savingId, setSavingId] = useState<string>()
  const [estimates, setEstimates] = useState<Record<string, TokenEstimate>>({})
  const [estimating, setEstimating] = useState(false)

  const promptMap = useMemo(() => {
    const map: Record<string, Prompt> = {}
    for (const p of prompts?.items || []) map[p.id] = p
    return map
  }, [prompts])

  const selectedPrompts = useMemo(
    () => promptIds.map(id => promptMap[id]).filter(Boolean) as Prompt[],
    [promptIds, promptMap],
  )

  // 一个渠道可配置多个模型；这里展开成独立的“渠道 × 模型”目标。
  // 后端与报告仍按单模型目标处理，语义与手工逐行添加完全一致。
  const validTargets = useMemo(() => {
    const out: (TargetRow & { ti: number; model: string; tokenFamily?: string })[] = []
    targets.forEach((t, ti) => {
      if (!t.targetId) return
      const channel = channelMap[t.targetId]
      const protocol = channel?.protocol || 'auto'
      const tokenizer = tokenizerForCaliber(channel?.tokenFamily)
      for (const raw of t.models || []) {
        const model = raw.trim()
        if (model) out.push({ ...t, ti, model, protocol, tokenizer, tokenFamily: channel?.tokenFamily })
      }
    })
    return out
  }, [targets, channelMap])

  // Seed drafts for newly selected prompts while preserving in-progress edits.
  // If the prompt library is still loading we leave the key unset so the
  // content can be seeded once the query resolves.
  useEffect(() => {
    // 保留已取消勾选提示词的草稿，重新选中时不会丢失未保存的编辑。
    setDrafts(prev => {
      const next = { ...prev }
      for (const id of promptIds) {
        if (next[id] === undefined && promptMap[id]) next[id] = promptMap[id].content
      }
      return next
    })
  }, [promptIds.join('|'), prompts])

  useEffect(() => {
    setTouched(prev => {
      const next = new Set<string>()
      for (const id of promptIds) if (prev.has(id)) next.add(id)
      return next
    })
  }, [promptIds.join('|')])

  const estimateSig = useMemo(() => JSON.stringify({
    targets: validTargets.map(t => [t.ti, t.targetId, t.model, t.tokenizer || 'auto', t.tokenFamily || '']),
    prompts: selectedPrompts.map(p => [p.id, drafts[p.id] ?? p.content]),
  }), [validTargets, selectedPrompts, drafts])

  // Count each selected prompt against every configured target. "online"
  // counting is replaced with a local strategy so typing does not hit upstream.
  useEffect(() => {
    let cancelled = false
    const jobs: { key: string; targetId: string; model: string; strategy: string; content: string; promptId: string }[] = []
    for (const t of validTargets) {
      for (const p of selectedPrompts) {
        const content = drafts[p.id] ?? p.content
        if (!content.trim()) continue
        const strategy = t.tokenizer === 'online' ? 'auto' : (t.tokenizer || 'auto')
        // 传入 promptId 后，内容未改动时后端优先返回手工基准（含模型级匹配）。
        jobs.push({ key: `${t.ti}:${t.model}:${p.id}`, targetId: t.targetId, model: t.model, strategy, content, promptId: p.id })
      }
    }
    if (!jobs.length) {
      setEstimates({})
      setEstimating(false)
      return
    }
    setEstimating(true)
    const timer = setTimeout(() => {
      Promise.all(jobs.map(async (j): Promise<[string, TokenEstimate]> => {
        try {
          const r = await api.tokenizerCount({
            model: j.model, strategy: j.strategy, targetId: j.targetId, promptId: j.promptId,
            messages: [{ role: 'user', content: j.content }],
          })
          return [j.key, { tokens: Number(r?.tokens || 0), source: String(r?.source || '') }]
        } catch (e: any) {
          return [j.key, { tokens: 0, source: '', error: e?.message || '估算失败' }]
        }
      })).then(entries => {
        if (!cancelled) {
          setEstimates(Object.fromEntries(entries))
          setEstimating(false)
        }
      })
    }, 350)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [estimateSig])

  const estimate = useMemo(() => {
    const perPrompt = selectedPrompts.map(p => {
      let tokens = 0
      let missing = false
      let errored = 0
      const rows = validTargets.map(t => {
        const e = estimates[`${t.ti}:${t.model}:${p.id}`]
        const failed = !!e?.error
        if (!e) missing = true
        else if (failed) { errored++; missing = true }
        else tokens += e.tokens
        return {
          key: `${t.ti}:${t.model}`,
          label: t.label || `目标 ${t.ti + 1}`,
          model: t.model,
          tokens: failed || !e ? 0 : e.tokens,
          missing: !e || failed,
          error: e?.error,
        }
      })
      return {
        id: p.id, name: p.name, tokens, missing, errored,
        allFailed: validTargets.length > 0 && errored === validTargets.length,
        perTarget: rows,
      }
    })
    return { perPrompt }
  }, [validTargets, selectedPrompts, estimates])

  const planned = useMemo(() => {
    return validTargets.length * promptIds.length * Number(reps || 0)
  }, [validTargets, promptIds, reps])

  const toggleEdit = (id: string) => setEditingIds(prev => {
    const next = new Set(prev)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    return next
  })

  const resetDraft = (p: Prompt) => {
    setDrafts(prev => ({ ...prev, [p.id]: p.content }))
    setTouched(prev => {
      const next = new Set(prev)
      next.delete(p.id)
      return next
    })
  }

  const saveDraft = async (p: Prompt) => {
    const content = drafts[p.id] ?? p.content
    if (!content.trim()) return message.error('提示词内容不能为空')
    setSavingId(p.id)
    try {
      await api.updatePrompt(p.id, { name: p.name, category: p.category, content })
      message.success('已保存到提示词库')
      setTouched(prev => {
        const next = new Set(prev)
        next.delete(p.id)
        return next
      })
      qc.invalidateQueries({ queryKey: ['prompts'] })
    } catch (e: any) {
      message.error(e?.message || '保存失败')
    } finally {
      setSavingId(undefined)
    }
  }

  const submit = async (v: any) => {
    const rows = (v.targets || []) as TargetRow[]
    // 展开为“渠道 × 模型”目标；后端配置结构保持不变。
    const expanded: AuditTarget[] = []
    for (const t of rows) {
      if (!t.targetId) continue
      const channel = channelMap[t.targetId]
      const protocol = channel?.protocol || 'auto'
      const tokenizer = tokenizerForCaliber(channel?.tokenFamily)
      const models = (t.models || []).map(m => m.trim()).filter(Boolean)
      for (const model of models) {
        expanded.push({
          targetId: t.targetId,
          model,
          protocol,
          tokenizer,
          label: expandLabel(t.label, models.length, model),
        })
      }
    }
    if (!expanded.length) return message.error('请至少配置一个有效的对比目标')
    if (!(v.promptIds || []).length) return message.error('请选择至少一个审计提示词')
    const empty = selectedPrompts.find(p => !(drafts[p.id] ?? p.content).trim())
    if (empty) return message.error(`提示词「${empty.name}」内容不能为空`)
    // 取消勾选后重新选中的遗留草稿不会自动保存；此时直接启动会导致
    // 界面内容与后端实际使用的提示词不一致，必须先保存或重置。
    const stale = selectedPrompts.find(p => !touched.has(p.id) && (drafts[p.id] ?? p.content) !== p.content)
    if (stale) return message.error(`提示词「${stale.name}」有未保存的修改，请先保存或重置`)
    // 与后端 Validate 的上限保持一致，避免保存提示词后才发现配置不可用。
    if (expanded.length > 12) return message.error(`展开后共 ${expanded.length} 个模型，超过 12 个目标上限`)
    const reps = Number(v.repetitions) > 0 ? Number(v.repetitions) : 3
    const totalPlanned = expanded.length * (v.promptIds || []).length * reps
    if (totalPlanned > 100000) return message.error(`预计请求 ${totalPlanned} 次，超过 100000 上限`)
    const dirty = selectedPrompts.filter(p => touched.has(p.id) && (drafts[p.id] ?? p.content) !== p.content)
    setSubmitting(true)
    try {
      if (dirty.length) {
        try {
          await Promise.all(dirty.map(p => api.updatePrompt(p.id, {
            name: p.name, category: p.category, content: drafts[p.id] ?? p.content,
          })))
        } catch (e: any) {
          message.error(e?.message || '保存提示词失败')
          setSubmitting(false)
          return
        }
        qc.invalidateQueries({ queryKey: ['prompts'] })
      }
      const config = {
        targets: expanded,
        promptIds: v.promptIds,
        repetitions: v.repetitions,
        maxOutputTokens: v.maxOutputTokens,
        temperature: v.temperature ?? 0,
        stream: !!v.stream,
        concurrency: v.concurrency,
        timeoutMs: Number(v.timeoutSec || 120) * 1000,
        anomalyThresholdPct: v.anomalyThresholdPct,
        baseline: v.baseline,
        checkLocal: !!v.checkLocal,
        retry: {
          maxRetries: v.maxRetries || 0,
          backoffMs: v.backoffMs || 500,
          maxBackoffMs: v.maxBackoffMs || 5000,
          retryOn429: !!v.retryOn429,
          retryOn5xx: !!v.retryOn5xx,
          retryOnNetwork: !!v.retryOnNetwork,
        },
      }
      const res = await api.createRun('token_audit', config)
      message.success('Token 审计已启动')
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
      <PageHeader title="新建 Token 审计" />
      <Form
        form={form}
        layout="vertical"
        onFinish={submit}
        initialValues={{
          targets: [{ targetId: '', model: '', models: [], label: '', tokenizer: 'auto', protocol: 'auto' }],
          promptIds: [], repetitions: 3, maxOutputTokens: 512, temperature: 0, stream: false,
          concurrency: 4, timeoutSec: 120, anomalyThresholdPct: 10, baseline: 'min', checkLocal: true,
          maxRetries: 0, backoffMs: 500, maxBackoffMs: 5000, retryOn429: true, retryOn5xx: true, retryOnNetwork: true,
        }}
      >
        <div className="panel">
          <div className="panel-title">1. 对比目标</div>
          <Form.Item name="targets" rules={[{ required: true }]}>
            <TargetRowsEditor autoFromTarget multiModel />
          </Form.Item>
        </div>

        <div className="panel">
          <div className="panel-title" style={{ justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
            <span>2. 审计提示词</span>
            <Space size={4} wrap style={{ justifyContent: 'flex-end' }}>
              {selectedPrompts.map(p => {
                const est = estimate.perPrompt.find(x => x.id === p.id)
                const tone = !validTargets.length ? 'default' : estimating ? 'default' : est?.allFailed ? 'red' : est?.missing ? 'orange' : 'blue'
                const text = !validTargets.length ? '先选择对比目标'
                  : estimating ? '估算中…'
                    : est?.allFailed ? '估算失败'
                      : `≈ ${fmtInt(est?.tokens || 0)} tok/轮${est?.missing ? '（部分失败）' : ''}`
                const tip = !validTargets.length ? '先选择对比目标' : (
                  <div style={{ lineHeight: 1.7, maxWidth: 420 }}>
                    <div><b>{p.name}</b> ≈ {fmtInt(est?.tokens || 0)} tok/轮</div>
                    {(est?.perTarget || []).map(t => (
                      <div key={t.key}>
                        {t.label}（{t.model}）：{t.error ? `估算失败：${t.error}` : t.missing ? '未估算' : `${fmtInt(t.tokens)} tok`}
                      </div>
                    ))}
                  </div>
                )
                return (
                  <Tooltip key={p.id} title={tip}>
                    <Tag color={tone} style={{ fontWeight: 400, marginInlineEnd: 0 }}>
                      {estimating && <Spin size="small" style={{ marginRight: 6 }} />}
                      {p.name} {text}
                    </Tag>
                  </Tooltip>
                )
              })}
            </Space>
          </div>
          <Form.Item name="promptIds" label="审计提示词" rules={[{ required: true, message: '请选择提示词' }]}>
            <Select mode="multiple" allowClear placeholder="从提示词库选择" options={(prompts?.items || []).map(p => ({ value: p.id, label: `${p.name}（${p.content.length} 字）` }))} />
          </Form.Item>

          {selectedPrompts.length > 0 && (
            <div style={{ marginBottom: 14 }}>
              {selectedPrompts.map(p => {
                const content = drafts[p.id] ?? p.content
                const dirty = content !== p.content
                const editing = editingIds.has(p.id)
                let tokens = 0
                let missing = false
                let errored = 0
                for (const t of validTargets) {
                  const e = estimates[`${t.ti}:${t.model}:${p.id}`]
                  if (!e) { missing = true; continue }
                  if (e.error) { errored++; missing = true; continue }
                  tokens += e.tokens
                }
                const allFailed = validTargets.length > 0 && errored === validTargets.length && !estimating
                const tokenLabel = !validTargets.length
                  ? '先选择对比目标'
                  : estimating ? '估算中…'
                    : allFailed ? '估算失败'
                      : `≈ ${fmtInt(tokens)} tok/轮${missing ? '（部分失败）' : ''}`
                return (
                  <div key={p.id} className="case-card" style={{ marginTop: 0, marginBottom: 8, padding: editing ? 12 : '8px 12px' }}>
                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                      <Space size={6} wrap>
                        <b>{p.name}</b>
                        {p.builtin && <Tag color="blue">内置</Tag>}
                        {dirty && <Tag color="gold">未保存</Tag>}
                        <span className="muted">{content.length} 字</span>
                        <Tag color={allFailed ? 'red' : missing ? 'orange' : 'default'}>{tokenLabel}</Tag>
                      </Space>
                      <Space size={4}>
                        {dirty && <Button size="small" icon={<UndoOutlined />} onClick={() => resetDraft(p)}>重置</Button>}
                        {dirty && <Button size="small" type="primary" icon={<CheckOutlined />} loading={savingId === p.id} onClick={() => saveDraft(p)}>保存</Button>}
                        <Button size="small" type="link" icon={<EditOutlined />} onClick={() => toggleEdit(p.id)}>{editing ? '收起' : '编辑'}</Button>
                      </Space>
                    </div>
                    {editing && (
                      <Input.TextArea
                        style={{ marginTop: 8 }}
                        autoSize={{ minRows: 2, maxRows: 8 }}
                        className="code-input"
                        value={content}
                        onChange={e => {
                          setDrafts(prev => ({ ...prev, [p.id]: e.target.value }))
                          setTouched(prev => new Set(prev).add(p.id))
                        }}
                      />
                    )}
                  </div>
                )
              })}
            </div>
          )}

          <Row gutter={[14, 6]}>
            <Col xs={12} lg={4}><Form.Item name="repetitions" label="每目标重复次数"><InputNumber min={1} max={20} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="maxOutputTokens" label="输出上限"><InputNumber min={1} max={4096} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="temperature" label="temperature"><InputNumber min={0} max={2} step={0.1} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="concurrency" label="并发"><InputNumber min={1} max={32} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="timeoutSec" label="超时（秒）"><InputNumber min={1} max={600} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="stream" label="流式" valuePropName="checked"><Switch /></Form.Item></Col>
          </Row>
        </div>

        <div className="panel">
          <div className="panel-title">3. 判定参数</div>
          <Row gutter={[14, 6]}>
            <Col xs={12} lg={6}>
              <Form.Item name="anomalyThresholdPct" label="异常阈值（%）"><InputNumber min={1} max={100} style={{ width: '100%' }} /></Form.Item>
            </Col>
            <Col xs={12} lg={6}>
              <Form.Item name="baseline" label="基线">
                <Select options={[{ value: 'min', label: '各目标中位数的最小值' }, { value: 'median', label: '各目标中位数的中位数' }]} />
              </Form.Item>
            </Col>
            <Col xs={12} lg={6}><Form.Item name="checkLocal" label="对比本地分词器" valuePropName="checked"><Switch /></Form.Item></Col>
          </Row>
          <Row gutter={[14, 6]}>
            <Col xs={12} lg={4}><Form.Item name="maxRetries" label="最大重试"><InputNumber min={0} max={10} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="backoffMs" label="退避基数 ms"><InputNumber min={0} max={60000} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="maxBackoffMs" label="最大退避 ms"><InputNumber min={0} max={120000} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={8} lg={3}><Form.Item name="retryOn429" label="429" valuePropName="checked"><Switch /></Form.Item></Col>
            <Col xs={8} lg={3}><Form.Item name="retryOn5xx" label="5xx" valuePropName="checked"><Switch /></Form.Item></Col>
            <Col xs={8} lg={3}><Form.Item name="retryOnNetwork" label="网络" valuePropName="checked"><Switch /></Form.Item></Col>
          </Row>
        </div>

        <div className="panel" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
          <SummaryLine items={[
            {
              label: '目标',
              value: validTargets.length > 12
                ? <span style={{ color: '#dc2626' }}>{validTargets.length}</span>
                : validTargets.length,
            },
            { label: '提示词', value: promptIds.length },
            { label: '重复', value: reps },
            { label: '预计请求', value: planned },
          ]} />
          <Button type="primary" size="large" icon={<PlayCircleOutlined />} htmlType="submit" loading={submitting}>启动审计</Button>
        </div>
      </Form>
    </>
  )
}
