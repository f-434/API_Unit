import { useEffect, useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Alert, AutoComplete, Button, Cascader, Col, Form, InputNumber, Modal, Progress, Row, Select,
  Space, Table, Tag, Tooltip, Typography, message,
} from 'antd'
import { api } from '../api'
import type {
  PromptCalibrationAggregation, PromptCalibrationJob, PromptCalibrationResult, TokenFamilyNode,
} from '../types'
import { useModels, useTargets } from './TargetModel'
import { familyOfRoot, modelFamily, sanitizeModelKey } from '../tokenmeta'

type FamilyOption = { value: string; label: string; disabled?: boolean; children?: FamilyOption[] }
type ReviewRow = {
  id: number
  promptId: string
  promptName: string
  familyPath: string[]
  model: string
  tokens?: number
  success: number
  errors: number
  samples: number[]
  error?: string
  responseModel?: string
}

// 模型家族只选择口径树中的平台层级（家族 / 平台两级），且必须已在设置页手动创建；
// 模型可在配置时多选，并在审核确认时按需自动登记到该平台下。
function buildFamilyOptions(nodes: TokenFamilyNode[], depth = 1): FamilyOption[] {
  return nodes.map(n => {
    const children = depth < 2 && n.children?.length ? buildFamilyOptions(n.children, depth + 1) : undefined
    const opt: FamilyOption = { value: n.key, label: n.label }
    if (children) opt.children = children
    else if (depth === 1) opt.disabled = true
    return opt
  })
}

function overridePath(familyPath: string[], modelName: string): string {
  const parts = familyPath.filter(Boolean)
  if (!parts.length) return ''
  // 平台级（两级路径）下拼接模型级路径，其余层级保持本身（与后端 JoinModel 一致）。
  if (parts.length === 2) {
    const key = sanitizeModelKey(modelName)
    return key ? `${parts.join('/')}/${key}` : parts.join('/')
  }
  return parts.join('/')
}

const AGGREGATION_OPTIONS: { value: PromptCalibrationAggregation; label: string }[] = [
  { value: 'median', label: '中位数' },
  { value: 'average', label: '平均数' },
  { value: 'raw', label: '原值' },
]

// 模型选择器：AutoComplete 的默认过滤会拿当前 value 当搜索词，
// 自动填入模型后下拉只剩匹配当前值的一项，因此改为自行维护搜索词。
function ModelPicker({ value, onChange, options, placeholder, disabled, size }: {
  value?: string
  onChange?: (v: string) => void
  options: { value: string; label: string }[]
  placeholder?: string
  disabled?: boolean
  size?: 'small' | 'middle'
}) {
  const [search, setSearch] = useState('')
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    if (!q) return options
    return options.filter(o => o.value.toLowerCase().includes(q) || o.label.toLowerCase().includes(q))
  }, [options, search])
  return (
    <AutoComplete
      size={size}
      value={value}
      options={filtered}
      disabled={disabled}
      allowClear
      filterOption={false}
      onSearch={(v: string) => setSearch(v)}
      onChange={(v: string) => { onChange?.(v || ''); setSearch('') }}
      onSelect={() => setSearch('')}
      onBlur={() => setSearch('')}
      placeholder={placeholder}
      style={{ width: '100%' }}
    />
  )
}

export default function PromptCalibrateModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const [form] = Form.useForm()
  const { data: targets = [] } = useTargets()
  const { data: promptsData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })

  const [step, setStep] = useState<'config' | 'progress' | 'review'>('config')
  const [jobId, setJobId] = useState<string>()
  const [reviewRows, setReviewRows] = useState<ReviewRow[]>([])

  const targetId = Form.useWatch('targetId', form) as string | undefined
  const familyPath = Form.useWatch('familyPath', form) as string[] | undefined
  const { data: modelsData, isLoading: modelsLoading, isError: modelsError } = useModels(targetId)
  const prompts = promptsData?.items || []

  const familyOptions = useMemo(() => buildFamilyOptions(meta?.tokenFamilies || []), [meta])

  const modelOptionsFor = (path?: string[]) => {
    const fam = familyOfRoot(path?.[0])
    return (modelsData?.models || [])
      .filter((m: any) => !fam || !modelFamily(m.id) || modelFamily(m.id) === fam)
      .map((m: any) => ({ value: m.id, label: `${m.id}${m.ownedBy ? ` · ${m.ownedBy}` : ''}` }))
  }
  const modelOptions = useMemo(() => modelOptionsFor(familyPath), [modelsData, familyPath?.join('/')])

  // 渠道切换时带出渠道的 Token 口径作为模型家族默认值。
  const handleValuesChange = (changed: any) => {
    if ('targetId' in changed) {
      const target = targets.find(t => t.id === changed.targetId)
      const path = target?.tokenFamily ? target.tokenFamily.split('/').filter(Boolean) : undefined
      form.setFieldsValue({ familyPath: path, models: [] })
    } else if ('familyPath' in changed) {
      form.setFieldsValue({ models: [] })
    }
  }

  // 模型列表加载后，若当前未选择模型则默认选中当前家族下的第一个模型。
  useEffect(() => {
    if (!open || step !== 'config' || !targetId) return
    const current = form.getFieldValue('models')
    if (Array.isArray(current) && current.length > 0) return
    if (modelOptions.length > 0) form.setFieldsValue({ models: [modelOptions[0].value] })
  }, [open, step, targetId, familyPath?.join('/'), modelOptions.length])

  useEffect(() => {
    if (!open) return
    form.resetFields()
    form.setFieldsValue({ requests: 3, aggregation: 'median', promptIds: [] })
    setStep('config')
    setJobId(undefined)
    setReviewRows([])
  }, [open])

  const { data: jobData, isError: jobError, error: jobErr, refetch: refetchJob } = useQuery({
    queryKey: ['prompt-calibration', jobId],
    queryFn: () => api.promptCalibration(jobId!),
    enabled: !!jobId && step !== 'config',
    refetchInterval: (query) => {
      const job = (query.state.data as { job?: PromptCalibrationJob } | undefined)?.job
      return job?.status === 'running' ? 500 : false
    },
  })
  const job = jobData?.job

  const start = useMutation({
    mutationFn: (v: any) => api.startPromptCalibration({
      targetId: v.targetId,
      promptIds: v.promptIds || [],
      requests: Number(v.requests) > 0 ? Number(v.requests) : 3,
      aggregation: (v.aggregation || 'median') as PromptCalibrationAggregation,
      tokenFamily: (v.familyPath || []).join('/'),
      models: Array.from(new Set((v.models || []).map((m: any) => String(m).trim()).filter(Boolean))) as string[],
    }),
    onSuccess: (res) => {
      setJobId(res.id)
      setReviewRows([])
      setStep('progress')
    },
    onError: (e: any) => message.error(e?.message || '启动校准失败'),
  })

  const cancelJob = useMutation({
    mutationFn: (id: string) => api.cancelPromptCalibration(id),
  })

  const confirm = useMutation({
    mutationFn: () => api.confirmPromptCalibration(jobId!, reviewRows.map(row => ({
      promptId: row.promptId,
      family: row.familyPath.filter(Boolean).join('/'),
      model: row.model.trim(),
      tokens: Number(row.tokens || 0),
    }))),
    onSuccess: () => {
      message.success('校准完成，已写入提示词 Token 基准')
      qc.invalidateQueries({ queryKey: ['prompts'] })
      qc.invalidateQueries({ queryKey: ['meta'] })
      qc.invalidateQueries({ queryKey: ['tokenFamilies'] })
      onClose()
    },
    onError: (e: any) => message.error(e?.message || '写入校准结果失败'),
  })

  // 校准完成进入人工审核步骤，默认填入模型家族、模型与 Token 数供修改确认。
  useEffect(() => {
    if (!job || job.status !== 'completed' || step !== 'progress') return
    setReviewRows(job.results.map((r: PromptCalibrationResult, i: number) => ({
      id: i + 1,
      promptId: r.promptId,
      promptName: r.promptName,
      familyPath: (r.tokenFamily || job.tokenFamily || '').split('/').filter(Boolean),
      model: r.model || job.models?.[0] || '',
      tokens: r.tokens > 0 ? r.tokens : undefined,
      success: r.success,
      errors: r.errors,
      samples: r.samples || [],
      error: r.error,
      responseModel: r.responseModel,
    })))
    setStep('review')
  }, [job?.id, job?.status])

  const patchRow = (id: number, patch: Partial<ReviewRow>) =>
    setReviewRows(prev => prev.map(r => r.id === id ? { ...r, ...patch } : r))

  const closeWithCancel = () => {
    if (start.isPending) {
      message.info('正在启动校准，请稍候')
      return
    }
    if (step === 'progress' && jobId && (!job || job.status === 'running')) {
      cancelJob.mutate(jobId, {
        onSuccess: onClose,
        onError: (e: any) => {
          message.error(e?.message || '取消校准失败')
          // 进度查询已失败时任务可能已不存在，允许直接关闭弹窗。
          if (jobError) onClose()
        },
      })
      return
    }
    onClose()
  }

  const submitConfirm = () => {
    if (!jobId) return
    for (const row of reviewRows) {
      if (!row.familyPath.filter(Boolean).length) return message.error(`请为「${row.promptName}」选择模型家族`)
      if (!row.model.trim()) return message.error(`请为「${row.promptName}」填写模型`)
      if (!(Number(row.tokens) > 0)) return message.error(`请为「${row.promptName}」填写大于 0 的 Token 数`)
    }
    confirm.mutate()
  }

  const resetToConfig = () => {
    setJobId(undefined)
    setReviewRows([])
    setStep('config')
  }

  const progressPercent = job && job.total > 0 ? Math.round((job.done / job.total) * 100) : 0
  const running = !job || job.status === 'running'

  const footer = step === 'config' ? (
    <Space>
      <Button disabled={start.isPending} onClick={onClose}>取消</Button>
      <Button type="primary" loading={start.isPending} onClick={() => form.submit()}>开始校准</Button>
    </Space>
  ) : step === 'progress' ? (
    jobError ? (
      <Space>
        <Button loading={cancelJob.isPending} onClick={closeWithCancel}>关闭</Button>
        <Button type="primary" onClick={() => refetchJob()}>重试</Button>
      </Space>
    ) : (
      <Space>
        <Button danger loading={cancelJob.isPending} onClick={closeWithCancel}>{running ? '取消校准' : '关闭'}</Button>
      </Space>
    )
  ) : (
    <Space>
      <Button onClick={resetToConfig}>重新校准</Button>
      <Button type="primary" loading={confirm.isPending} onClick={submitConfirm}>确定完成校准</Button>
    </Space>
  )

  const reviewColumns: any[] = [
    {
      title: '提示词', dataIndex: 'promptName', width: 150,
      render: (_: any, row: ReviewRow) => (
        <div>
          <b>{row.promptName}</b>
          <div className="muted" style={{ fontSize: 11.5 }}>{row.success} 成功 · {row.errors} 失败</div>
        </div>
      ),
    },
    {
      title: '模型家族', width: 190,
      render: (_: any, row: ReviewRow) => (
        <div>
          <Cascader
            size="small"
            value={row.familyPath}
            options={familyOptions}
            expandTrigger="hover"
            placeholder="选择模型家族"
            onChange={(v: any) => patchRow(row.id, { familyPath: (v || []).map(String) })}
            style={{ width: '100%' }}
          />
          <div className="muted small-mono" style={{ fontSize: 11.5, marginTop: 2 }}>
            保存口径：{overridePath(row.familyPath, row.model) || '-'}
          </div>
        </div>
      ),
    },
    {
      title: '模型', width: 210,
      render: (_: any, row: ReviewRow) => (
        <div>
          <ModelPicker
            size="small"
            value={row.model}
            options={modelOptionsFor(row.familyPath)}
            onChange={(v: string) => patchRow(row.id, { model: v })}
            placeholder="模型 ID"
          />
          {row.responseModel && row.responseModel !== row.model && (
            <div className="muted" style={{ fontSize: 11.5, marginTop: 2 }}>响应模型：{row.responseModel}</div>
          )}
        </div>
      ),
    },
    {
      title: 'Token 数', width: 140,
      render: (_: any, row: ReviewRow) => (
        <div>
          <InputNumber
            size="small"
            min={1}
            precision={0}
            value={row.tokens}
            placeholder="Token 数"
            onChange={v => patchRow(row.id, { tokens: v === null || v === undefined ? undefined : Number(v) })}
            style={{ width: '100%' }}
          />
          {row.error && (
            <Tooltip title={row.error}>
              <div style={{ color: '#d97706', fontSize: 11.5, marginTop: 2, cursor: 'help' }}>
                {row.errors > 0 ? `${row.errors} 次失败` : '请求失败'}
              </div>
            </Tooltip>
          )}
        </div>
      ),
    },
    {
      title: '请求样本', width: 170,
      render: (_: any, row: ReviewRow) => row.samples.length ? (
        <Space size={4} wrap>
          {row.samples.map((v, i) => <Tag key={i} style={{ marginInlineEnd: 0 }}>{v}</Tag>)}
        </Space>
      ) : <span className="muted">-</span>,
    },
  ]

  return (
    <Modal
      open={open}
      title="校准提示词"
      onCancel={closeWithCancel}
      footer={footer}
      width={900}
      forceRender
      maskClosable={false}
      styles={{ body: { maxHeight: '68vh', overflowY: 'auto', paddingRight: 8 } }}
    >
      {step === 'config' && (
        <Form
          form={form}
          layout="vertical"
          onValuesChange={handleValuesChange}
          onFinish={v => start.mutate(v)}
          initialValues={{ requests: 3, aggregation: 'median', promptIds: [] }}
        >
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 14 }}
            message="校准会通过所选渠道真实发送提示词请求，并按响应中的输入 Token 汇总结果；完成后需人工审核再写入提示词库。"
          />
          <Row gutter={14}>
            <Col xs={24} md={12}>
              <Form.Item name="targetId" label="渠道" rules={[{ required: true, message: '请选择渠道' }]}>
                <Select
                  showSearch
                  optionFilterProp="label"
                  placeholder="选择上游渠道"
                  options={targets.map(t => ({ value: t.id, label: `${t.name} · ${t.baseUrl}` }))}
                />
              </Form.Item>
            </Col>
            <Col xs={24} md={12}>
              <Form.Item
                name="familyPath"
                label="模型家族"
                rules={[{ required: true, message: '请选择模型家族' }]}
                extra={<span className="muted">需先在设置页创建平台级模型家族（如 Gemini / Google Vertex）</span>}
              >
                <Cascader
                  options={familyOptions}
                  expandTrigger="hover"
                  placeholder="选择平台级模型家族"
                />
              </Form.Item>
            </Col>
            <Col xs={24} md={12}>
              <Form.Item
                name="models"
                label="模型"
                rules={[{ required: true, type: 'array', min: 1, message: '请至少选择一个模型' }]}
                extra={targetId ? (
                  modelsLoading ? <span className="muted">正在获取渠道模型列表…</span>
                    : modelsError ? <Typography.Text type="danger" style={{ fontSize: 12 }}>模型列表获取失败，可直接手动输入模型 ID</Typography.Text>
                      : <span className="muted">支持多选，列表中的模型已按所选模型家族筛选；也可输入后回车添加</span>
                ) : <span className="muted">请先选择渠道</span>}
              >
                <Select
                  mode="tags"
                  allowClear
                  disabled={!targetId}
                  maxTagCount="responsive"
                  tokenSeparators={[',', '\n', ' ']}
                  options={modelOptions}
                  placeholder={targetId ? '选择或输入模型，可多选' : '请先选择渠道'}
                  style={{ width: '100%' }}
                />
              </Form.Item>
            </Col>
            <Col xs={24} md={12}>
              <Form.Item name="promptIds" label="提示词" rules={[{ required: true, message: '请至少选择一个提示词' }]}>
                <Select
                  mode="multiple"
                  allowClear
                  maxTagCount="responsive"
                  placeholder="从提示词库选择，可多选"
                  options={prompts.map(p => ({ value: p.id, label: `${p.name}（${p.content.length} 字）` }))}
                  filterOption={(input, option) => String(option?.label || '').toLowerCase().includes(input.toLowerCase())}
                />
              </Form.Item>
            </Col>
            <Col xs={12} md={6}>
              <Form.Item name="requests" label="请求次数" rules={[{ required: true, message: '请输入请求次数' }]}>
                <InputNumber min={1} max={50} precision={0} addonAfter="次 / 提示词" style={{ width: '100%' }} />
              </Form.Item>
            </Col>
            <Col xs={12} md={6}>
              <Form.Item name="aggregation" label="取值依据" rules={[{ required: true }]}>
                <Select options={AGGREGATION_OPTIONS} />
              </Form.Item>
            </Col>
          </Row>
          <div className="muted" style={{ fontSize: 12 }}>
            取值依据：中位数 / 平均数对多次请求的输入 Token 取统计值；原值取首次成功请求的返回值。结果可在人工审核时修改。
          </div>
        </Form>
      )}

      {step === 'progress' && (
        <div style={{ padding: '8px 4px' }}>
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <div>
              <div style={{ marginBottom: 6 }}>
                <b>请求进度</b>
                {job && <span className="muted"> · {job.done} / {job.total}</span>}
              </div>
              <Progress
                percent={progressPercent}
                status={job?.status === 'canceled' || job?.status === 'failed' ? 'exception' : running ? 'active' : 'success'}
              />
            </div>
            {job && (
              <div className="muted" style={{ lineHeight: 1.8 }}>
                <div>渠道：{job.targetName} · 模型家族：{job.tokenFamily} · 模型：{job.models?.join('、') || '-'}</div>
                <div>请求次数：每个提示词 {job.requests} 次 · 取值依据：{AGGREGATION_OPTIONS.find(o => o.value === job.aggregation)?.label || job.aggregation}</div>
                <div>成功 {job.success} · 失败 {job.errors}{job.currentPrompt ? ` · 当前：${job.currentPrompt}` : ''}</div>
              </div>
            )}
            {!job && !jobError && <div className="muted">正在获取校准进度…</div>}
            {jobError && (
              <Alert
                type="error"
                showIcon
                message="获取校准进度失败"
                description={String((jobErr as any)?.message || jobErr || '请检查网络或后端服务后重试；若任务已不存在，请关闭后重新校准。')}
              />
            )}
            {job?.status === 'canceled' && <Alert type="warning" showIcon message={job.error || '校准已取消'} />}
            {job?.status === 'failed' && <Alert type="error" showIcon message={job.error || '校准失败'} />}
            {job?.status === 'completed' && <Alert type="success" showIcon message="请求已完成，正在进入人工审核…" />}
          </Space>
        </div>
      )}

      {step === 'review' && (
        <div>
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            message="请人工审核校准结果"
            description="核对每条结果的模型家族、模型与 Token 数，确认无误后点击「确定完成校准」写入提示词库；已有基准会被覆盖，新模型会在所选模型家族（需已在设置页创建）下自动新增。"
          />
          {job && (
            <div className="muted" style={{ marginBottom: 10, lineHeight: 1.7 }}>
              渠道：{job.targetName} · 模型家族：{job.tokenFamily} · 模型：{job.models?.join('、') || '-'} · 请求 {job.total} 次
              （成功 {job.success} / 失败 {job.errors}）
            </div>
          )}
          <Table
            rowKey="id"
            size="small"
            pagination={false}
            dataSource={reviewRows}
            columns={reviewColumns}
            scroll={{ x: 860, y: 380 }}
          />
        </div>
      )}
    </Modal>
  )
}
