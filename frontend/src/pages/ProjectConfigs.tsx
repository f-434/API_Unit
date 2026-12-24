import ScrollTable from '../components/ScrollTable'
import { useMemo, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Button, Checkbox, Col, Form, Input, Modal, Popconfirm, Row, Select, Space, Spin, Tag, message,
} from 'antd'
import { DeleteOutlined, EditOutlined, PlusOutlined, ProjectOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
import { useTargets } from '../components/TargetModel'
import { fmtTime, kindLabel } from '../format'
import { ScheduleModuleConfig, pruneHiddenFields, type ModuleConfigContext } from '../components/ScheduleModuleConfigs'
import { isAuthenticityHostedReady } from '../authenticity'
import type { Kind, QuickScheme } from '../types'

export default function ProjectConfigs() {
  const qc = useQueryClient()
  const { data: targets = [] } = useTargets()
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const { data: promptData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const { data: attackData } = useQuery({ queryKey: ['attacks'], queryFn: api.attacks })
  const { data: authConfig, isLoading: authConfigLoading } = useQuery({ queryKey: ['authenticityConfig'], queryFn: api.authenticityConfig })
  const { data: imageConfig, isLoading: imageConfigLoading } = useQuery({ queryKey: ['imageDetectionConfig'], queryFn: api.imageDetectionConfig })
  const { data, isLoading } = useQuery({ queryKey: ['quickSchemes'], queryFn: api.quickSchemes })
  const schemes = data?.items || []

  const [form] = Form.useForm()
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<QuickScheme>()
  const [moduleConfigs, setModuleConfigs] = useState<Record<string, any>>({})
  const [moduleErrors, setModuleErrors] = useState<Record<string, string>>({})
  const [saving, setSaving] = useState(false)
  const selectedModules = (Form.useWatch('modules', form) || []) as Kind[]

  const moduleOptions = useMemo(
    () => (meta?.kinds || []).map(k => ({ value: k.kind as Kind, label: k.title || kindLabel(k.kind) })),
    [meta],
  )
  const moduleTitle = (kind: string) =>
    moduleOptions.find(m => m.value === kind)?.label || kindLabel(kind)

  const configCtx: ModuleConfigContext = useMemo(() => {
    const hosted = authConfig?.settings
    const hostedReady = isAuthenticityHostedReady(hosted)
    const adv: Record<string, any> = (authConfig?.advisorDefaults || {}) as Record<string, any>
    const authenticityDefaults: Record<string, any> = {
      'hosted.enabled': !!(hosted?.defaultEnabled && hostedReady),
    }
    for (const [key, value] of Object.entries(adv)) {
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
    return {
      prompts: promptData?.items || [],
      attacks: attackData?.items || [],
      tokenizerStrategies: meta?.tokenizerStrategies || [],
      targets: targets.map(t => ({ id: t.id, name: t.name })),
      moduleDefaults: {
        authenticity: authenticityDefaults,
        image_detection: { 'signature.online': !!imageConfig?.settings?.hasKey },
      },
    }
  }, [promptData, attackData, meta, targets, authConfig, imageConfig])

  const refresh = () => qc.invalidateQueries({ queryKey: ['quickSchemes'] })

  const openCreate = () => {
    setEditing(undefined)
    setModuleConfigs({})
    setModuleErrors({})
    form.resetFields()
    form.setFieldsValue({ name: '', description: '', models: [], modules: [] })
    setOpen(true)
  }

  const openEdit = (scheme: QuickScheme) => {
    setEditing(scheme)
    setModuleConfigs(scheme.moduleConfigs ? JSON.parse(JSON.stringify(scheme.moduleConfigs)) : {})
    setModuleErrors({})
    form.resetFields()
    form.setFieldsValue({
      name: scheme.name,
      description: scheme.description || '',
      models: scheme.models || [],
      modules: scheme.modules || [],
    })
    setOpen(true)
  }

  const remove = async (scheme: QuickScheme) => {
    try {
      await api.deleteQuickScheme(scheme.id)
      message.success('测试方案已删除')
      refresh()
    } catch (e: any) {
      message.error(e?.message || '删除失败')
    }
  }

  const submit = async (v: any) => {
    const models = Array.from(new Set((v.models || []).map((x: string) => String(x || '').trim()).filter(Boolean))) as string[]
    if (!models.length) return message.error('请至少填写一个模型')
    const modules = (v.modules || []) as Kind[]
    if (!modules.length) return message.error('请至少勾选一个测试项目')
    if (modules.includes('authenticity') && authConfigLoading) return message.error('模型真实性配置加载中，请稍后重试')
    if (modules.includes('image_detection') && imageConfigLoading) return message.error('生图检测配置加载中，请稍后重试')
    if (modules.includes('authenticity') &&
      moduleConfigs.authenticity?.hosted?.enabled === true &&
      !isAuthenticityHostedReady(authConfig?.settings)) {
      return message.error('已启用工具调用，但设置中尚未配置 MCP / 证明页，请先到“设置 → 模型真实性 / 工具调用”完成配置')
    }
    for (const kind of modules) {
      if (moduleErrors[kind]) return message.error(`${moduleTitle(kind)}：${moduleErrors[kind]}`)
    }
    const configsPayload: Record<string, any> = {}
    for (const kind of modules) {
      const cfg = moduleConfigs[kind]
      if (cfg && typeof cfg === 'object' && Object.keys(cfg).length > 0) {
        const cleaned = pruneHiddenFields(kind, cfg, configCtx)
        if (cleaned && Object.keys(cleaned).length > 0) configsPayload[kind] = cleaned
      }
    }
    const payload = {
      name: String(v.name || '').trim(),
      description: String(v.description || '').trim(),
      models,
      modules,
      moduleConfigs: configsPayload,
    }
    setSaving(true)
    try {
      if (editing) await api.updateQuickScheme(editing.id, payload)
      else await api.createQuickScheme(payload)
      message.success(editing ? '测试方案已保存' : '测试方案已创建')
      setOpen(false)
      refresh()
    } catch (e: any) {
      message.error(e?.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const columns = [
    {
      title: '方案名称', dataIndex: 'name', width: 180, ellipsis: true,
      render: (v: string, r: QuickScheme) => (
        <Space direction="vertical" size={0}>
          <b>{v}</b>
          {r.description && <span className="muted" style={{ fontSize: 12 }}>{r.description}</span>}
        </Space>
      ),
    },
    {
      title: '模型', dataIndex: 'models', width: 260,
      render: (v: string[]) => <Space size={4} wrap>{(v || []).map(m => <Tag key={m}>{m}</Tag>)}</Space>,
    },
    {
      title: '测试项目', dataIndex: 'modules', width: 320,
      render: (v: Kind[]) => <Space size={4} wrap>{(v || []).map(k => <Tag key={k} color="blue">{moduleTitle(k)}</Tag>)}</Space>,
    },
    { title: '更新时间', dataIndex: 'updatedAt', width: 170, render: (v: number) => <span className="muted">{fmtTime(v)}</span> },
    {
      title: '操作', width: 150,
      render: (_: any, r: QuickScheme) => (
        <Space size={2}>
          <Button size="small" type="link" icon={<EditOutlined />} onClick={() => openEdit(r)}>编辑</Button>
          <Popconfirm title="删除这个测试方案？" onConfirm={() => remove(r)}>
            <Button size="small" type="link" danger icon={<DeleteOutlined />}>删除</Button>
          </Popconfirm>
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHeader
        title={<Space><ProjectOutlined /> 项目配置</Space>}
        extra={[
          <Button key="new" type="primary" icon={<PlusOutlined />} onClick={openCreate}>新建测试方案</Button>,
        ]}
      />
      <div className="panel">
        <div className="muted" style={{ marginBottom: 10, fontSize: 13 }}>
          测试方案保存模型列表、测试项目与模块参数，供“快速开始”直接复用；URL 与 Key 在发起快速测试时临时填写，不随方案保存。
        </div>
        <ScrollTable
          rowKey="id"
          size="small"
          loading={isLoading}
          dataSource={schemes}
          columns={columns as any}
          scroll={{ x: 1100 }}
          pagination={false}
        />
      </div>

      <Modal
        open={open}
        onCancel={() => setOpen(false)}
        onOk={() => form.submit()}
        confirmLoading={saving}
        okText="保存"
        cancelText="取消"
        width={1180}
        style={{ top: 16, maxWidth: 'calc(100vw - 32px)' }}
        styles={{ body: { maxHeight: 'calc(100vh - 130px)', overflowY: 'auto' } }}
        title={editing ? '编辑测试方案' : '新建测试方案'}
        forceRender
        destroyOnClose
      >
        <Form form={form} layout="vertical" onFinish={submit}>
          <Row gutter={[12, 10]}>
            <Col xs={24} lg={10}>
              <Form.Item name="name" label="方案名称" rules={[{ required: true, message: '请填写方案名称' }]}>
                <Input placeholder="例如：日常巡检方案" />
              </Form.Item>
            </Col>
            <Col xs={24} lg={14}>
              <Form.Item name="description" label="方案说明（可选）">
                <Input placeholder="简要说明这个方案的用途" />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item name="models" label="模型列表" rules={[{ required: true, message: '请至少填写一个模型' }]}>
            <Select
              mode="tags"
              tokenSeparators={[',', '\n', ' ']}
              placeholder="输入模型名后回车，可填写多个，例如 gpt-4o、claude-opus-4-6"
            />
          </Form.Item>
          <Form.Item name="modules" label="测试项目" rules={[{ required: true, message: '请至少勾选一个测试项目' }]}>
            <Checkbox.Group options={moduleOptions} />
          </Form.Item>
          {selectedModules.length > 0 && (
            <div style={{ marginTop: 12 }}>
              <div className="field-label" style={{ marginBottom: 6 }}>模块配置</div>
              {selectedModules.map(kind => {
                const configLoading = (kind === 'authenticity' && authConfigLoading) ||
                  (kind === 'image_detection' && imageConfigLoading)
                if (configLoading) {
                  return (
                    <div className="case-card" key={`${editing?.id || 'new'}:${kind}`} style={{ marginBottom: 8 }}>
                      <div style={{ fontWeight: 600, fontSize: 13, marginBottom: 8 }}>{moduleTitle(kind)}</div>
                      <Space size={6}><Spin size="small" /><span className="muted">读取设置默认值…</span></Space>
                    </div>
                  )
                }
                return (
                  <ScheduleModuleConfig
                    key={`${editing?.id || 'new'}:${kind}`}
                    kind={kind}
                    title={moduleTitle(kind)}
                    value={moduleConfigs[kind]}
                    ctx={configCtx}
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
          )}
        </Form>
      </Modal>
    </>
  )
}
