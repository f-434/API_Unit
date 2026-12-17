import ScrollTable from '../components/ScrollTable'
import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AutoComplete, Button, Checkbox, Col, Form, Input, Modal, Popconfirm, Row, Space, Switch, Tag, Tooltip, message,
} from 'antd'
import {
  ClockCircleOutlined, DeleteOutlined, EditOutlined, PlayCircleOutlined, PlusOutlined, StopOutlined,
} from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
import { ModelMultiSelect, TargetSelect, useTargets } from '../components/TargetModel'
import { fmtDuration, fmtTime, kindLabel } from '../format'
import type { Kind, ScheduledTask } from '../types'

interface TargetRow {
  targetId: string
  models: string[]
}

const emptyRow = (): TargetRow => ({ targetId: '', models: [] })

const MODULE_OPTIONS: { value: Kind; label: string }[] = ([
  'stress', 'cache_hit', 'token_audit', 'request_diff', 'injection',
  'authenticity', 'image_detection', 'claude_signature',
] as Kind[]).map(kind => ({ value: kind, label: kindLabel(kind) }))

const MODULE_TITLE: Record<string, string> = Object.fromEntries(MODULE_OPTIONS.map(m => [m.value, m.label]))

const CRON_PRESETS = [
  { value: '0 9 * * *', label: '每天 09:00' },
  { value: '0 */6 * * *', label: '每 6 小时' },
  { value: '0 * * * *', label: '每小时' },
  { value: '0 9 * * 1', label: '每周一 09:00' },
]

const LAST_STATUS: Record<string, { color: string; label: string }> = {
  running: { color: 'processing', label: '运行中' },
  completed: { color: 'green', label: '完成' },
  partial: { color: 'orange', label: '部分失败' },
  failed: { color: 'red', label: '失败' },
  stopped: { color: 'default', label: '已停止' },
  interrupted: { color: 'default', label: '已中断' },
}

function LastStatusTag({ status }: { status?: string }) {
  if (!status) return <span className="muted">-</span>
  const info = LAST_STATUS[status] || { color: 'default', label: status }
  return <Tag color={info.color}>{info.label}</Tag>
}

export default function Schedules() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { data: targets = [] } = useTargets()
  const [form] = Form.useForm()
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<ScheduledTask>()
  const [rows, setRows] = useState<TargetRow[]>([emptyRow()])
  const [saving, setSaving] = useState(false)
  const { data, isLoading, refetch, isFetching } = useQuery({
    queryKey: ['schedules'],
    queryFn: api.schedules,
    refetchInterval: 10000,
  })
  const tasks = data?.items || []

  const targetName = (targetId: string, fallback?: string) =>
    targets.find(t => t.id === targetId)?.name || fallback || targetId

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ['schedules'] })
    qc.invalidateQueries({ queryKey: ['runs'] })
  }

  const openCreate = () => {
    setEditing(undefined)
    setRows([emptyRow()])
    form.resetFields()
    form.setFieldsValue({ name: '', schedule: '0 9 * * *', modules: [], notifyEmail: true })
    setOpen(true)
  }

  const openEdit = (task: ScheduledTask) => {
    setEditing(task)
    setRows(task.targets?.length
      ? task.targets.map(t => ({ targetId: t.targetId, models: [...(t.models || [])] }))
      : [emptyRow()])
    form.resetFields()
    form.setFieldsValue({
      name: task.name,
      schedule: task.schedule,
      modules: task.modules || [],
      notifyEmail: task.notifyEmail,
    })
    setOpen(true)
  }

  const setRow = (i: number, patch: Partial<TargetRow>) => {
    setRows(prev => prev.map((r, idx) => idx === i ? { ...r, ...patch } : r))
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
    if (!(v.modules || []).length) return message.error('请至少勾选一个测试内容')
    const payload = {
      name: v.name,
      schedule: v.schedule,
      targets: valid.map(r => ({ targetId: r.targetId, models: r.models })),
      modules: v.modules,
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
    { title: '定时', dataIndex: 'schedule', width: 130, render: (v: string) => <span className="small-mono">{v}</span> },
    {
      title: '测试内容', dataIndex: 'modules', width: 260,
      render: (v: Kind[]) => <Space size={4} wrap>{(v || []).map(k => <Tag key={k}>{MODULE_TITLE[k] || k}</Tag>)}</Space>,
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
      title: '邮件', dataIndex: 'notifyEmail', width: 70,
      render: (v: boolean) => v ? <Tag color="blue">发送</Tag> : <Tag>不发送</Tag>,
    },
    {
      title: '下次运行', dataIndex: 'nextRunAt', width: 165,
      render: (v: number, r: ScheduledTask) => r.enabled && v ? <span>{fmtTime(v)}</span> : <span className="muted">-</span>,
    },
    {
      title: '上次运行', key: 'last', width: 230,
      render: (_: any, r: ScheduledTask) => {
        const info = LAST_STATUS[r.lastStatus || '']
        return (
          <Space size={6} wrap>
            {r.lastRunAt ? <span className="muted">{fmtTime(r.lastRunAt)}</span> : <span className="muted">-</span>}
            <LastStatusTag status={r.lastStatus} />
            {r.lastError && (
              <Tooltip title={<div style={{ whiteSpace: 'pre-wrap', maxWidth: 520 }}>{r.lastError}</div>}>
                <Tag color={info?.color === 'red' ? 'red' : 'orange'}>有错误</Tag>
              </Tooltip>
            )}
          </Space>
        )
      },
    },
    {
      title: '操作', key: 'actions', width: 190,
      render: (_: any, r: ScheduledTask) => (
        <Space size={2}>
          <Button size="small" type="link" icon={<EditOutlined />} onClick={() => openEdit(r)}>编辑</Button>
          <Button size="small" type="link" icon={r.enabled ? <StopOutlined /> : <PlayCircleOutlined />} onClick={() => toggle(r)}>
            {r.enabled ? '停止' : '启动'}
          </Button>
          <Popconfirm title="删除这个定时任务？" onConfirm={() => remove(r)}>
            <Button size="small" type="link" danger icon={<DeleteOutlined />} />
          </Popconfirm>
        </Space>
      ),
    },
  ], [targets])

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
                columns={[
                  { title: '测试项目', dataIndex: 'title', width: 150, render: (v: string, x: any) => v || MODULE_TITLE[x.kind] || x.kind },
                  { title: '渠道', dataIndex: 'targetName', width: 150 },
                  { title: '模型', dataIndex: 'models', width: 200, render: (v: string[]) => (v || []).join('、') },
                  { title: '状态', dataIndex: 'status', width: 100, render: (v: string) => <LastStatusTag status={v} /> },
                  { title: '关键结果简报', dataIndex: 'brief', render: (v: string, x: any) => v || x.error || '-' },
                  { title: '耗时', dataIndex: 'elapsedMs', width: 90, render: (v: number) => fmtDuration(v) },
                  {
                    title: '操作', width: 90,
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
        width={860}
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
          <Form.Item name="modules" label="测试内容" rules={[{ required: true, message: '请至少勾选一个测试内容' }]} style={{ marginTop: 12, marginBottom: 0 }}>
            <Checkbox.Group options={MODULE_OPTIONS} />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
