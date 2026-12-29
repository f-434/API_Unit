import ScrollTable from '../components/ScrollTable'
import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AutoComplete, Button, Col, Form, Input, Modal, Popconfirm, Row, Space, Switch, Tag, Tooltip, message,
} from 'antd'
import {
  ClockCircleOutlined, DeleteOutlined, EditOutlined, PlayCircleOutlined, PlusOutlined, StopOutlined, ThunderboltOutlined,
} from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
import { ModelMultiSelect, TargetSelect, useTargets } from '../components/TargetModel'
import TestProjectCard from '../components/TestProjectCard'
import { fmtDuration, fmtTime, kindLabel } from '../format'
import { pruneHiddenFields, validateModuleConfig, type ModuleConfigContext } from '../components/ScheduleModuleConfigs'
import { isAuthenticityHostedReady } from '../authenticity'
import { RETIRED_KINDS, useModuleRegistry } from '../moduleCatalog'
import type { Kind, ScheduledTask } from '../types'

interface TargetRow {
  targetId: string
  models: string[]
}

const emptyRow = (): TargetRow => ({ targetId: '', models: [] })

const CRON_PRESETS = [
  { value: '0 9 * * *', label: '每天 09:00' },
  { value: '0 */6 * * *', label: '每 6 小时' },
  { value: '0 * * * *', label: '每小时' },
  { value: '0 9 * * 1', label: '每周一 09:00' },
]

const LAST_STATUS: Record<string, { color: string; label: string }> = {
  running: { color: 'processing', label: '测试中' },
  completed: { color: 'green', label: '测试完成' },
  partial: { color: 'orange', label: '部分失败' },
  failed: { color: 'red', label: '测试失败' },
  stopped: { color: 'default', label: '已停止' },
  interrupted: { color: 'default', label: '已中断' },
}

function LastStatusTag({ status }: { status?: string }) {
  if (!status) return <span className="muted">-</span>
  const info = LAST_STATUS[status] || { color: 'default', label: status }
  return <Tag color={info.color}>{info.label}</Tag>
}

/** 列表展示的整任务状态：测试执行状态与邮件通知状态合并展示。 */
function taskStatusTag(task: ScheduledTask) {
  if (!task.lastStatus) return { color: 'default', label: '未运行' }
  if (task.lastStatus === 'completed') {
    if (!task.notifyEmail) return { color: 'green', label: '测试完成' }
    if (task.emailStatus === 'sent') return { color: 'green', label: '已发送' }
    if (task.emailStatus === 'failed') return { color: 'red', label: '测试完成 · 邮件失败' }
    if (task.emailStatus === 'skipped') return { color: 'default', label: '测试完成 · 未发送' }
    return { color: 'green', label: '测试完成' }
  }
  return LAST_STATUS[task.lastStatus] || { color: 'default', label: task.lastStatus }
}

export default function Schedules() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { data: targets = [] } = useTargets()
  const { items: moduleItems, meta } = useModuleRegistry()
  const { data: promptData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const { data: authConfig, isLoading: authConfigLoading } = useQuery({ queryKey: ['authenticityConfig'], queryFn: api.authenticityConfig })
  const { data: imageConfig, isLoading: imageConfigLoading } = useQuery({ queryKey: ['imageDetectionConfig'], queryFn: api.imageDetectionConfig })
  const [form] = Form.useForm()
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<ScheduledTask>()
  const [rows, setRows] = useState<TargetRow[]>([emptyRow()])
  const [moduleConfigs, setModuleConfigs] = useState<Record<string, any>>({})
  const [moduleErrors, setModuleErrors] = useState<Record<string, string>>({})
  const [saving, setSaving] = useState(false)
  const [selectedModules, setSelectedModules] = useState<Kind[]>([])
  const { data, isLoading, refetch, isFetching } = useQuery({
    queryKey: ['schedules'],
    queryFn: api.schedules,
    refetchInterval: 10000,
  })
  const tasks = data?.items || []

  // 与首页共用同一份测试项目注册表（后端 meta.kinds 的订阅视图）。
  const moduleTitle = (kind: string) =>
    moduleItems.find(m => m.kind === kind)?.title || kindLabel(kind)
  const configCtx: ModuleConfigContext = useMemo(() => {
    const hosted = authConfig?.settings
    const hostedReady = isAuthenticityHostedReady(hosted)
    const adv: Record<string, any> = (authConfig?.advisorDefaults || {}) as Record<string, any>
    const authenticityDefaults: Record<string, any> = {
      'hosted.enabled': !!(hosted?.defaultEnabled && hostedReady),
    }
    // Advisor 默认项按 advisor.<字段名> 动态映射，新增后端字段无需再改前端映射表。
    for (const [key, value] of Object.entries(adv)) {
      // advisorMaxTokens 为兼容保留字段，当前官方工具定义已不再接收。
      if (key === 'advisorMaxTokens') continue
      if (value !== undefined && value !== null && value !== '') {
        authenticityDefaults[`advisor.${key}`] = value
      }
    }
    const bt = authConfig?.builtinToolDefaults
    if (bt) {
      for (const key of ['prompt', 'expected', 'maxTokens', 'thinkingLevel', 'timeoutMs'] as const) {
        const value = bt[key]
        if (value !== undefined && value !== null) authenticityDefaults[`builtinTool.${key}`] = value
      }
    }
    const st = authConfig?.streamDefaults
    if (st) {
      for (const key of ['prompt', 'maxTokens', 'timeoutMs', 'minTotalMs', 'burstWindowMs', 'count'] as const) {
        const value = st[key]
        if (value !== undefined && value !== null) authenticityDefaults[`stream.${key}`] = value
      }
    }
    const itg = authConfig?.integrityDefaults
    if (itg) {
      for (const key of [
        'promptIds', 'anomalyThresholdPct', 'fileUri', 'fileSamples',
        'longContextTokens', 'thinkingSamples', 'signatureCharsPerThoughtToken',
        'maxOutputTokens', 'tokenScalingProbe', 'tokenScalingPadTokens', 'fixedReplyPatterns',
      ] as const) {
        const value = itg[key]
        if (value !== undefined && value !== null) authenticityDefaults[`integrity.${key}`] = value
      }
    }
    return {
      prompts: promptData?.items || [],
      attacks: [],
      tokenizerStrategies: meta?.tokenizerStrategies || [],
      targets: targets.map(t => ({ id: t.id, name: t.name })),
      mathTasks: authConfig?.mathTasks || [],
      // 定时任务默认值与手动新建页保持一致：跟随设置页里的默认启用 / 在线验签 Key / Advisor 默认参数。
      moduleDefaults: {
        authenticity: authenticityDefaults,
        image_detection: { 'signature.online': !!imageConfig?.settings?.hasKey },
      },
    }
  }, [promptData, meta, targets, authConfig, imageConfig])

  const targetName = (targetId: string, fallback?: string) =>
    targets.find(t => t.id === targetId)?.name || fallback || targetId

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ['schedules'] })
    qc.invalidateQueries({ queryKey: ['runs'] })
  }

  const openCreate = () => {
    setEditing(undefined)
    setRows([emptyRow()])
    setModuleConfigs({})
    setModuleErrors({})
    setSelectedModules([])
    form.resetFields()
    form.setFieldsValue({ name: '', schedule: '0 9 * * *', notifyEmail: true })
    setOpen(true)
  }

  const openEdit = (task: ScheduledTask) => {
    setEditing(task)
    setRows(task.targets?.length
      ? task.targets.map(t => ({ targetId: t.targetId, models: [...(t.models || [])] }))
      : [emptyRow()])
    setModuleConfigs(task.moduleConfigs ? JSON.parse(JSON.stringify(task.moduleConfigs)) : {})
    setModuleErrors({})
    // 已下线的测试项目不再出现在卡片列表中，编辑旧任务时一并移除。
    setSelectedModules((task.modules || []).filter(k => !RETIRED_KINDS.has(k)))
    form.resetFields()
    form.setFieldsValue({
      name: task.name,
      schedule: task.schedule,
      notifyEmail: task.notifyEmail,
    })
    setOpen(true)
  }

  const setRow = (i: number, patch: Partial<TargetRow>) => {
    setRows(prev => prev.map((r, idx) => idx === i ? { ...r, ...patch } : r))
  }

  const toggleModule = (kind: Kind, enabled: boolean) => {
    setSelectedModules(prev => (
      enabled
        ? (prev.includes(kind) ? prev : [...prev, kind])
        : prev.filter(k => k !== kind)
    ))
    if (!enabled) {
      setModuleErrors(prev => {
        if (!(kind in prev)) return prev
        const next = { ...prev }
        delete next[kind]
        return next
      })
    }
  }

  const submit = async (v: any) => {
    const valid: TargetRow[] = []
    for (let i = 0; i < rows.length; i++) {
      const r = rows[i]
      if (!r.targetId && !r.models.length) continue
      if (!r.targetId) return message.error(`第 ${i + 1} 行还没有选择目标渠道`)
      if (!r.models.length) return message.error(`第 ${i + 1} 行还没有选择模型`)
      valid.push(r)
    }
    if (!valid.length) return message.error('请至少选择一个目标渠道和模型')
    if (!selectedModules.length) return message.error('请至少启用一个测试项目')
    if (selectedModules.includes('authenticity') && authConfigLoading) return message.error('模型真实性配置加载中，请稍后重试')
    if (selectedModules.includes('image_detection') && imageConfigLoading) return message.error('生图检测配置加载中，请稍后重试')
    if (selectedModules.includes('authenticity') &&
      moduleConfigs.authenticity?.hosted?.enabled === true &&
      !isAuthenticityHostedReady(authConfig?.settings)) {
      return message.error('已启用工具调用，但设置中尚未配置 MCP / 证明页，请先到“设置 → 模型真实性 / 工具调用”完成配置')
    }
    for (const kind of selectedModules) {
      const err = moduleErrors[kind] || validateModuleConfig(kind, moduleConfigs[kind])
      if (err) return message.error(`${moduleTitle(kind)}：${err}`)
    }
    const configsPayload: Record<string, any> = {}
    for (const kind of selectedModules) {
      const cleaned = pruneHiddenFields(kind, moduleConfigs[kind], configCtx)
      if (cleaned && Object.keys(cleaned).length > 0) configsPayload[kind] = cleaned
    }
    const payload = {
      name: v.name,
      schedule: v.schedule,
      targets: valid.map(r => ({ targetId: r.targetId, models: r.models })),
      modules: selectedModules,
      moduleConfigs: configsPayload,
      notifyEmail: !!v.notifyEmail,
    }
    setSaving(true)
    try {
      if (editing) await api.updateSchedule(editing.id, payload)
      else await api.createSchedule(payload)
      message.success(editing ? '定时任务已保存' : '定时任务已创建')
      setOpen(false)
      refresh()
    } catch (e: any) {
      message.error(e?.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const toggle = async (task: ScheduledTask) => {
    try {
      if (task.enabled) await api.stopSchedule(task.id)
      else await api.startSchedule(task.id)
      message.success(task.enabled ? '定时任务已停止' : '定时任务已启动')
      refresh()
    } catch (e: any) {
      message.error(e?.message || '操作失败')
    }
  }

  const remove = async (task: ScheduledTask) => {
    try {
      await api.deleteSchedule(task.id)
      message.success('定时任务已删除')
      refresh()
    } catch (e: any) {
      message.error(e?.message || '删除失败')
    }
  }

  const runNow = async (task: ScheduledTask) => {
    try {
      await api.runSchedule(task.id)
      message.success('已触发立即执行')
      refresh()
    } catch (e: any) {
      message.error(e?.message || '立即执行失败')
    }
  }

  const columns = useMemo(() => [
    {
      title: '任务名称', dataIndex: 'name', width: 180, ellipsis: true,
      render: (v: string, r: ScheduledTask) => (
        <Space size={6}>
          <span>{v}</span>
          {r.enabled ? <Tag color="green">已启动</Tag> : <Tag>已停止</Tag>}
        </Space>
      ),
    },
    {
      title: '状态', key: 'taskState', width: 160,
      render: (_: any, r: ScheduledTask) => {
        const info = taskStatusTag(r)
        const detail = [r.lastError, r.mailError].filter(Boolean).join('\n')
        const tag = <Tag color={info.color}>{info.label}</Tag>
        return detail
          ? <Tooltip title={<div style={{ whiteSpace: 'pre-wrap', maxWidth: 520 }}>{detail}</div>}>{tag}</Tooltip>
          : tag
      },
    },
    { title: '定时', dataIndex: 'schedule', width: 120, render: (v: string) => <span className="small-mono">{v}</span> },
    {
      title: '测试内容', dataIndex: 'modules', width: 260,
      render: (v: Kind[]) => <Space size={4} wrap>{(v || []).map(k => <Tag key={k}>{moduleTitle(k)}</Tag>)}</Space>,
    },
    {
      title: '目标渠道与模型', key: 'targets', width: 300,
      render: (_: any, r: ScheduledTask) => (
        <Space direction="vertical" size={2}>
          {(r.targets || []).map(t => (
            <span key={t.targetId} style={{ fontSize: 12 }}>
              <b>{targetName(t.targetId, t.targetName)}</b>
              <span className="muted"> · {(t.models || []).join('、')}</span>
            </span>
          ))}
        </Space>
      ),
    },
    {
      title: '邮件', key: 'mail', width: 90,
      render: (_: any, r: ScheduledTask) => {
        if (!r.notifyEmail) return <Tag>不发送</Tag>
        if (r.emailStatus === 'sent') return <Tag color="green">已发送</Tag>
        if (r.emailStatus === 'failed') return <Tag color="red">发送失败</Tag>
        return <Tag color="blue">发送</Tag>
      },
    },
    {
      title: '下次运行', dataIndex: 'nextRunAt', width: 165,
      render: (v: number, r: ScheduledTask) => r.enabled && v ? <span>{fmtTime(v)}</span> : <span className="muted">-</span>,
    },
    {
      title: '上次运行', dataIndex: 'lastRunAt', width: 165,
      render: (v: number) => v ? <span className="muted">{fmtTime(v)}</span> : <span className="muted">-</span>,
    },
    {
      title: '操作', key: 'actions', width: 270,
      render: (_: any, r: ScheduledTask) => (
        <Space size={2}>
          <Button size="small" type="link" icon={<EditOutlined />} onClick={() => openEdit(r)}>编辑</Button>
          <Button
            size="small"
            type="link"
            icon={<ThunderboltOutlined />}
            disabled={r.lastStatus === 'running'}
            onClick={() => runNow(r)}
          >
            立即执行
          </Button>
          <Button size="small" type="link" icon={r.enabled ? <StopOutlined /> : <PlayCircleOutlined />} onClick={() => toggle(r)}>
            {r.enabled ? '停止' : '启动'}
          </Button>
          <Popconfirm title="删除这个定时任务？" onConfirm={() => remove(r)}>
            <Button size="small" type="link" danger icon={<DeleteOutlined />} />
          </Popconfirm>
        </Space>
      ),
    },
  ], [targets, meta])

  return (
    <>
      <PageHeader
        title={<Space><ClockCircleOutlined /> 定时任务</Space>}
        extra={[
          <Button key="refresh" onClick={() => refetch()} loading={isFetching}>刷新</Button>,
          <Button key="new" type="primary" icon={<PlusOutlined />} onClick={openCreate}>新建定时任务</Button>,
        ]}
      />
      <div className="panel">
        <ScrollTable
          rowKey="id"
          size="small"
          loading={isLoading}
          dataSource={tasks}
          columns={columns as any}
          scroll={{ x: 1600 }}
          pagination={false}
          expandable={{
            rowExpandable: r => !!(r.lastResults?.length),
            expandedRowRender: (r: ScheduledTask) => (
              <ScrollTable
                rowKey={(x: any) => `${x.kind}:${x.targetId}:${x.runId || ''}`}
                size="small"
                pagination={false}
                dataSource={r.lastResults || []}
                scroll={{ x: 1180 }}
                columns={[
                  { title: '测试项目', dataIndex: 'title', width: 140, render: (v: string, x: any) => v || moduleTitle(x.kind) },
                  { title: '渠道', dataIndex: 'targetName', width: 130 },
                  { title: '模型', dataIndex: 'models', width: 180, render: (v: string[]) => (v || []).join('、') },
                  { title: '状态', dataIndex: 'status', width: 90, render: (v: string) => <LastStatusTag status={v} /> },
                  { title: '请求', dataIndex: 'total', width: 65, render: (v: number) => v ?? '-' },
                  {
                    title: '成功 / 失败', width: 100,
                    render: (_: any, x: any) => (
                      <span>
                        <span style={{ color: '#16a34a' }}>{x.success ?? 0}</span>
                        <span className="muted"> / </span>
                        <span style={{ color: x.failed ? '#dc2626' : undefined }}>{x.failed ?? 0}</span>
                      </span>
                    ),
                  },
                  {
                    title: '成功率', dataIndex: 'successRate', width: 80,
                    render: (v: number) => v === undefined ? '-' : `${Number(v).toFixed(1)}%`,
                  },
                  { title: '耗时', dataIndex: 'elapsedMs', width: 80, render: (v: number) => fmtDuration(v) },
                  { title: '关键结果简报', dataIndex: 'brief', render: (v: string, x: any) => v || x.error || '-' },
                  {
                    title: '操作', width: 70,
                    render: (_: any, x: any) => x.runId
                      ? <Button size="small" type="link" onClick={() => navigate(`/runs/${x.runId}`)}>查看</Button>
                      : <span className="muted">-</span>,
                  },
                ]}
              />
            ),
          }}
        />
      </div>

      <Modal
        open={open}
        onCancel={() => setOpen(false)}
        onOk={() => form.submit()}
        confirmLoading={saving}
        okText="保存"
        cancelText="取消"
        width={1280}
        style={{ top: 16, maxWidth: 'calc(100vw - 32px)' }}
        styles={{ body: { maxHeight: 'calc(100vh - 130px)', overflowY: 'auto' } }}
        title={editing ? '编辑定时任务' : '新建定时任务'}
        forceRender
        destroyOnClose
      >
        <Form form={form} layout="vertical" onFinish={submit}>
          <Row gutter={[12, 10]}>
            <Col xs={24} lg={10}>
              <Form.Item name="name" label="任务名称" rules={[{ required: true, message: '请填写任务名称' }]}>
                <Input placeholder="例如：每日模型巡检" />
              </Form.Item>
            </Col>
            <Col xs={24} lg={8}>
              <Form.Item name="schedule" label="定时（Cron：分 时 日 月 周）" rules={[{ required: true, message: '请填写 Cron 表达式' }]}>
                <AutoComplete
                  options={CRON_PRESETS}
                  placeholder="0 9 * * *"
                  filterOption={(input, option) => String(option?.value || option?.label || '').toLowerCase().includes(input.toLowerCase())}
                />
              </Form.Item>
            </Col>
            <Col xs={24} lg={6}>
              <Form.Item name="notifyEmail" label="完成后发送邮件" valuePropName="checked">
                <Switch />
              </Form.Item>
            </Col>
          </Row>
          <div className="field-label" style={{ marginBottom: 6 }}>目标渠道与模型</div>
          {rows.map((row, i) => (
            <div className="case-card" key={i} style={{ marginBottom: 8 }}>
              <Row gutter={[10, 10]} align="bottom">
                <Col xs={24} lg={8}>
                  <div className="field-label">目标渠道</div>
                  <TargetSelect
                    value={row.targetId}
                    targets={targets}
                    placeholder={`选择渠道 ${i + 1}`}
                    onChange={v => setRow(i, { targetId: v, models: [] })}
                  />
                </Col>
                <Col xs={24} lg={13}>
                  <div className="field-label">模型（可多选或手动输入）</div>
                  <ModelMultiSelect
                    targetId={row.targetId}
                    value={row.models}
                    onChange={v => setRow(i, { models: v || [] })}
                    placeholder={row.targetId ? '选择或输入模型，支持多选' : '先选择左侧目标渠道'}
                  />
                </Col>
                <Col flex="auto" style={{ textAlign: 'right' }}>
                  <Button
                    danger
                    type="text"
                    icon={<DeleteOutlined />}
                    disabled={rows.length === 1}
                    onClick={() => setRows(prev => prev.filter((_, idx) => idx !== i))}
                  />
                </Col>
              </Row>
            </div>
          ))}
          <Button type="dashed" block icon={<PlusOutlined />} onClick={() => setRows(prev => [...prev, emptyRow()])}>
            添加目标渠道
          </Button>
          <div className="field-label" style={{ marginBottom: 6, marginTop: 12 }}>测试内容</div>
          <div className="module-grid">
            {moduleItems.map(item => {
              const kind = item.kind
              const configLoading = (kind === 'authenticity' && authConfigLoading) ||
                (kind === 'image_detection' && imageConfigLoading)
              return (
                <TestProjectCard
                  key={`${editing?.id || 'new'}:${kind}`}
                  kind={kind}
                  title={item.title}
                  enabled={selectedModules.includes(kind)}
                  onToggle={on => toggleModule(kind, on)}
                  value={moduleConfigs[kind]}
                  ctx={configCtx}
                  loading={configLoading}
                  error={moduleErrors[kind]}
                  onChange={next => setModuleConfigs(prev => ({ ...prev, [kind]: next }))}
                  onError={msg => setModuleErrors(prev => {
                    const next = { ...prev }
                    if (msg) next[kind] = msg
                    else delete next[kind]
                    return next
                  })}
                />
              )
            })}
          </div>
        </Form>
      </Modal>
    </>
  )
}
